package main

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ticket struct {
	ID      int64     `json:"id"`
	Owner   string    `json:"owner"`
	OrderID *int64    `json:"order_id"`
	Kind    string    `json:"kind"`
	Subject string    `json:"subject"`
	Status  string    `json:"status"`
	Created time.Time `json:"created_at"`
	Updated time.Time `json:"updated_at"`
}
type ticketMessage struct {
	ID      int64     `json:"id"`
	Sender  string    `json:"sender"`
	Role    string    `json:"role"`
	Body    string    `json:"body"`
	Created time.Time `json:"created_at"`
}

const ticketFields = "t.id,a.name,t.order_id,t.kind,t.subject,t.status,t.created_at,t.updated_at"

func scanTicket(row scanner) (ticket, error) {
	var t ticket
	err := row.Scan(&t.ID, &t.Owner, &t.OrderID, &t.Kind, &t.Subject, &t.Status, &t.Created, &t.Updated)
	return t, err
}
func validMessage(body string) bool {
	n := len([]rune(strings.TrimSpace(body)))
	return n >= 1 && n <= 3000
}
func supportRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/tickets", func(c *gin.Context) {
		a := current(c)
		rows, err := db.Query(c.Request.Context(), "SELECT "+ticketFields+" FROM support_tickets t JOIN accounts a ON a.id=t.owner_id WHERE $1='admin' OR t.owner_id=$2 ORDER BY (t.status='open') DESC,t.updated_at DESC,t.id DESC LIMIT 200", a.Role, a.ID)
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		result := []ticket{}
		for rows.Next() {
			t, e := scanTicket(rows)
			if e != nil {
				c.Status(500)
				return
			}
			result = append(result, t)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, result)
	})
	api.POST("/tickets", func(c *gin.Context) {
		a := current(c)
		if a.Role == "admin" {
			c.Status(403)
			return
		}
		var in struct {
			Kind    string `json:"kind"`
			Subject string `json:"subject"`
			OrderID *int64 `json:"order_id"`
			Body    string `json:"body"`
		}
		if c.ShouldBindJSON(&in) != nil {
			badInput(c, "Некорректный запрос")
			return
		}
		in.Subject = strings.TrimSpace(in.Subject)
		in.Body = strings.TrimSpace(in.Body)
		if (in.Kind != "support" && in.Kind != "dispute") || (in.Kind == "dispute" && in.OrderID == nil) || len([]rune(in.Subject)) < 1 || len([]rune(in.Subject)) > 160 || !validMessage(in.Body) {
			badInput(c, "Укажите тему, сообщение и заказ для спора")
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		if in.OrderID != nil {
			var id int64
			err = tx.QueryRow(ctx, "SELECT id FROM orders WHERE id=$1 AND (($2='client' AND client_id=$3) OR ($2='executor' AND executor_id=$3))", *in.OrderID, a.Role, a.ID).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				c.Status(404)
				return
			}
			if err != nil {
				c.Status(500)
				return
			}
		}
		var id int64
		if tx.QueryRow(ctx, "INSERT INTO support_tickets(owner_id,order_id,kind,subject) VALUES($1,$2,$3,$4) RETURNING id", a.ID, in.OrderID, in.Kind, in.Subject).Scan(&id) != nil {
			c.Status(500)
			return
		}
		if _, err = tx.Exec(ctx, "INSERT INTO support_messages(ticket_id,sender_id,body) VALUES($1,$2,$3)", id, a.ID, in.Body); err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(201, gin.H{"id": id})
	})
	api.GET("/tickets/:id", func(c *gin.Context) {
		a := current(c)
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			c.Status(400)
			return
		}
		ctx := c.Request.Context()
		t, err := scanTicket(db.QueryRow(ctx, "SELECT "+ticketFields+" FROM support_tickets t JOIN accounts a ON a.id=t.owner_id WHERE t.id=$1 AND ($2='admin' OR owner_id=$3)", id, a.Role, a.ID))
		if errors.Is(err, pgx.ErrNoRows) {
			c.Status(404)
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		rows, err := db.Query(ctx, "SELECT m.id,a.name,a.role,m.body,m.created_at FROM support_messages m JOIN accounts a ON a.id=m.sender_id WHERE m.ticket_id=$1 ORDER BY m.id DESC LIMIT 200", id)
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		result := []ticketMessage{}
		for rows.Next() {
			var m ticketMessage
			if rows.Scan(&m.ID, &m.Sender, &m.Role, &m.Body, &m.Created) != nil {
				c.Status(500)
				return
			}
			result = append(result, m)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
			result[i], result[j] = result[j], result[i]
		}
		c.JSON(200, gin.H{"ticket": t, "messages": result})
	})
	api.POST("/tickets/:id/messages", func(c *gin.Context) {
		a := current(c)
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var in struct {
			Body string `json:"body"`
		}
		if err != nil || c.ShouldBindJSON(&in) != nil || !validMessage(in.Body) {
			badInput(c, "Введите сообщение (до 3000 символов)")
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		var status string
		err = tx.QueryRow(ctx, "SELECT status FROM support_tickets WHERE id=$1 AND ($2='admin' OR owner_id=$3) FOR UPDATE", id, a.Role, a.ID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			c.Status(404)
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		if status != "open" {
			c.JSON(409, gin.H{"error": "Обращение закрыто"})
			return
		}
		if _, err = tx.Exec(ctx, "INSERT INTO support_messages(ticket_id,sender_id,body) VALUES($1,$2,$3)", id, a.ID, strings.TrimSpace(in.Body)); err != nil {
			c.Status(500)
			return
		}
		if _, err = tx.Exec(ctx, "UPDATE support_tickets SET updated_at=now() WHERE id=$1", id); err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(201, gin.H{"ok": true})
	})
	api.POST("/tickets/:id/close", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" {
			c.Status(403)
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			c.Status(400)
			return
		}
		tag, err := db.Exec(c.Request.Context(), "UPDATE support_tickets SET status='closed',closed_by=$2,updated_at=now() WHERE id=$1 AND status='open'", id, a.ID)
		if err != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() != 1 {
			c.JSON(409, gin.H{"error": "Обращение уже закрыто или не найдено"})
			return
		}
		c.JSON(200, gin.H{"ok": true})
	})
	api.GET("/notifications", func(c *gin.Context) {
		id := current(c).ID
		ctx := c.Request.Context()
		var count int64
		if db.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE account_id=$1 AND read_at IS NULL", id).Scan(&count) != nil {
			c.Status(500)
			return
		}
		rows, err := db.Query(ctx, "SELECT id,kind,entity_id,message,created_at,read_at FROM notifications WHERE account_id=$1 ORDER BY id DESC LIMIT 100", id)
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		type notice struct {
			ID       int64      `json:"id"`
			Kind     string     `json:"kind"`
			EntityID int64      `json:"entity_id"`
			Message  string     `json:"message"`
			Created  time.Time  `json:"created_at"`
			Read     *time.Time `json:"read_at"`
		}
		result := []notice{}
		for rows.Next() {
			var n notice
			if rows.Scan(&n.ID, &n.Kind, &n.EntityID, &n.Message, &n.Created, &n.Read) != nil {
				c.Status(500)
				return
			}
			result = append(result, n)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"unread": count, "entries": result})
	})
	api.POST("/notifications/read", func(c *gin.Context) {
		var in struct {
			Through int64 `json:"through_id"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Through < 1 {
			badInput(c, "Некорректный идентификатор")
			return
		}
		if _, err := db.Exec(c.Request.Context(), "UPDATE notifications SET read_at=now() WHERE account_id=$1 AND id<=$2 AND read_at IS NULL", current(c).ID, in.Through); err != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"ok": true})
	})
}
