package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type chatMessage struct {
	ID        int64     `json:"id"`
	Sender    string    `json:"sender"`
	Mine      bool      `json:"mine"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}
type chatThread struct {
	ClientID, ExecutorID int64
	Status               string
}

func (t chatThread) writable() bool {
	switch t.Status {
	case "accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation":
		return true
	default:
		return false
	}
}

var errChatUnavailable = errors.New("chat unavailable")

// Lock the order while checking membership. A status change or reassignment
// cannot slip between this check and the message insert/read.
func loadChatThread(ctx context.Context, tx pgx.Tx, id int64, a account, write bool) (chatThread, error) {
	var t chatThread
	var client, executor *int64
	lock := " FOR SHARE"
	if write {
		lock = " FOR UPDATE"
	}
	err := tx.QueryRow(ctx, `SELECT client_id,executor_id,status FROM orders WHERE id=$1
	AND (($2='client' AND client_id=$3) OR ($2='executor' AND executor_id=$3))`+lock, id, a.Role, a.ID).Scan(&client, &executor, &t.Status)
	if err != nil {
		return t, err
	}
	if client == nil || executor == nil || !(t.writable() || t.Status == "completed" || t.Status == "cancelled") {
		return t, errChatUnavailable
	}
	t.ClientID, t.ExecutorID = *client, *executor
	return t, nil
}

func chatError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		c.JSON(404, gin.H{"error": "Переписка не найдена"})
	case errors.Is(err, errChatUnavailable):
		c.JSON(409, gin.H{"error": "Чат доступен после принятия заказа мастером"})
	default:
		c.JSON(500, gin.H{"error": "Не удалось получить переписку"})
	}
}
func orderChatID(c *gin.Context) (int64, bool) {
	if current(c).Role != "client" && current(c).Role != "executor" {
		c.Status(403)
		return 0, false
	}
	id, e := strconv.ParseInt(c.Param("id"), 10, 64)
	if e != nil || id < 1 {
		badInput(c, "Некорректный номер заявки")
		return 0, false
	}
	return id, true
}

type chatCursor struct{ after, before int64 }

func parseChatCursor(after, before string) (chatCursor, error) {
	var cursor chatCursor
	if after != "" && before != "" {
		return cursor, errors.New("Используйте только один курсор")
	}
	for _, p := range []struct {
		value  string
		target *int64
	}{{after, &cursor.after}, {before, &cursor.before}} {
		if p.value == "" {
			continue
		}
		n, e := strconv.ParseInt(p.value, 10, 64)
		if e != nil || n < 1 {
			return cursor, errors.New("Некорректный курсор")
		}
		*p.target = n
	}
	return cursor, nil
}

const chatPageSize = 50
const chatFields = "m.id,a.name,m.sender_id=$3,m.body,m.created_at"

func orderChatRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/orders/:id/chat", func(c *gin.Context) {
		id, ok := orderChatID(c)
		if !ok {
			return
		}
		cursor, e := parseChatCursor(c.Query("after"), c.Query("before"))
		if e != nil {
			badInput(c, e.Error())
			return
		}
		ctx := c.Request.Context()
		tx, e := db.Begin(ctx)
		if e != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		a := current(c)
		t, e := loadChatThread(ctx, tx, id, a, false)
		if e != nil {
			chatError(c, e)
			return
		}
		query := "SELECT " + chatFields + " FROM order_chat_messages m JOIN accounts a ON a.id=m.sender_id WHERE m.order_id=$1 AND m.executor_id=$2"
		args := []any{id, t.ExecutorID, a.ID}
		switch {
		case cursor.after != 0:
			query += " AND m.id>$4 ORDER BY m.id ASC"
			args = append(args, cursor.after)
		case cursor.before != 0:
			query += " AND m.id<$4 ORDER BY m.id DESC"
			args = append(args, cursor.before)
		default:
			query += " ORDER BY m.id DESC"
		}
		rows, e := tx.Query(ctx, query+" LIMIT 51", args...)
		if e != nil {
			c.Status(500)
			return
		}
		out := []chatMessage{}
		for rows.Next() {
			var m chatMessage
			if rows.Scan(&m.ID, &m.Sender, &m.Mine, &m.Body, &m.CreatedAt) != nil {
				rows.Close()
				c.Status(500)
				return
			}
			out = append(out, m)
		}
		rows.Close()
		if rows.Err() != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		more := len(out) > chatPageSize
		if more {
			out = out[:chatPageSize]
		}
		if cursor.after == 0 {
			for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
				out[i], out[j] = out[j], out[i]
			}
		}
		c.JSON(200, gin.H{"messages": out, "has_more": more, "writable": t.writable()})
	})
	api.POST("/orders/:id/chat", func(c *gin.Context) {
		id, ok := orderChatID(c)
		if !ok {
			return
		}
		var in struct {
			Body       string `json:"body"`
			RequestKey string `json:"request_key"`
		}
		if c.ShouldBindJSON(&in) != nil {
			badInput(c, "Некорректное сообщение")
			return
		}
		in.Body = strings.TrimSpace(in.Body)
		if !validRequestKey(in.RequestKey) || utf8.RuneCountInString(in.Body) < 1 || utf8.RuneCountInString(in.Body) > 2000 {
			badInput(c, "Сообщение должно содержать от 1 до 2000 символов и ключ запроса")
			return
		}
		ctx := c.Request.Context()
		tx, e := db.Begin(ctx)
		if e != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		a := current(c)
		t, e := loadChatThread(ctx, tx, id, a, true)
		if e != nil {
			chatError(c, e)
			return
		}
		var m chatMessage
		e = tx.QueryRow(ctx, "SELECT "+chatFields+" FROM order_chat_messages m JOIN accounts a ON a.id=m.sender_id WHERE m.order_id=$1 AND m.executor_id=$2 AND m.sender_id=$3 AND m.request_key=$4", id, t.ExecutorID, a.ID, in.RequestKey).Scan(&m.ID, &m.Sender, &m.Mine, &m.Body, &m.CreatedAt)
		if e == nil {
			if m.Body != in.Body {
				c.JSON(409, gin.H{"error": "Ключ сообщения уже использован"})
				return
			}
			if tx.Commit(ctx) != nil {
				c.Status(500)
				return
			}
			c.JSON(201, m)
			return
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			c.Status(500)
			return
		}
		if !t.writable() {
			c.JSON(409, gin.H{"error": "Переписка закрыта для новых сообщений"})
			return
		}
		var recent int
		if tx.QueryRow(ctx, "SELECT count(*) FROM order_chat_messages WHERE order_id=$1 AND sender_id=$2 AND created_at>now()-interval '1 minute'", id, a.ID).Scan(&recent) != nil {
			c.Status(500)
			return
		}
		if recent >= 30 {
			c.JSON(429, gin.H{"error": "Слишком много сообщений. Повторите через минуту."})
			return
		}
		e = tx.QueryRow(ctx, `INSERT INTO order_chat_messages(order_id,executor_id,sender_id,request_key,body)
		VALUES($1,$2,$3,$4,$5) RETURNING id,created_at`, id, t.ExecutorID, a.ID, in.RequestKey, in.Body).Scan(&m.ID, &m.CreatedAt)
		if e != nil {
			c.Status(500)
			return
		}
		recipient := t.ClientID
		if a.Role == "client" {
			recipient = t.ExecutorID
		}
		_, e = tx.Exec(ctx, `INSERT INTO notifications(account_id,kind,entity_id,message)
		VALUES($1,'chat',$2::bigint,'Новое сообщение по заказу #'||($2::bigint)::text)`, recipient, id)
		if e != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		m.Sender, m.Mine, m.Body = a.Name, true, in.Body
		c.JSON(201, m)
	})
}
