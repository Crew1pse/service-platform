package main

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This projection is deliberately separate from committed appointments. A live
// estimate can change without altering a client's accepted visit.
type monitoredVisit struct {
	Source                    string
	ID, WorkerID              int64
	Worker, Title, Status     string
	OfferID                   *int64
	Planned, WindowEnd        *time.Time
	Started, Estimate, Expiry *time.Time
	Duration                  int
	Location                  *point
}

type monitoredWorker struct {
	Location *point
	ShiftEnd *time.Time
	Online   bool
}

type visitHealth struct {
	Source         string     `json:"source"`
	OrderID        int64      `json:"order_id"`
	WorkerID       int64      `json:"worker_id"`
	Worker         string     `json:"worker"`
	Title          string     `json:"title"`
	Status         string     `json:"status"`
	OfferID        *int64     `json:"offer_id"`
	PlannedStart   *time.Time `json:"planned_start"`
	ProjectedStart *time.Time `json:"projected_start"`
	ProjectedEnd   *time.Time `json:"projected_end"`
	ReportedEnd    *time.Time `json:"reported_end"`
	Delay          int        `json:"delay_minutes"`
	Level          string     `json:"level"`
	Reasons        []string   `json:"reasons"`
	CanRequeue     bool       `json:"can_requeue"`
}

