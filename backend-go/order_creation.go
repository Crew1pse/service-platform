package main

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var requestKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,80}$`)

func validRequestKey(key string) bool { return requestKeyPattern.MatchString(key) }

var errKeyConflict = errors.New("request key reused with different payload")

type createOrderRequest struct {
	RequestKey         string    `json:"request_key"`
	ServiceID          int64     `json:"service_id"`
	QuoteRevision      string    `json:"quote_revision"`
	QuotePrice         *int64    `json:"quote_price_minor"`
	Address            string    `json:"address"`
	Latitude           *float64  `json:"latitude"`
	Longitude          *float64  `json:"longitude"`
	WindowStart        time.Time `json:"window_start"`
	WindowEnd          time.Time `json:"window_end"`
	Duration           int       `json:"duration_minutes"`
	Description        string    `json:"description"`
	Competency         string    `json:"competency"`
	AutoMatch          bool      `json:"auto_match"`
	ProviderPreference string    `json:"provider_preference,omitempty"`
}

func orderFingerprint(in createOrderRequest) (string, error) {
	// Request identity is scoped by client and key; hash the normalized payload.
	in.RequestKey = ""
	if in.ProviderPreference == "solo" {
		in.ProviderPreference = ""
	}
	in.Address = strings.TrimSpace(in.Address)
	in.Description = strings.TrimSpace(in.Description)
	in.WindowStart = in.WindowStart.UTC()
	in.WindowEnd = in.WindowEnd.UTC()
	b, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return digest(string(b)), nil
}

// A conflicting INSERT waits for the winner's transaction. On rollback its
// key is free again. No successful request can leave an orphan reservation.
func reserveOrderRequest(ctx context.Context, tx pgx.Tx, clientID int64, in createOrderRequest) (*int64, error) {
	hash, err := orderFingerprint(in)
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO order_creation_requests(client_id,request_key,payload_hash)
 VALUES($1,$2,$3) ON CONFLICT(client_id,request_key) DO NOTHING`, clientID, in.RequestKey, hash)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 1 {
		return nil, nil
	}
	var previous string
	var id *int64
	err = tx.QueryRow(ctx, `SELECT payload_hash,order_id FROM order_creation_requests WHERE client_id=$1 AND request_key=$2`, clientID, in.RequestKey).Scan(&previous, &id)
	if err != nil {
		return nil, err
	}
	if hash != previous {
		return nil, errKeyConflict
	}
	if id == nil {
		return nil, errors.New("incomplete order request")
	}
	return id, nil
}

