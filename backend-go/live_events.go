package main

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Events are invalidations, not message data. The normal authenticated API
// remains the source of truth, including membership checks for every read.
type eventHub struct {
	mu      sync.Mutex
	clients map[int64]map[chan struct{}]struct{}
	total   int
}

func newEventHub() *eventHub {
	return &eventHub{clients: make(map[int64]map[chan struct{}]struct{})}
}

func (h *eventHub) subscribe(id int64) (chan struct{}, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.total >= 512 || len(h.clients[id]) >= 6 {
		return nil, nil, false
	}
	ch := make(chan struct{}, 1)
	if h.clients[id] == nil {
		h.clients[id] = make(map[chan struct{}]struct{})
	}
	h.clients[id][ch] = struct{}{}
	h.total++
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			delete(h.clients[id], ch)
			h.total--
			if len(h.clients[id]) == 0 {
				delete(h.clients, id)
			}
		})
	}, true
}

func (h *eventHub) publish(id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for accountID, clients := range h.clients {
		if id != 0 && id != accountID {
			continue
		}
		for ch := range clients {
			// A slow browser needs one refresh, not an unbounded queue.
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}

// A dedicated connection LISTENs on every API replica. PostgreSQL sends
// NOTIFY only after commit; a lost connection triggers a full refresh on
// reconnect. No chat body, token, or address is delivered through this channel.
func (h *eventHub) listen(ctx context.Context, db *pgxpool.Pool) {
	for ctx.Err() == nil {
		connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		conn, err := pgx.ConnectConfig(connectCtx, db.Config().ConnConfig.Copy())
		cancel()
		if err == nil {
			listenCtx, stop := context.WithTimeout(ctx, 5*time.Second)
			_, err = conn.Exec(listenCtx, "LISTEN platform_live")
			stop()
			if err == nil {
				h.publish(0)
				for ctx.Err() == nil {
					event, e := conn.WaitForNotification(ctx)
					if e != nil {
						err = e
						break
					}
					if id, e := strconv.ParseInt(event.Payload, 10, 64); e == nil && id > 0 {
						h.publish(id)
					}
				}
			}
			closeCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
			_ = conn.Close(closeCtx)
			stop()
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("live events listener disconnected: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func migrateLiveEvents(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE OR REPLACE FUNCTION notify_live_inbox() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 PERFORM pg_notify('platform_live',NEW.account_id::text);
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS platform_live_inbox ON notifications;
CREATE TRIGGER platform_live_inbox AFTER INSERT OR UPDATE OF read_at ON notifications
 FOR EACH ROW EXECUTE FUNCTION notify_live_inbox();
CREATE OR REPLACE FUNCTION notify_live_chat() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 PERFORM pg_notify('platform_live',NEW.sender_id::text);
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS platform_live_chat ON order_chat_messages;
CREATE TRIGGER platform_live_chat AFTER INSERT ON order_chat_messages
 FOR EACH ROW EXECUTE FUNCTION notify_live_chat();
CREATE OR REPLACE FUNCTION notify_live_order() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status IS DISTINCT FROM OLD.status OR NEW.executor_id IS DISTINCT FROM OLD.executor_id
 OR NEW.planned_start IS DISTINCT FROM OLD.planned_start OR NEW.estimated_finish_at IS DISTINCT FROM OLD.estimated_finish_at THEN
  PERFORM pg_notify('platform_live',id::text) FROM accounts WHERE role='admin'
   OR id=NEW.client_id OR id=NEW.executor_id OR id=OLD.executor_id;
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS platform_live_order ON orders;
CREATE TRIGGER platform_live_order AFTER UPDATE OF status,executor_id,planned_start,estimated_finish_at ON orders
 FOR EACH ROW EXECUTE FUNCTION notify_live_order();
`)
	return err
}

func liveSessionValid(ctx context.Context, db *pgxpool.Pool, id int64, token string) bool {
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var valid bool
	err := db.QueryRow(checkCtx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN accounts a ON a.id=s.account_id
 WHERE s.token=$1 AND s.account_id=$2 AND s.expires_at>now() AND a.approved AND a.email_verified)`, digest(token), id).Scan(&valid)
	return err == nil && valid
}

func liveEvents(db *pgxpool.Pool, hub *eventHub) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := current(c).ID
		token, _ := c.Cookie("session")
		ch, unsubscribe, ok := hub.subscribe(id)
		if !ok {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "Слишком много открытых подключений"})
			return
		}
		defer unsubscribe()
		// The separate subscriber cap now protects the established stream;
		// release the short-lived admission permits for other requests.
		releaseEventHandshake(c)
		ctx := c.Request.Context()
		c.Header("Content-Type", "text/event-stream; charset=utf-8")
		c.Header("Cache-Control", "no-cache, no-store")
		c.Header("X-Accel-Buffering", "no")
		c.Header("X-Content-Type-Options", "nosniff")
		controller := http.NewResponseController(c.Writer)
		write := func(event string) bool {
			// ResponseController is supported by net/http's writer. Some
			// wrappers do not implement deadlines; requests still cancel.
			_ = controller.SetWriteDeadline(time.Now().Add(25 * time.Second))
			if _, err := c.Writer.WriteString(event); err != nil {
				return false
			}
			c.Writer.Flush()
			return true
		}
		if !write("retry: 3000\nevent: refresh\ndata: {}\n\n") {
			return
		}
		heartbeat := time.NewTicker(20 * time.Second)
		defer heartbeat.Stop()
		// Finite streams periodically force full HTTP authentication.
		lifetime := time.NewTimer(5 * time.Minute)
		defer lifetime.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-lifetime.C:
				return
			case <-ch:
				if !liveSessionValid(ctx, db, id, token) || !write("event: refresh\ndata: {}\n\n") {
					return
				}
			case <-heartbeat.C:
				if !liveSessionValid(ctx, db, id, token) || !write(": heartbeat\n\n") {
					return
				}
			}
		}
	}
}
