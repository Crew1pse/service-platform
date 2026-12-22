package main

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

type orderEvent struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// Authorize and retrieve in one SQL statement: a reassigned worker must
// never acquire history for an order that is no longer visible to them.
// The event projection contains no previous workers' names.
func orderHistoryRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/orders/:id/history", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id < 1 {
			badInput(c, "Некорректный номер заявки")
			return
		}
		a := current(c)
		rows, err := db.Query(c.Request.Context(), `
SELECT e.id, e.status, e.created_at
FROM orders o
LEFT JOIN LATERAL (
    SELECT id, status, created_at FROM order_events
    WHERE order_id=o.id ORDER BY id DESC LIMIT 100
) e ON true
WHERE o.id=$1 AND ($2='admin' OR ($2='client' AND o.client_id=$3) OR ($2='executor' AND o.executor_id=$3))
ORDER BY e.id DESC`, id, a.Role, a.ID)
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		events := []orderEvent{}
		visible := false
		for rows.Next() {
			visible = true
			var eventID *int64
			var status *string
			var createdAt *time.Time
			if err := rows.Scan(&eventID, &status, &createdAt); err != nil {
				c.Status(500)
				return
			}
			if eventID != nil && status != nil && createdAt != nil {
				events = append(events, orderEvent{*eventID, *status, *createdAt})
			}
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		if !visible {
			c.JSON(404, gin.H{"error": "Заявка не найдена"})
			return
		}
		c.JSON(200, events)
	})
}