func createOrderHandler(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if current(c).Role != "client" {
			c.Status(403)
			return
		}
		var in createOrderRequest
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "invalid JSON"})
			return
		}
		in.Address = strings.TrimSpace(in.Address)
		in.Description = strings.TrimSpace(in.Description)
		in.WindowStart = in.WindowStart.UTC()
		in.WindowEnd = in.WindowEnd.UTC()
		if in.ProviderPreference == "" {
			in.ProviderPreference = "solo"
		}
		if !validProviderPreference(in.ProviderPreference) {
			badInput(c, "Некорректный тип поставщика")
			return
		}
		if in.RequestKey != "" && !validRequestKey(in.RequestKey) {
			badInput(c, "Некорректный ключ запроса")
			return
		}
		if len([]rune(in.Description)) > 1500 {
			badInput(c, "Описание до 1500 символов")
			return
		}
		if in.ServiceID < 1 || in.QuoteRevision == "" || in.QuotePrice == nil || len([]rune(in.Address)) < 1 || len([]rune(in.Address)) > 500 {
			c.JSON(400, gin.H{"error": "invalid fields"})
			return
		}

		if (in.Latitude == nil) != (in.Longitude == nil) || (in.Latitude != nil && !(point{*in.Latitude, *in.Longitude}).valid()) {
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
		if in.RequestKey != "" {
			existing, err := reserveOrderRequest(ctx, tx, current(c).ID, in)
			if errors.Is(err, errKeyConflict) {
				c.JSON(409, gin.H{"error": "Ключ запроса уже связан с другой заявкой", "code": "request_key_conflict"})
				return
			}
			if err != nil {
				c.Status(500)
				return
			}
			if existing != nil {
				order, err := scanOrder(tx.QueryRow(ctx, "SELECT "+orderProjection+" FROM orders WHERE "+orderAccess+" AND id=$3", "client", current(c).ID, *existing))
				if err != nil || tx.Commit(ctx) != nil {
					c.Status(500)
					return
				}
				c.Header("Idempotent-Replay", "true")
				c.JSON(201, order)
				return
			}
		}
		// The automatic queue cannot route an order without a point.
		// Exact replays above remain valid for previously accepted requests.
		if in.AutoMatch && in.Latitude == nil {
			badInput(c, "Для автоматического подбора укажите координаты заказа")
			return
		}
		if in.Duration < 15 || in.Duration > 480 || in.WindowStart.IsZero() || !in.WindowEnd.After(time.Now()) || in.WindowEnd.Sub(in.WindowStart) < time.Duration(in.Duration)*time.Minute || in.WindowEnd.Sub(in.WindowStart) > 24*time.Hour || in.WindowStart.After(time.Now().AddDate(0, 0, 90)) {
			c.JSON(400, gin.H{"error": "Проверьте специализацию, интервал и длительность"})
			return
		}
		service, settings, quote, e := loadQuote(ctx, tx, in.ServiceID, in.Duration, true)
		if errors.Is(e, pgx.ErrNoRows) {
			c.JSON(409, gin.H{"error": "Услуга недоступна"})
			return
		}
		if e != nil {
			c.Status(500)
			return
		}
		if in.Competency != "" && competencySkills[in.Competency] != service.Skill {
			badInput(c, "Компетенция не соответствует категории услуги")
			return
		}
		if quote.Revision != in.QuoteRevision || quote.Price != *in.QuotePrice {
			c.JSON(409, gin.H{"error": "Тариф изменился. Рассчитайте стоимость снова."})
			return
		}
		var o Order
		e = tx.QueryRow(ctx, "INSERT INTO orders(title,address,client_id,location,skill,window_start,window_end,duration_minutes,service_id,price_minor,commission_bps,commission_minor,description,competency,auto_match,provider_preference) VALUES($1,$2,$3,ST_SetSRID(ST_MakePoint($5::float8,$4::float8),4326)::geography,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING id,title,address,status,executor,created_at,skill,window_start,window_end,duration_minutes,planned_start,price_minor,description,competency,auto_match,provider_preference", service.Name, in.Address, current(c).ID, in.Latitude, in.Longitude, service.Skill, in.WindowStart, in.WindowEnd, in.Duration, service.ID, quote.Price, settings.BasisPoints, quote.Commission, in.Description, in.Competency, in.AutoMatch, in.ProviderPreference).Scan(&o.ID, &o.Title, &o.Address, &o.Status, &o.Executor, &o.CreatedAt, &o.Skill, &o.WindowStart, &o.WindowEnd, &o.Duration, &o.PlannedStart, &o.Price, &o.Description, &o.Competency, &o.AutoMatch, &o.ProviderPreference)
		if e != nil {
			c.Status(500)
			return
		}
		if _, e = tx.Exec(ctx, "INSERT INTO order_events(order_id,status,executor) VALUES($1,'created','')", o.ID); e != nil {
			c.Status(500)
			return
		}
		if in.RequestKey != "" {
			if _, e = tx.Exec(ctx, "UPDATE order_creation_requests SET order_id=$3 WHERE client_id=$1 AND request_key=$2", current(c).ID, in.RequestKey, o.ID); e != nil {
				c.Status(500)
				return
			}
		}
		if tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}

		c.JSON(201, o)
	}
}
