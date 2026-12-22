package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func matchingRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.POST("/catalog/analyze", func(c *gin.Context) {
		if current(c).Role != "client" && current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var in struct {
			Description string `json:"description"`
		}
		if c.ShouldBindJSON(&in) != nil || strings.TrimSpace(in.Description) == "" || len([]rune(in.Description)) > 1500 {
			badInput(c, "Опишите задачу (до 1500 символов)")
			return
		}
		body, _ := json.Marshal(in)
		req, err := http.NewRequestWithContext(c.Request.Context(), "POST", strings.TrimRight(os.Getenv("OPTIMIZER_URL"), "/")+"/internal/analyze", bytes.NewReader(body))
		if err != nil {
			c.Status(502)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			c.JSON(502, gin.H{"error": "Сервис анализа недоступен"})
			return
		}
		defer res.Body.Close()
		var result struct {
			Skill      string   `json:"skill"`
			Competency string   `json:"competency"`
			Evidence   []string `json:"evidence"`
			Ambiguous  bool     `json:"ambiguous"`
		}
		if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&result) != nil {
			c.Status(502)
			return
		}
		competencySkill, knownCompetency := competencySkills[result.Competency]
		if (result.Skill != "" && !validSkill(result.Skill)) ||
			(result.Competency != "" && (!knownCompetency || competencySkill != result.Skill)) ||
			len(result.Evidence) > 12 {
			c.Status(502)
			return
		}
		c.JSON(200, result)
	})
	api.PUT("/workers/:id/competencies", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var in struct {
			Codes []string `json:"codes"`
		}
		if err != nil || c.ShouldBindJSON(&in) != nil || len(in.Codes) > len(competencySkills) {
			badInput(c, "Некорректные компетенции")
			return
		}
		seen := map[string]bool{}
		for _, code := range in.Codes {
			if competencySkills[code] == "" || seen[code] {
				badInput(c, "Неизвестная или повторная компетенция")
				return
			}
			seen[code] = true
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
		var eligible bool
		if tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM accounts WHERE id=$1 AND role='executor' AND approved AND email_verified
   AND NOT EXISTS(SELECT 1 FROM orders WHERE executor_id=$1 AND status NOT IN ('completed','cancelled')) AND NOT EXISTS(SELECT 1 FROM crew_slots cs WHERE cs.worker_id=$1 AND cs.released_at IS NULL))`, id).Scan(&eligible) != nil {
			c.Status(500)
			return
		}
		if !eligible {
			c.JSON(409, gin.H{"error": "Исполнитель недоступен или занят"})
			return
		}
		if _, err = tx.Exec(ctx, "DELETE FROM worker_competencies WHERE executor_id=$1", id); err != nil {
			c.Status(500)
			return
		}
		for _, code := range in.Codes {
			if _, err = tx.Exec(ctx, "INSERT INTO worker_competencies(executor_id,code) VALUES($1,$2)", id, code); err != nil {
				c.Status(500)
				return
			}
		}
		if tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"ok": true})
	})
	api.PUT("/orders/:id/automatic", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" && a.Role != "client" {
			c.Status(403)
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if err != nil || id < 1 || c.ShouldBindJSON(&in) != nil || in.Enabled == nil {
			badInput(c, "Некорректный запрос")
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
		tag, err := tx.Exec(ctx, "UPDATE orders SET auto_match=$2,last_match_attempt=NULL,match_due_at=clock_timestamp(),match_lease_token=NULL,match_lease_until=NULL,match_search_count=0 WHERE id=$1 AND status='created' AND ($3='admin' OR client_id=$4) AND (NOT $2 OR location IS NOT NULL)", id, *in.Enabled, a.Role, a.ID)
		if err != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() != 1 {
			c.JSON(409, gin.H{"error": "Заказ уже назначен, недоступен или не содержит координат для подбора"})
			return
		}
		if tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"ok": true})
	})

	api.GET("/admin/matching/history", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		// Only fully observed outcomes. Cancellation and pending/in-progress
		// offers are not negatives; they do not have a known completion label.
		rows, err := db.Query(c.Request.Context(), `SELECT features,(status='completed'),COALESCE(completed_at,responded_at) FROM
   (SELECT features,status,completed_at,responded_at,id FROM dispatch_offers
    WHERE features IS NOT NULL AND source<>'legacy' AND status IN ('completed','declined','expired')
    ORDER BY COALESCE(completed_at,responded_at) DESC,id DESC LIMIT 5000) history
   ORDER BY COALESCE(completed_at,responded_at),id`)
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		type sample struct {
			Features   matchFeatures `json:"features"`
			Completed  bool          `json:"completed"`
			ObservedAt time.Time     `json:"observed_at"`
		}
		result := []sample{}
		for rows.Next() {
			var item sample
			if rows.Scan(&item.Features, &item.Completed, &item.ObservedAt) != nil {
				c.Status(500)
				return
			}
			result = append(result, item)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"schema_version": 1, "samples": result})
	})
}
