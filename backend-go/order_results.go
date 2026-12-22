package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const orderAccess = "($1='admin' OR ($1='client' AND client_id=$2) OR ($1='executor' AND executor_id=$2))"
const orderProjection = `id,title,address,status,executor,created_at,skill,window_start,window_end,duration_minutes,planned_start,price_minor,
CASE WHEN $1='client' THEN NULL ELSE price_minor-commission_minor END,
(SELECT rating FROM order_reviews WHERE order_id=orders.id),
(SELECT comment FROM order_reviews WHERE order_id=orders.id),description,competency,auto_match,offer_expires_at,
(SELECT count(*)::integer FROM dispatch_offers WHERE order_id=orders.id),last_match_attempt,CASE WHEN status='in_progress' THEN estimated_finish_at END,provider_preference,provider_id,provider_kind,provider_name`

func scanOrder(row pgx.Row) (Order, error) {
	var o Order
	err := row.Scan(&o.ID, &o.Title, &o.Address, &o.Status, &o.Executor, &o.CreatedAt, &o.Skill, &o.WindowStart, &o.WindowEnd, &o.Duration, &o.PlannedStart, &o.Price, &o.Net, &o.ReviewRating, &o.ReviewComment, &o.Description, &o.Competency, &o.AutoMatch, &o.OfferExpires, &o.OfferAttempts, &o.LastMatch, &o.EstimatedFinish, &o.ProviderPreference, &o.ProviderID, &o.ProviderKind, &o.ProviderName)
	return o, err
}

type orderPageFilters struct {
	Scope, Status, Skill, Query string
	ID                          int64
	Limit, Offset               int
}

var knownOrderStatuses = map[string]bool{
	"created": true, "offered": true, "accepted": true, "on_the_way": true, "arrived": true,
	"in_progress": true, "awaiting_confirmation": true, "completed": true, "cancelled": true,
}

func parseOrderFilters(get func(string) string) (orderPageFilters, error) {
	f := orderPageFilters{Scope: get("scope"), Status: get("status"), Skill: get("skill"), Query: strings.TrimSpace(get("q")), Limit: 20}
	if f.Scope == "" {
		f.Scope = "all"
	}
	switch f.Scope {
	case "all", "offered", "active", "history":
	default:
		return f, errors.New("Неизвестный раздел заявок")
	}
	if f.Status != "" && !knownOrderStatuses[f.Status] {
		return f, errors.New("Неизвестный статус")
	}
	if f.Skill != "" && !validSkill(f.Skill) {
		return f, errors.New("Неизвестная категория")
	}
	if utf8.RuneCountInString(f.Query) > 160 {
		return f, errors.New("Поиск: до 160 символов")
	}
	if s := get("id"); s != "" {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id < 1 {
			return f, errors.New("Некорректный номер заявки")
		}
		f.ID = id
	}
	for _, param := range []struct {
		name     string
		target   *int
		min, max int
	}{{"limit", &f.Limit, 1, 100}, {"offset", &f.Offset, 0, 1000000}} {
		if s := get(param.name); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < param.min || n > param.max {
				return f, fmt.Errorf("Некорректный параметр %s", param.name)
			}
			*param.target = n
		}
	}
	return f, nil
}

func (f orderPageFilters) predicate(a account) (string, []any) {
	where := orderAccess
	args := []any{a.Role, a.ID}
	add := func(expression string, value any) {
		args = append(args, value)
		where += " AND " + fmt.Sprintf(expression, len(args))
	}
	switch f.Scope {
	case "offered":
		where += " AND status='offered'"
	case "active":
		where += " AND status IN ('accepted','on_the_way','arrived','in_progress','awaiting_confirmation')"
	case "history":
		where += " AND status IN ('completed','cancelled')"
	}
	if f.Status != "" {
		add("status=$%d", f.Status)
	}
	if f.Skill != "" {
		add("skill=$%d", f.Skill)
	}
	if f.ID != 0 {
		add("id=$%d", f.ID)
	}
	if f.Query != "" {
		if id, err := strconv.ParseInt(strings.TrimPrefix(f.Query, "#"), 10, 64); err == nil && id > 0 {
			add("id=$%d", id)
		} else {
			add("strpos(lower(concat_ws(' ',title,address,executor)),lower($%d))>0", f.Query)
		}
	}
	return where, args
}

type orderPageResult struct {
	Items  []Order `json:"items"`
	Total  int64   `json:"total"`
	Limit  int     `json:"limit"`
	Offset int     `json:"offset"`
}

func orderResultsRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/orders/page", func(c *gin.Context) {
		f, err := parseOrderFilters(c.Query)
		if err != nil {
			badInput(c, err.Error())
			return
		}
		ctx := c.Request.Context()
		tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		where, args := f.predicate(current(c))
		result := orderPageResult{Items: []Order{}, Limit: f.Limit, Offset: f.Offset}
		if err = tx.QueryRow(ctx, "SELECT count(*) FROM orders WHERE "+where, args...).Scan(&result.Total); err != nil {
			c.Status(500)
			return
		}
		query := "SELECT " + orderProjection + " FROM orders WHERE " + where + fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
		rows, err := tx.Query(ctx, query, append(args, f.Limit, f.Offset)...)
		if err != nil {
			c.Status(500)
			return
		}
		for rows.Next() {
			o, err := scanOrder(rows)
			if err != nil {
				rows.Close()
				c.Status(500)
				return
			}
			result.Items = append(result.Items, o)
		}
		rows.Close()
		if rows.Err() != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, result)
	})
	api.GET("/orders/summary", func(c *gin.Context) {
		a := current(c)
		var total, active, completed int64
		err := db.QueryRow(c.Request.Context(), "SELECT count(*), count(*) FILTER (WHERE status NOT IN ('completed','cancelled')), count(*) FILTER (WHERE status='completed') FROM orders WHERE "+orderAccess, a.Role, a.ID).Scan(&total, &active, &completed)
		if err != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"total": total, "active": active, "completed": completed})
	})

	api.GET("/orders/:id", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id < 1 {
			badInput(c, "Некорректный номер заявки")
			return
		}
		a := current(c)
		o, err := scanOrder(db.QueryRow(c.Request.Context(), "SELECT "+orderProjection+" FROM orders WHERE "+orderAccess+" AND id=$3", a.Role, a.ID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(404, gin.H{"error": "Заявка не найдена"})
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		c.JSON(200, o)
	})
}

func migrateReports(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE INDEX IF NOT EXISTS orders_created_idx ON orders(created_at);
CREATE INDEX IF NOT EXISTS orders_client_page_idx ON orders(client_id,id DESC);
CREATE INDEX IF NOT EXISTS orders_executor_page_idx ON orders(executor_id,id DESC);
CREATE INDEX IF NOT EXISTS orders_planned_idx ON orders(planned_start) WHERE planned_start IS NOT NULL;
CREATE INDEX IF NOT EXISTS settlements_created_idx ON order_settlements(created_at);
CREATE INDEX IF NOT EXISTS shifts_start_idx ON work_shifts(starts_at);
`)
	return err
}

func parseInterval(from, to string, max time.Duration) (time.Time, time.Time, error) {
	start, e := time.Parse(time.RFC3339, from)
	end, e2 := time.Parse(time.RFC3339, to)
	if e != nil || e2 != nil || !end.After(start) || end.Sub(start) > max {
		return time.Time{}, time.Time{}, errors.New("Некорректный интервал дат")
	}
	return start.UTC(), end.UTC(), nil
}
