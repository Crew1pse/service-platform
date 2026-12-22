package main

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type crewAttempt struct {
	ID         int64
	ProviderID int64
	Status     string
	Start      time.Time
	Expires    time.Time
}

func crewState(ctx context.Context, tx pgx.Tx, id, attempt int64, requestStatus, attemptStatus string) error {
	if _, err := tx.Exec(ctx, `UPDATE crew_requests SET status=$2 WHERE id=$1`, id, requestStatus); err != nil {
		return err
	}
	if attempt != 0 {
		if _, err := tx.Exec(ctx, `UPDATE crew_attempts SET status=$2 WHERE id=$1`, attempt, attemptStatus); err != nil {
			return err
		}
	}
	return nil
}

func releaseCrew(ctx context.Context, tx pgx.Tx, id, attempt int64, cancelled bool, cause, message string) error {
	requestStatus, attemptStatus := "requested", "released"
	if cancelled {
		requestStatus, attemptStatus = "cancelled", "cancelled"
	}
	if err := crewState(ctx, tx, id, attempt, requestStatus, attemptStatus); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE crew_requests SET auto_match=CASE WHEN $2 THEN false ELSE auto_match END,match_state='idle',
 next_match_at=now()+interval '10 seconds' WHERE id=$1`, id, cancelled || cause == "dispatcher"); err != nil {
		return err
	}
	if attempt != 0 {
		if _, err := tx.Exec(ctx, `UPDATE crew_attempts SET release_cause=$2 WHERE id=$1`, attempt, cause); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE crew_slots SET released_at=now() WHERE attempt_id=$1 AND released_at IS NULL`, attempt); err != nil {
			return err
		}
	}
	return crewNotify(ctx, tx, id, attempt, message)
}

func allCrewAt(ctx context.Context, tx pgx.Tx, attempt int64, size int, state string) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*)::integer FROM crew_slots WHERE attempt_id=$1 AND released_at IS NULL AND status=$2`, attempt, state).Scan(&n)
	return n == size, err
}

// Recheck readiness when the master answers: location may have changed
// since the planner reserved the common appointment.
func verifyCrewAcceptance(ctx context.Context, tx pgx.Tx, r crewRequest, attempt crewAttempt, worker int64) error {
	var w dispatchWorker
	now := time.Now()
	err := tx.QueryRow(ctx, `SELECT ST_Y(a.location::geometry),ST_X(a.location::geometry),s.starts_at,s.ends_at
 FROM accounts a JOIN LATERAL (SELECT starts_at,ends_at FROM work_shifts WHERE executor_id=a.id AND starts_at<=$2 AND ends_at>=$3 ORDER BY ends_at DESC,id LIMIT 1) s ON true WHERE a.id=$1 AND a.role='executor' AND a.approved AND a.email_verified AND a.online
 AND a.location IS NOT NULL AND a.location_updated_at BETWEEN $2::timestamptz-interval '60 minutes' AND $2::timestamptz+interval '1 minute'
