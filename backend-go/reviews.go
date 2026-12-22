package main

import (
	"errors"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func reviewRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.POST("/orders/:id/review", func(c *gin.Context) {
		a := current(c)
		if a.Role != "client" {
			c.Status(403)
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var in struct {
			Rating  int    `json:"rating"`
			Comment string `json:"comment"`
		}
		if err != nil || c.ShouldBindJSON(&in) != nil || in.Rating < 1 || in.Rating > 5 || len([]rune(in.Comment)) > 1000 {
			badInput(c, "Оценка должна быть от 1 до 5, комментарий не длиннее 1000 символов")
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		var worker int64
		err = tx.QueryRow(ctx, "SELECT executor_id FROM orders WHERE id=$1 AND client_id=$2 AND status='completed' AND executor_id IS NOT NULL FOR SHARE", id, a.ID).Scan(&worker)
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(409, gin.H{"error": "Отзыв доступен только для своего выполненного заказа"})
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		tag, err := tx.Exec(ctx, "INSERT INTO order_reviews(order_id,client_id,executor_id,rating,comment) VALUES($1,$2,$3,$4,$5) ON CONFLICT(order_id) DO NOTHING", id, a.ID, worker, in.Rating, strings.TrimSpace(in.Comment))
		if err != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() != 1 {
			c.JSON(409, gin.H{"error": "Отзыв уже оставлен"})
			return
		}
		if tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(201, gin.H{"ok": true})
	})
}
