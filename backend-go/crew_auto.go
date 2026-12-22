package main

import (
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A short lease survives worker restarts. The transaction that reserves the
// physical crew checks the sequence number again under the assignment lock.
const crewLeaseSeconds = 30

func claimCrewRequest(ctx context.Context, db *pgxpool.Pool) (crewRequest, error) {
	return scanCrew(db.QueryRow(ctx, `
WITH due AS (
 SELECT id FROM crew_requests
 WHERE status='requested' AND auto_match AND next_match_at<=now()
 AND window_end>now()+duration_minutes*interval '1 minute'
 AND ($2='' OR ST_GeoHash(location::geometry,3)=$2)
 ORDER BY next_match_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE crew_requests r SET match_state='searching',match_attempts=r.match_attempts+1,
 last_match_attempt=now(),next_match_at=now()+$1::integer*interval '1 second'
FROM due WHERE r.id=due.id RETURNING `+crewProjection, crewLeaseSeconds, queueRegion()))
}

func crewRetryDelay(attempt int) int {
	// Limit retry traffic; no unbounded hot loops if no provider qualifies.
	seconds := 15
	for i := 1; i < attempt && seconds < 120; i++ {
		seconds *= 2
	}
	return seconds
}

func finishCrewSearch(ctx context.Context, db *pgxpool.Pool, r crewRequest, result string) error {
	_, err := db.Exec(ctx, `UPDATE crew_requests SET match_state=$3,next_match_at=now()+$4::integer*interval '1 second'
 WHERE id=$1 AND match_attempts=$2 AND status='requested' AND auto_match AND match_state='searching'`,
		r.ID, r.MatchAttempts, result, crewRetryDelay(r.MatchAttempts))
	return err
}

func runCrewSearch(ctx context.Context, db *pgxpool.Pool) error {
	r, err := claimCrewRequest(ctx, db)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	candidates, err := crewCandidates(ctx, db, r, time.Now(), 0, []int64{})
	if err != nil {
		_ = finishCrewSearch(ctx, db, r, "unavailable")
		return err
	}
	plan, err := askCrewPlanner(ctx, r.RequiredSkills, candidates)
	if err != nil {
		_ = finishCrewSearch(ctx, db, r, "unavailable")
		return err
	}
	if plan == nil {
		return finishCrewSearch(ctx, db, r, "no_match")
	}
	err = commitCrewPlan(ctx, db, r, *plan, r.MatchAttempts)
	if err == nil {
		return nil
	}
	var problem orgProblem
	if errors.As(err, &problem) && problem.status == 409 {
		return finishCrewSearch(ctx, db, r, "stale")
	}
	_ = finishCrewSearch(ctx, db, r, "unavailable")
	return err
}

// Requested jobs which can no longer fit their time window are closed. A
// confirmed crew is never silently released: the dispatcher must investigate
// a late start; work could already be happening outside the reported state.
func maintainCrewWindows(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, assignmentLock); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `
WITH expired AS (
 SELECT id FROM crew_requests WHERE status='requested' AND window_end<=now()+duration_minutes*interval '1 minute'
 ORDER BY window_end,id LIMIT 100 FOR UPDATE SKIP LOCKED
)
UPDATE crew_requests r SET status='cancelled',auto_match=false,match_state='window_closed'
FROM expired WHERE r.id=expired.id RETURNING r.id`)
	if err != nil {
		return err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = crewNotify(ctx, tx, id, 0, "Срок сложной заявки истёк: работы больше не помещаются в выбранный интервал"); err != nil {
			return err
		}
	}
	rows, err = tx.Query(ctx, `
WITH late AS (
 SELECT id FROM crew_attempts WHERE status='confirmed' AND late_at IS NULL
 AND planned_start+interval '15 minutes'<=now() ORDER BY planned_start,id LIMIT 100
)
UPDATE crew_attempts ca SET late_at=now() FROM late WHERE ca.id=late.id
 RETURNING ca.request_id,ca.id`)
	if err != nil {
		return err
	}
	type lateCrew struct{ request, attempt int64 }
	overdue := []lateCrew{}
	for rows.Next() {
		var v lateCrew
		if err = rows.Scan(&v.request, &v.attempt); err != nil {
			rows.Close()
			return err
		}
		overdue = append(overdue, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, v := range overdue {
		if err = crewNotify(ctx, tx, v.request, v.attempt, "Совместные работы не начаты вовремя. Свяжитесь с диспетчером для уточнения времени"); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func toggleCrewAutomatic(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" && a.Role != "client" {
			orgReply(c, orgDenied())
			return
		}
		id, err := orgID(c, "id")
		if err != nil {
			orgReply(c, err)
			return
		}
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Enabled == nil {
			orgReply(c, orgBad("Укажите режим подбора"))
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
		r, err := scanCrew(tx.QueryRow(ctx, `SELECT `+crewProjection+` FROM crew_requests r WHERE r.id=$1 FOR UPDATE`, id))
		if err != nil {
			orgReply(c, err)
			return
		}
		if a.Role == "client" && r.ClientID != a.ID {
			orgReply(c, orgDenied())
			return
		}
		if r.Status != "requested" || (*in.Enabled && !r.WindowEnd.After(time.Now().Add(time.Duration(r.Duration)*time.Minute))) {
			orgReply(c, orgConflict("Режим подбора доступен только для открытой заявки с действующим интервалом"))
			return
		}
		// Invalidate any in-flight optimizer result, even if a user quickly
		// disables and re-enables automatic matching.
		if _, err = tx.Exec(ctx, `UPDATE crew_requests SET auto_match=$2,match_state='idle',next_match_at=now() WHERE id=$1`, id, *in.Enabled); err != nil {
			orgReply(c, err)
			return
		}
		if err = tx.Commit(ctx); err != nil {
			orgReply(c, err)
			return
		}
		c.JSON(200, gin.H{"auto_match": *in.Enabled})
	}
}

// Keep group matching separate from individual dispatch: a slow optimizer
// response or a burst of group requests must not block individual assignments.
func automaticCrewDispatch(ctx context.Context, db *pgxpool.Pool) {
	interval := 10 * time.Second
	if n, err := strconv.Atoi(os.Getenv("AUTO_MATCH_INTERVAL_SECONDS")); err == nil && n >= 1 && n <= 120 {
		interval = time.Duration(n) * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		tickCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		if err := expireCrewOffers(tickCtx, db); err != nil {
			log.Printf("crew expiration: %v", err)
		}
		if err := maintainCrewWindows(tickCtx, db); err != nil {
			log.Printf("crew windows: %v", err)
		}
		// A small bounded batch preserves responsiveness of the ordinary
		// dispatcher. Real production throughput should be measured.
		for i := 0; i < 3 && tickCtx.Err() == nil; i++ {
			if err := runCrewSearch(tickCtx, db); err != nil {
				log.Printf("crew matching: %v", err)
				break
			}
		}
		cancel()
	}
}