`,
		worker, now, attempt.Start.Add(time.Duration(r.Duration)*time.Minute)).Scan(&w.Location.Lat, &w.Location.Lon, &w.ShiftStart, &w.ShiftEnd)
	if err == pgx.ErrNoRows {
		return orgConflict("Проверьте доступность, координаты и рабочую смену")
	}
	if err != nil {
		return err
	}
	if _, err = lockProvider(ctx, tx, attempt.ProviderID, worker, r.ProviderKind, true); err != nil {
		return orgConflict("Поставщик или состав изменились")
	}
	items, err := reservations(ctx, tx, worker)
	if err != nil {
		return err
	}
	remaining, target := withoutReservation(items, "crew", attempt.ID)
	if target == nil {
		return orgConflict("Назначение больше недоступно")
	}
	gaps, ok := routeGaps(now, w, remaining)
	if !ok {
		return orgConflict("Предыдущие работы требуют проверки")
	}
	slots := gapSlots(now, r.WindowStart, earlier(w.ShiftEnd, r.WindowEnd), r.Duration, gaps, point{r.Latitude, r.Longitude}, 0, estimatedTravel)
	if _, ok := slotAt(slots, attempt.Start); !ok {
		return orgConflict("Мастер больше не успевает к общему началу или следующему визиту. Обратитесь к диспетчеру")
	}
	return nil
}

func actOnCrew(ctx context.Context, tx pgx.Tx, a account, id, expected int64, action, reason string, expectedStatus *string) (string, error) {
	r, err := scanCrew(tx.QueryRow(ctx, `SELECT `+crewProjection+` FROM crew_requests r WHERE r.id=$1 FOR UPDATE`, id))
	if err != nil {
		return "", err
	}
	owner := a.Role == "client" && a.ID == r.ClientID
	admin := a.Role == "admin"
	if a.Role == "client" && !owner {
		return "", orgDenied()
	}
	var attempt crewAttempt
	if r.Status == "requested" {
		if !owner && !admin {
			return "", orgDenied()
		}
		// A requested crew may have been offered and released while the
		// client's screen still shows an earlier attempt (or no attempt).
		if expectedStatus != nil {
			var latest int64
			if err = tx.QueryRow(ctx, "SELECT COALESCE(max(id),0) FROM crew_attempts WHERE request_id=$1", id).Scan(&latest); err != nil {
				return "", err
			}
			if *expectedStatus != r.Status || expected != latest {
				return "", orgConflict("Заявка или состав изменились. Обновите заявку")
			}
		}
		if action != "cancel" {
			return "", orgConflict("Для заявки пока нет действующего состава")
		}
		if err := releaseCrew(ctx, tx, id, 0, true, "cancel", "Заявка на бригаду отменена"); err != nil {
			return "", err
		}
		return "cancelled", nil
	}
	if (r.Status == "completed" || r.Status == "cancelled") && (owner || admin) {
		return "", orgConflict("Заявка уже закрыта")
	}
	if err = tx.QueryRow(ctx, `SELECT id,provider_id,status,planned_start,expires_at FROM crew_attempts WHERE request_id=$1 ORDER BY id DESC LIMIT 1`, id).Scan(&attempt.ID, &attempt.ProviderID, &attempt.Status, &attempt.Start, &attempt.Expires); err != nil {
		return "", err
	}
	var memberStatus string
	var position int
	if a.Role == "executor" {
		if err = tx.QueryRow(ctx, `SELECT status,position FROM crew_slots WHERE attempt_id=$1 AND worker_id=$2`, attempt.ID, a.ID).Scan(&memberStatus, &position); err != nil {
			if err == pgx.ErrNoRows {
				return "", orgDenied()
			}
			return "", err
		}
	}
	if r.Status == "completed" || r.Status == "cancelled" {
		return "", orgConflict("Заявка уже закрыта")
	}
	if expected != attempt.ID || (expectedStatus != nil && *expectedStatus != r.Status) {
		return "", orgConflict("Состав изменился. Обновите заявку")
	}
	if r.Status == "offered" && !time.Now().Before(attempt.Expires) {
		// The periodic expiration process releases the entire reservation.
		return "", orgConflict("Срок предложения истёк. Обновите заявку")
	}
	beforeWork := r.Status == "offered" || r.Status == "confirmed"
	switch action {
	case "cancel":
		if !owner && !admin {
			return "", orgDenied()
		}
		if !beforeWork {
			return "", orgConflict("Работы уже начались")
		}
		return "cancelled", releaseCrew(ctx, tx, id, attempt.ID, true, "cancel", "Заявка на бригаду отменена")
	case "abort":
		if !admin {
			return "", orgDenied()
		}
		if r.Status != "in_progress" {
			return "", orgConflict("Прерывание доступно только во время работ")
		}
		reason = strings.TrimSpace(reason)
		if utf8.RuneCountInString(reason) < 3 || utf8.RuneCountInString(reason) > 500 {
			return "", orgBad("Укажите причину (3–500 символов)")
		}
		if _, err = tx.Exec(ctx, `UPDATE crew_attempts SET resolution_note=$2 WHERE id=$1`, attempt.ID, reason); err != nil {
			return "", err
		}
		return "cancelled", releaseCrew(ctx, tx, id, attempt.ID, true, "abort", "Диспетчер прервал совместные работы: "+reason)
	case "release":
		if !admin {
			return "", orgDenied()
		}
		if !beforeWork {
			return "", orgConflict("Работы уже начались")
		}
		return "requested", releaseCrew(ctx, tx, id, attempt.ID, false, "dispatcher", "Состав снят диспетчером. Нужен новый подбор")
	case "decline":
		if a.Role != "executor" {
			return "", orgDenied()
		}
		if !beforeWork || (memberStatus != "pending" && memberStatus != "accepted" && memberStatus != "arrived") {
			return "", orgConflict("Отказ на этом этапе недоступен")
		}
		if _, err = tx.Exec(ctx, `UPDATE crew_slots SET status='declined' WHERE attempt_id=$1 AND worker_id=$2`, attempt.ID, a.ID); err != nil {
			return "", err
		}
		return "requested", releaseCrew(ctx, tx, id, attempt.ID, false, "decline", "Мастер отказался. Весь состав освобождён, требуется повторный подбор")
	case "accept", "arrive", "done", "start":
		if a.Role != "executor" {
			return "", orgDenied()
		}
	case "confirm":
		if !owner {
			return "", orgDenied()
		}
		if r.Status != "awaiting_confirmation" {
			return "", orgConflict("Мастера ещё не завершили работы")
		}
		if err = crewState(ctx, tx, id, attempt.ID, "completed", "completed"); err != nil {
			return "", err
		}
		if err = settleCrew(ctx, tx, r, attempt.ID); err != nil {
			return "", err
		}
		return "completed", crewNotify(ctx, tx, id, attempt.ID, "Клиент подтвердил завершение работ")
	default:
		return "", orgBad("Неизвестное действие")
	}
	var nextMember string
	switch action {
	case "accept":
		if r.Status != "offered" || memberStatus != "pending" {
			return "", orgConflict("Предложение уже обработано")
		}
		if err = verifyCrewAcceptance(ctx, tx, r, attempt, a.ID); err != nil {
			return "", err
		}
		nextMember = "accepted"
	case "arrive":
		if r.Status != "confirmed" || memberStatus != "accepted" {
			return "", orgConflict("Сначала все мастера должны принять предложение")
		}
		if time.Now().Before(attempt.Start.Add(-15 * time.Minute)) {
			return "", orgConflict("Подтверждение прибытия доступно за 15 минут до начала")
		}
		blocked, err := executionBlocked(ctx, tx, a.ID, "crew", attempt.ID)
		if err != nil {
			return "", err
		}
		if blocked {
			return "", orgConflict("Сначала завершите предыдущий заказ мастера")
		}
		nextMember = "arrived"
	case "start":
		if r.Status != "confirmed" || position != 1 || memberStatus != "arrived" {
			return "", orgConflict("Начать работу может старший мастер после прибытия состава")
		}
		if time.Now().Add(time.Duration(r.Duration) * time.Minute).After(r.WindowEnd) {
			return "", orgConflict("Работы уже не помещаются в согласованный интервал. Обратитесь к диспетчеру")
		}
		all, err := allCrewAt(ctx, tx, attempt.ID, r.Size, "arrived")
		if err != nil {
			return "", err
		}
		if !all {
			return "", orgConflict("Ещё не все мастера отметили прибытие")
		}
		// A group starts atomically only if every participant is physically
		// free. A delayed preceding individual job must not be bypassed.
		rows, err := tx.Query(ctx, "SELECT worker_id FROM crew_slots WHERE attempt_id=$1 AND released_at IS NULL ORDER BY worker_id", attempt.ID)
		if err != nil {
			return "", err
		}
		workers := []int64{}
		for rows.Next() {
			var worker int64
			if err = rows.Scan(&worker); err != nil {
				rows.Close()
				return "", err
			}
			workers = append(workers, worker)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return "", err
		}
		if len(workers) != r.Size {
			return "", orgConflict("Состав изменился")
		}
		started := time.Now()
		for _, worker := range workers {
			blocked, err := executionBlocked(ctx, tx, worker, "crew", attempt.ID)
			if err != nil {
				return "", err
			}
			if blocked {
				return "", orgConflict("Не все участники свободны от предыдущих заказов")
			}
			var shiftOK bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM work_shifts WHERE executor_id=$1 AND starts_at<=$2 AND ends_at>=$3)`, worker, started, started.Add(time.Duration(r.Duration)*time.Minute)).Scan(&shiftOK); err != nil {
				return "", err
			}
			if !shiftOK {
				return "", orgConflict("Работы уже не помещаются в смену участника")
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE crew_attempts SET started_at=$2 WHERE id=$1", attempt.ID, started); err != nil {
			return "", err
		}
		if err = crewState(ctx, tx, id, attempt.ID, "in_progress", "in_progress"); err != nil {
			return "", err
		}
		return "in_progress", crewNotify(ctx, tx, id, attempt.ID, "Бригада приступила к работе")
	case "done":
		if r.Status != "in_progress" || memberStatus != "arrived" {
			return "", orgConflict("Работа ещё не началась или уже отмечена завершённой")
		}
		nextMember = "done"
	}
	if _, err = tx.Exec(ctx, `UPDATE crew_slots SET status=$3 WHERE attempt_id=$1 AND worker_id=$2 AND released_at IS NULL`, attempt.ID, a.ID, nextMember); err != nil {
		return "", err
	}
	if action == "accept" || action == "done" {
		all, err := allCrewAt(ctx, tx, attempt.ID, r.Size, nextMember)
		if err != nil {
			return "", err
		}
		if all && action == "accept" {
			if err = crewState(ctx, tx, id, attempt.ID, "confirmed", "confirmed"); err != nil {
				return "", err
			}
			return "confirmed", crewNotify(ctx, tx, id, attempt.ID, "Все мастера подтвердили участие")
		}
		if all && action == "done" {
			if err = crewState(ctx, tx, id, attempt.ID, "awaiting_confirmation", "awaiting_confirmation"); err != nil {
				return "", err
			}
			if _, err = tx.Exec(ctx, `UPDATE crew_slots SET released_at=now() WHERE attempt_id=$1 AND released_at IS NULL`, attempt.ID); err != nil {
				return "", err
			}
			return "awaiting_confirmation", crewNotify(ctx, tx, id, attempt.ID, "Все мастера завершили работы. Ожидается подтверждение клиента")
		}
	}
	return r.Status, nil
}

