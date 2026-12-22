package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

type shift struct {
	ID         int64     `json:"id"`
	ExecutorID int64     `json:"executor_id"`
	Name       string    `json:"name"`
	StartsAt   time.Time `json:"starts_at"`
	EndsAt     time.Time `json:"ends_at"`
}

func planningRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/workers", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" && a.Role != "executor" {
			c.Status(403)
			return
		}
		after, limit := int64(0), 100
		var e error
		if raw := c.Query("after_id"); raw != "" {
			after, e = strconv.ParseInt(raw, 10, 64)
			if e != nil || after < 0 {
				badInput(c, "Некорректный курсор")
				return
			}
		}
		if raw := c.Query("limit"); raw != "" {
			limit, e = strconv.Atoi(raw)
			if e != nil || limit < 1 || limit > 100 {
				badInput(c, "Размер страницы: 1–100")
				return
			}
		}
		query := strings.TrimSpace(c.Query("q"))
		if len([]rune(query)) > 100 {
			badInput(c, "Поиск: до 100 символов")
			return
		}
		rows, e := db.Query(c.Request.Context(), `WITH page AS MATERIALIZED (
 SELECT * FROM accounts WHERE role='executor' AND email_verified AND approved
 AND ($1='admin' OR id=$2) AND id>$3
 AND ($4='' OR strpos(lower(name),lower($4))>0 OR strpos(lower(email),lower($4))>0)
 ORDER BY id LIMIT $5
 ) SELECT id,name,email,skill,online,rating,ST_Y(location::geometry),ST_X(location::geometry),
 (SELECT round(avg(r.rating)::numeric,2)::float8 FROM order_reviews r WHERE r.executor_id=page.id),
 (SELECT count(*) FROM order_reviews r WHERE r.executor_id=page.id),
 ARRAY(SELECT code FROM worker_competencies WHERE executor_id=page.id ORDER BY code),location_updated_at
 FROM page ORDER BY id`, a.Role, a.ID, after, query, limit+1)
		if e != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		type worker struct {
			ID              int64      `json:"id"`
			Name            string     `json:"name"`
			Email           string     `json:"email"`
			Skill           string     `json:"skill"`
			Online          bool       `json:"online"`
			Rating          int        `json:"rating"`
			Latitude        *float64   `json:"latitude"`
			Longitude       *float64   `json:"longitude"`
			CustomerRating  *float64   `json:"customer_rating"`
			ReviewCount     int64      `json:"review_count"`
			Competencies    []string   `json:"competencies"`
			LocationUpdated *time.Time `json:"location_updated_at"`
		}
		result := []worker{}
		for rows.Next() {
			var w worker
			if rows.Scan(&w.ID, &w.Name, &w.Email, &w.Skill, &w.Online, &w.Rating, &w.Latitude, &w.Longitude, &w.CustomerRating, &w.ReviewCount, &w.Competencies, &w.LocationUpdated) != nil {
				c.Status(500)
				return
			}
			result = append(result, w)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		next := int64(0)
		if len(result) > limit {
			result = result[:limit]
			next = result[len(result)-1].ID
		}
		if c.Query("paged") == "1" {
			c.JSON(200, gin.H{"items": result, "next_after_id": next})
			return
		}
		c.JSON(200, result)
	})
	api.PUT("/workers/:id", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		id, e := strconv.ParseInt(c.Param("id"), 10, 64)
		var in struct {
			Skill  string `json:"skill"`
			Rating int    `json:"rating"`
		}
		if e != nil || c.ShouldBindJSON(&in) != nil || !validSkill(in.Skill) || in.Rating < 0 || in.Rating > 100 {
			c.Status(400)
			return
		}
		tx, e := db.Begin(c.Request.Context())
		if e != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(c.Request.Context())
		if _, e = tx.Exec(c.Request.Context(), assignmentLock); e != nil {
			c.Status(500)
			return
		}
		tag, e := tx.Exec(c.Request.Context(), `UPDATE accounts SET skill=$2,rating=$3 WHERE id=$1 AND role='executor' AND email_verified AND approved AND NOT EXISTS(SELECT 1 FROM orders WHERE executor_id=$1 AND status NOT IN ('completed','cancelled')) AND NOT EXISTS(SELECT 1 FROM crew_slots cs WHERE cs.worker_id=$1 AND cs.released_at IS NULL)`, id, in.Skill, in.Rating)
		if e != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() != 1 {
			c.JSON(409, gin.H{"error": "Исполнитель недоступен или занят"})
			return
		}
		if tx.Commit(c.Request.Context()) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"saved": true})
	})
	api.PUT("/availability", func(c *gin.Context) {
		a := current(c)
		if a.Role != "executor" {
			c.Status(403)
			return
		}
		var in struct {
			Online *bool `json:"online"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Online == nil {
			c.Status(400)
			return
		}
		tx, e := db.Begin(c.Request.Context())
		if e != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(c.Request.Context())
		if e = lockSingleWorker(c.Request.Context(), tx, a.ID); e != nil {
			c.Status(500)
			return
		}
		if _, e = tx.Exec(c.Request.Context(), `UPDATE accounts SET online=$1 WHERE id=$2`, *in.Online, a.ID); e != nil {
			c.Status(500)
			return
		}
		if tx.Commit(c.Request.Context()) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"saved": true})
	})
	api.GET("/shifts", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" && a.Role != "executor" {
			c.Status(403)
			return
		}
		rows, e := db.Query(c.Request.Context(), `SELECT s.id,s.executor_id,a.name,s.starts_at,s.ends_at FROM work_shifts s JOIN accounts a ON a.id=s.executor_id WHERE ($1='admin' OR s.executor_id=$2) ORDER BY s.starts_at DESC LIMIT 200`, a.Role, a.ID)
		if e != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		out := []shift{}
		for rows.Next() {
			var s shift
			if rows.Scan(&s.ID, &s.ExecutorID, &s.Name, &s.StartsAt, &s.EndsAt) != nil {
				c.Status(500)
				return
			}
			out = append(out, s)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, out)
	})
	api.POST("/shifts", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" && a.Role != "executor" {
			c.Status(403)
			return
		}
		var in struct {
			ExecutorID int64     `json:"executor_id"`
			StartsAt   time.Time `json:"starts_at"`
			EndsAt     time.Time `json:"ends_at"`
		}
		if c.ShouldBindJSON(&in) != nil || !in.EndsAt.After(in.StartsAt) || in.EndsAt.Sub(in.StartsAt) > 24*time.Hour || !in.EndsAt.After(time.Now()) || in.StartsAt.After(time.Now().AddDate(0, 0, 90)) {
			c.JSON(400, gin.H{"error": "Некорректный интервал смены"})
			return
		}
		if a.Role == "executor" {
			in.ExecutorID = a.ID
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
		var id int64
		e = tx.QueryRow(ctx, `INSERT INTO work_shifts(executor_id,starts_at,ends_at)
   SELECT id,$2,$3 FROM accounts WHERE id=$1 AND role='executor' AND email_verified AND approved AND NOT EXISTS(
   SELECT 1 FROM work_shifts WHERE executor_id=$1 AND starts_at<$3 AND ends_at>$2) RETURNING id`, in.ExecutorID, in.StartsAt, in.EndsAt).Scan(&id)
		if e != nil {
			c.JSON(409, gin.H{"error": "Смена пересекается с существующей или исполнитель не найден"})
			return
		}
		if tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"id": id})
	})
	api.DELETE("/shifts/:id", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" && a.Role != "executor" {
			c.Status(403)
			return
		}
		id, e := strconv.ParseInt(c.Param("id"), 10, 64)
		if e != nil {
			c.Status(400)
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
		tag, e := tx.Exec(ctx, `DELETE FROM work_shifts s WHERE id=$1 AND ($2='admin' OR executor_id=$3) AND NOT EXISTS(SELECT 1 FROM orders o WHERE o.executor_id=s.executor_id AND o.status NOT IN ('completed','cancelled')) AND NOT EXISTS(SELECT 1 FROM crew_slots cs WHERE cs.worker_id=s.executor_id AND cs.released_at IS NULL)`, id, a.Role, a.ID)
		if e != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() != 1 {
			c.JSON(409, gin.H{"error": "Смена не найдена или исполнитель занят"})
			return
		}
		if tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"deleted": true})
	})
}
