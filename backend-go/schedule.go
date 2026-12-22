package main

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type scheduledWork struct {
	ID            int64      `json:"id"`
	ExecutorID    int64      `json:"executor_id"`
	Executor      string     `json:"executor"`
	Title         string     `json:"title"`
	Status        string     `json:"status"`
	PlannedStart  time.Time  `json:"planned_start"`
	Duration      int        `json:"duration_minutes"`
	RequiredSkill string     `json:"required_skill,omitempty"`
	LateAt        *time.Time `json:"late_at,omitempty"`
}

func scheduleRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/schedule", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" && a.Role != "executor" {
			c.Status(403)
			return
		}
		workerID := a.ID
		if a.Role == "admin" {
			workerID = 0
			if raw := c.Query("worker_id"); raw != "" {
				var err error
				workerID, err = strconv.ParseInt(raw, 10, 64)
				if err != nil || workerID <= 0 {
					badInput(c, "Некорректный исполнитель")
					return
				}
			}
		}
		from, to, e := parseInterval(c.Query("from"), c.Query("to"), 32*24*time.Hour)
		if e != nil {
			badInput(c, e.Error())
			return
		}
		ctx := c.Request.Context()
		tx, e := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if e != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		shifts := []shift{}
		works := []scheduledWork{}
		rows, e := tx.Query(ctx, `SELECT s.id,s.executor_id,a.name,s.starts_at,s.ends_at FROM work_shifts s JOIN accounts a ON a.id=s.executor_id
		WHERE (($1='admin' AND $2=0) OR s.executor_id=$2) AND s.starts_at<$4 AND s.ends_at>$3 ORDER BY s.starts_at,s.id LIMIT 5001`, a.Role, workerID, from, to)
		if e != nil {
			c.Status(500)
			return
		}
		for rows.Next() {
			var s shift
			if rows.Scan(&s.ID, &s.ExecutorID, &s.Name, &s.StartsAt, &s.EndsAt) != nil {
				rows.Close()
				c.Status(500)
				return
			}
			shifts = append(shifts, s)
		}
		rows.Close()
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		rows, e = tx.Query(ctx, `SELECT id,executor_id,executor,title,status,planned_start,duration_minutes FROM orders
		WHERE (($1='admin' AND $2=0) OR executor_id=$2) AND executor_id IS NOT NULL AND planned_start<$4
		AND planned_start+duration_minutes*interval '1 minute'>$3 AND status IN ('offered','accepted','on_the_way','arrived','in_progress')
		ORDER BY planned_start,id LIMIT 5001`, a.Role, workerID, from, to)
		if e != nil {
			c.Status(500)
			return
		}
		for rows.Next() {
			var w scheduledWork
			if rows.Scan(&w.ID, &w.ExecutorID, &w.Executor, &w.Title, &w.Status, &w.PlannedStart, &w.Duration) != nil {
				rows.Close()
				c.Status(500)
				return
			}
			works = append(works, w)
		}
		rows.Close()
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		groupWorks := []scheduledWork{}
		rows, e = tx.Query(ctx, `SELECT r.id,cs.worker_id,cs.worker_name,'Сложный заказ',r.status,ca.planned_start,r.duration_minutes,cs.required_skill,ca.late_at
 FROM crew_slots cs JOIN crew_attempts ca ON ca.id=cs.attempt_id JOIN crew_requests r ON r.id=ca.request_id
 WHERE (($1='admin' AND $2=0) OR cs.worker_id=$2) AND cs.released_at IS NULL
 AND ca.planned_start<$4 AND ca.planned_start+r.duration_minutes*interval '1 minute'>$3
 ORDER BY ca.planned_start,r.id,cs.worker_id LIMIT 5001`, a.Role, workerID, from, to)
		if e != nil {
			c.Status(500)
			return
		}
		for rows.Next() {
			var w scheduledWork
			if rows.Scan(&w.ID, &w.ExecutorID, &w.Executor, &w.Title, &w.Status, &w.PlannedStart, &w.Duration, &w.RequiredSkill, &w.LateAt) != nil {
				rows.Close()
				c.Status(500)
				return
			}
			groupWorks = append(groupWorks, w)
		}
		rows.Close()
		if rows.Err() != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		if len(shifts) > 5000 || len(works) > 5000 || len(groupWorks) > 5000 {
			c.JSON(422, gin.H{"error": "Слишком много записей. Выберите мастера или сократите период расписания."})
			return
		}
		c.JSON(200, gin.H{"shifts": shifts, "orders": works, "crew": groupWorks})
	})
	api.PUT("/shifts/:id", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" && a.Role != "executor" {
			c.Status(403)
			return
		}
		id, e := strconv.ParseInt(c.Param("id"), 10, 64)
		var in struct {
			StartsAt time.Time `json:"starts_at"`
			EndsAt   time.Time `json:"ends_at"`
		}
		now := time.Now()
		if e != nil || id < 1 || c.ShouldBindJSON(&in) != nil || !in.EndsAt.After(in.StartsAt) || in.EndsAt.Sub(in.StartsAt) > 24*time.Hour || !in.EndsAt.After(now) || in.StartsAt.After(now.AddDate(0, 0, 90)) {
			badInput(c, "Некорректный интервал смены")
			return
		}
		ctx := c.Request.Context()
		tx, e := db.Begin(ctx)
		if e != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		if _, e = tx.Exec(ctx, assignmentLock); e != nil {
			c.Status(500)
			return
		}
		tag, e := tx.Exec(ctx, `UPDATE work_shifts s SET starts_at=$4,ends_at=$5
		WHERE id=$1 AND ($2='admin' OR s.executor_id=$3)
		AND NOT EXISTS (SELECT 1 FROM work_shifts other WHERE other.executor_id=s.executor_id AND other.id<>s.id AND other.starts_at<$5 AND other.ends_at>$4)
		AND NOT EXISTS (SELECT 1 FROM orders o WHERE o.executor_id=s.executor_id AND o.status NOT IN ('completed','cancelled')) AND NOT EXISTS(SELECT 1 FROM crew_slots cs WHERE cs.worker_id=s.executor_id AND cs.released_at IS NULL)`, id, a.Role, a.ID, in.StartsAt, in.EndsAt)
		if e != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() != 1 {
			c.JSON(409, gin.H{"error": "Смена недоступна, пересекается с другой или мастер занят"})
			return
		}
		if tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"saved": true})
	})
}