type scheduleHealth struct {
	CalculatedAt time.Time     `json:"calculated_at"`
	Source       string        `json:"routing_source"`
	Visits       []visitHealth `json:"visits"`
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (h *visitHealth) reason(code string, risk bool) {
	h.Reasons = append(h.Reasons, code)
	if risk {
		h.Level = "risk"
	} else if h.Level == "ok" {
		h.Level = "warning"
	}
}

// A conservative timeline, not a promise of arrival. For an overdue job
// without a new report, reserve a short review interval and flag uncertainty.
func projectSchedule(now time.Time, worker monitoredWorker, visits []monitoredVisit) []visitHealth {
	result := make([]visitHealth, 0, len(visits))
	ready, from := now, worker.Location
	uncertain := false
	for _, v := range visits {
		h := visitHealth{Source: v.Source, OrderID: v.ID, WorkerID: v.WorkerID, Worker: v.Worker, Title: v.Title,
			Status: v.Status, OfferID: v.OfferID, PlannedStart: v.Planned, ReportedEnd: v.Estimate,
			Level: "ok", Reasons: []string{}}
		if !worker.Online && (v.Status == "offered" || v.Status == "accepted") {
			h.reason("offline", false)
		}
		if uncertain {
			h.reason("previous_uncertain", false)
		}
		if v.Planned == nil || v.Duration < 15 || v.Duration > 480 {
			h.reason("missing_schedule", false)
			uncertain = true
			result = append(result, h)
			continue
		}
		duration := time.Duration(v.Duration) * time.Minute
		plannedEnd := v.Planned.Add(duration)
		start := later(*v.Planned, ready)
		var end time.Time
		switch v.Status {
		case "in_progress":
			if v.Started != nil {
				start = *v.Started
			} else {
				start = now
				h.reason("missing_start", false)
			}
			end = start.Add(duration)
			if v.Estimate != nil {
				end = *v.Estimate
			}
			if !end.After(now) {
				end = now.Add(15 * time.Minute)
				h.reason("remaining_unknown", true)
				uncertain = true
			}
			if end.After(plannedEnd) {
				h.reason("overrun", true)
			}
		case "arrived":
			start = later(start, now)
			end = start.Add(duration)
		default:
			depart := ready
			// A pending proposal may require the remaining response time.
			if v.Status == "offered" && v.Expiry != nil {
				if !v.Expiry.After(now) {
					h.reason("offer_expired", true)
				} else {
					depart = later(depart, *v.Expiry)
				}
			}
			if from != nil && v.Location != nil {
				start = later(start, depart.Add(time.Duration(estimateMinutes(*from, *v.Location)+routeBuffer)*time.Minute))
			} else {
				start = later(start, depart)
				h.reason("location_unknown", false)
				uncertain = true
			}
			end = start.Add(duration)
		}
		delay := math.Max(start.Sub(*v.Planned).Minutes(), end.Sub(plannedEnd).Minutes())
		if delay > 0 {
			h.Delay = int(math.Ceil(delay))
			if v.Status != "in_progress" && start.After(*v.Planned) {
				h.reason("late_start", true)
			}
		}
		if v.WindowEnd != nil && end.After(*v.WindowEnd) {
			h.reason("customer_window", true)
		}
		if worker.ShiftEnd == nil {
			h.reason("shift_unknown", false)
		} else if end.After(*worker.ShiftEnd) {
			h.reason("shift_end", true)
		}
		h.ProjectedStart, h.ProjectedEnd = &start, &end
		h.CanRequeue = v.Status == "offered" && v.OfferID != nil && v.Expiry != nil && v.Expiry.After(now) && h.Level == "risk"
		result = append(result, h)
		ready, from = later(ready, end), v.Location
	}
	return result
}

// The query captures all active reservations of each selected worker together.
// It does not expose customer addresses or GPS coordinates in the response.
const monitorQuery = `SELECT v.source,v.job_id,v.worker_id,a.name,v.title,v.status,d.id,v.planned_start,v.window_end,
 v.started_at,CASE WHEN v.status='in_progress' THEN v.estimated_finish_at END,v.offer_expires_at,v.duration_minutes,
 ST_Y(v.location::geometry),ST_X(v.location::geometry),
 ST_Y(a.location::geometry),ST_X(a.location::geometry),a.location_updated_at,a.online,
 (SELECT max(s.ends_at) FROM work_shifts s WHERE s.executor_id=a.id AND s.starts_at<=$1 AND s.ends_at>$1)
 FROM worker_reservations v JOIN accounts a ON a.id=v.worker_id
 LEFT JOIN dispatch_offers d ON v.source='order' AND d.order_id=v.reference_id AND d.status='pending'
 WHERE ($2::bigint=0 OR a.id=$2)
 ORDER BY v.worker_id,CASE WHEN v.status IN ('on_the_way','arrived','in_progress') THEN 0 ELSE 1 END,
 v.planned_start NULLS FIRST,v.source,v.reference_id LIMIT 1001`

var errScheduleLimit = errors.New("too many active reservations")

func readScheduleHealth(ctx context.Context, db reservationReader, now time.Time, workerID int64) (scheduleHealth, error) {
	out := scheduleHealth{CalculatedAt: now, Source: "estimated", Visits: []visitHealth{}}
	rows, err := db.Query(ctx, monitorQuery, now, workerID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var visits []monitoredVisit
	var worker monitoredWorker
	var previous int64
	count := 0
	pointFrom := func(lat, lon *float64) *point {
		if lat == nil || lon == nil {
			return nil
		}
		p := point{*lat, *lon}
		if !p.valid() {
			return nil
		}
		return &p
	}
	for rows.Next() {
		count++
		if count > 1000 {
			return out, errScheduleLimit
		}
		var v monitoredVisit
		var lat, lon, workerLat, workerLon *float64
		var updated, shiftEnd *time.Time
		var online bool
		if err := rows.Scan(&v.Source, &v.ID, &v.WorkerID, &v.Worker, &v.Title, &v.Status, &v.OfferID,
			&v.Planned, &v.WindowEnd, &v.Started, &v.Estimate, &v.Expiry, &v.Duration,
			&lat, &lon, &workerLat, &workerLon, &updated, &online, &shiftEnd); err != nil {
			return out, err
		}
		if v.WorkerID != previous {
			out.Visits = append(out.Visits, projectSchedule(now, worker, visits)...)
			visits = nil
			previous = v.WorkerID
			worker = monitoredWorker{ShiftEnd: shiftEnd, Online: online}
			if locationFresh(now, updated) {
				worker.Location = pointFrom(workerLat, workerLon)
			}
		}
		v.Location = pointFrom(lat, lon)
		visits = append(visits, v)
	}
	out.Visits = append(out.Visits, projectSchedule(now, worker, visits)...)
	return out, rows.Err()
}

func migrateScheduleHealth(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `ALTER TABLE orders ADD COLUMN IF NOT EXISTS estimated_finish_at timestamptz;
 CREATE TABLE IF NOT EXISTS work_progress_reports (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 order_id bigint NOT NULL REFERENCES orders(id), executor_id bigint NOT NULL REFERENCES accounts(id),
 estimated_finish_at timestamptz NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
 );
 CREATE INDEX IF NOT EXISTS work_progress_order_idx ON work_progress_reports(order_id,id DESC);`)
	return err
}

func scheduleHealthRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/schedule/health", func(c *gin.Context) {
		a := current(c)
		var id int64
		switch a.Role {
		case "admin":
			if raw := c.Query("worker_id"); raw != "" {
				var err error
				if id, err = strconv.ParseInt(raw, 10, 64); err != nil || id < 1 {
					badInput(c, "Некорректный исполнитель")
					return
				}
			}
		case "executor":
			id = a.ID
		default:
			c.Status(403)
			return
		}
		out, err := readScheduleHealth(c.Request.Context(), db, time.Now().UTC(), id)
		if errors.Is(err, errScheduleLimit) {
			c.JSON(422, gin.H{"error": "Выберите одного мастера: слишком много активных визитов"})
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		c.JSON(200, out)
	})
	api.PUT("/orders/:id/progress-estimate", func(c *gin.Context) {
		a := current(c)
		if a.Role != "executor" {
			c.Status(403)
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var input struct {
			Remaining int `json:"remaining_minutes"`
		}
		if err != nil || id < 1 || c.ShouldBindJSON(&input) != nil || input.Remaining < 1 || input.Remaining > 480 {
			badInput(c, "Укажите от 1 до 480 минут оставшейся работы")
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, assignmentLock); err != nil {
			c.Status(500)
			return
		}
		var status string
		var plannedEnd *time.Time
		err = tx.QueryRow(ctx, "SELECT status,planned_start+duration_minutes*interval '1 minute' FROM orders WHERE id=$1 AND executor_id=$2 FOR UPDATE", id, a.ID).Scan(&status, &plannedEnd)
		if errors.Is(err, pgx.ErrNoRows) {
			c.Status(404)
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		if status != "in_progress" {
			c.JSON(409, gin.H{"error": "Оценка доступна только во время выполнения работы"})
			return
		}
		now := time.Now().UTC()
		end := now.Add(time.Duration(input.Remaining) * time.Minute).Truncate(time.Microsecond)
		var last *time.Time
		if err = tx.QueryRow(ctx, "SELECT max(created_at) FROM work_progress_reports WHERE order_id=$1", id).Scan(&last); err != nil {
			c.Status(500)
			return
		}
		if last != nil && now.Sub(*last) < 15*time.Second {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "Обновляйте оценку не чаще одного раза в 15 секунд"})
			return
		}
		// A single administrator alert for the first reported overrun.
		// Subsequent estimates remain visible in the monitor without spamming the inbox.
		if plannedEnd != nil && end.After(*plannedEnd) {
			var alreadyNotified bool
			if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM work_progress_reports WHERE order_id=$1 AND estimated_finish_at>$2)", id, *plannedEnd).Scan(&alreadyNotified); err != nil {
				c.Status(500)
				return
			}
			if !alreadyNotified {
				if _, err = tx.Exec(ctx, `INSERT INTO notifications(account_id,kind,entity_id,message)
 SELECT id,'order',$1::bigint,'Заказ #'||($1::bigint)::text||': мастер сообщил о превышении планового времени' FROM accounts WHERE role='admin'`, id); err != nil {
					c.Status(500)
					return
				}
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE orders SET estimated_finish_at=$2 WHERE id=$1", id, end); err == nil {
			_, err = tx.Exec(ctx, "INSERT INTO work_progress_reports(order_id,executor_id,estimated_finish_at) VALUES($1,$2,$3)", id, a.ID, end)
		}
		if err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"estimated_finish_at": end})
	})
	api.POST("/dispatch/replan", requeueRiskyOffer(db))
}