func crewAction(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := orgID(c, "id")
		if err != nil {
			orgReply(c, err)
			return
		}
		var in struct {
			Action         string  `json:"action"`
			AttemptID      int64   `json:"attempt_id"`
			Reason         string  `json:"reason"`
			ExpectedStatus *string `json:"expected_status"`
		}
		if c.ShouldBindJSON(&in) != nil {
			orgReply(c, orgBad("Некорректное действие"))
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			orgReply(c, err)
			return
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, assignmentLock); err != nil {
			orgReply(c, err)
			return
		}
		status, err := actOnCrew(ctx, tx, current(c), id, in.AttemptID, in.Action, in.Reason, in.ExpectedStatus)
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			orgReply(c, err)
			return
		}
		c.JSON(200, gin.H{"status": status})
	}
}

// Expiration is bounded and uses the same lock as single-worker assignment.
// A partly accepted crew is never left booked after its invitation expires.
func expireCrewOffers(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, assignmentLock); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT request_id,id FROM crew_attempts WHERE status='offered' AND expires_at<=now() ORDER BY expires_at LIMIT 100`)
	if err != nil {
		return err
	}
	type expired struct{ request, attempt int64 }
	ids := []expired{}
	for rows.Next() {
		var e expired
		if err = rows.Scan(&e.request, &e.attempt); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, e := range ids {
		if err = releaseCrew(ctx, tx, e.request, e.attempt, false, "timeout", "Не все мастера подтвердили участие вовремя. Состав освобождён"); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