func requeueRiskyOffer(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var in struct {
			OrderID  int64 `json:"order_id"`
			WorkerID int64 `json:"worker_id"`
			OfferID  int64 `json:"offer_id"`
		}
		if c.ShouldBindJSON(&in) != nil || in.OrderID < 1 || in.WorkerID < 1 || in.OfferID < 1 {
			badInput(c, "Некорректное предложение")
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, assignmentLock); err != nil {
			c.Status(500)
			return
		}
		// Recompute under the same lock used by acceptance, position updates
		// and offer creation. A stale browser cannot withdraw an accepted job.
		health, err := readScheduleHealth(ctx, tx, time.Now().UTC(), in.WorkerID)
		if err != nil {
			c.Status(500)
			return
		}
		eligible := false
		for _, v := range health.Visits {
			if v.OrderID == in.OrderID && v.OfferID != nil && *v.OfferID == in.OfferID && v.CanRequeue {
				eligible = true
				break
			}
		}
		if !eligible {
			c.JSON(409, gin.H{"error": "Предложение изменилось или риск больше не подтверждается. Обновите расписание"})
			return
		}
		tag, err := tx.Exec(ctx, `UPDATE dispatch_offers SET status='cancelled',responded_at=clock_timestamp()
 WHERE id=$1 AND order_id=$2 AND executor_id=$3 AND status='pending'`, in.OfferID, in.OrderID, in.WorkerID)
		if err != nil || tag.RowsAffected() != 1 {
			c.Status(409)
			return
		}
		var executor string
		err = tx.QueryRow(ctx, `UPDATE orders SET status='created',executor_id=NULL,executor='',planned_start=NULL,
 offer_expires_at=NULL,estimated_finish_at=NULL,provider_id=NULL,provider_kind=NULL,provider_name=''
 WHERE id=$1 AND executor_id=$2 AND status='offered'
 RETURNING (SELECT name FROM accounts WHERE id=$2)`, in.OrderID, in.WorkerID).Scan(&executor)
		if err != nil {
			c.Status(409)
			return
		}
		if _, err = tx.Exec(ctx, "INSERT INTO order_events(order_id,status,executor) VALUES($1,'created',$2)", in.OrderID, executor); err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"status": "created", "order_id": in.OrderID})
	}
}
