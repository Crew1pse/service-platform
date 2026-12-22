package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type financeTotals struct {
	Gross        int64 `json:"gross_minor"`
	Commission   int64 `json:"commission_minor"`
	Organization int64 `json:"organization_minor"`
	Net          int64 `json:"net_minor"`
	Requested    int64 `json:"requested_minor"`
	Paid         int64 `json:"paid_minor"`
	Available    int64 `json:"available_minor"`
}

// A nil owner is an admin-wide aggregation. Read all aggregates in a single
// statement to ensure a consistent snapshot while orders are being completed.
func financeBalance(ctx context.Context, q commerceQuerier, owner *int64) (financeTotals, error) {
	var s financeTotals
	err := q.QueryRow(ctx, `
 SELECT COALESCE((SELECT sum(gross_minor) FROM worker_accruals WHERE $1::bigint IS NULL OR executor_id=$1),0)::bigint,
 COALESCE((SELECT sum(commission_minor) FROM worker_accruals WHERE $1::bigint IS NULL OR executor_id=$1),0)::bigint,
 COALESCE((SELECT sum(organization_minor) FROM worker_accruals WHERE $1::bigint IS NULL OR executor_id=$1),0)::bigint,
 COALESCE((SELECT sum(net_minor) FROM worker_accruals WHERE $1::bigint IS NULL OR executor_id=$1),0)::bigint,
 COALESCE((SELECT sum(amount_minor) FROM payout_requests WHERE status='requested' AND ($1::bigint IS NULL OR executor_id=$1)),0)::bigint,
 COALESCE((SELECT sum(amount_minor) FROM payout_requests WHERE status='paid' AND ($1::bigint IS NULL OR executor_id=$1)),0)::bigint
 `, owner).Scan(&s.Gross, &s.Commission, &s.Organization, &s.Net, &s.Requested, &s.Paid)
	s.Available = s.Net - s.Requested - s.Paid
	return s, err
}

type settlement struct {
	Source       string    `json:"source"`
	Position     int       `json:"position"`
	Organization int64     `json:"organization_minor"`
	OrderID      int64     `json:"order_id"`
	ExecutorID   int64     `json:"executor_id"`
	Executor     string    `json:"executor"`
	Title        string    `json:"title"`
	Gross        int64     `json:"gross_minor"`
	Commission   int64     `json:"commission_minor"`
	Net          int64     `json:"net_minor"`
	Created      time.Time `json:"created_at"`
}
type payout struct {
	ID         int64      `json:"id"`
	ExecutorID int64      `json:"executor_id"`
	Executor   string     `json:"executor"`
	Amount     int64      `json:"amount_minor"`
	Status     string     `json:"status"`
	Created    time.Time  `json:"created_at"`
	Resolved   *time.Time `json:"resolved_at"`
}

// Both creation and replay return the receipt of the recorded operation.
type payoutReceipt struct {
	ID     int64  `json:"id"`
	Amount int64  `json:"amount_minor"`
	Status string `json:"status"`
}

func canReadFinance(a account) bool { return a.Role == "executor" || a.Role == "admin" }
func financeOwner(a account) *int64 {
	if a.Role == "admin" {
		return nil
	}
	return &a.ID
}

func financeRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/finance", func(c *gin.Context) {
		a := current(c)
		if !canReadFinance(a) {
			c.Status(403)
			return
		}
		totals, err := financeBalance(c.Request.Context(), db, financeOwner(a))
		if err != nil {
			c.Status(500)
			return
		}
		rows, err := db.Query(c.Request.Context(), `SELECT s.source,s.position,s.order_id,s.executor_id,s.executor,s.title,s.gross_minor,s.commission_minor,s.organization_minor,s.net_minor,s.created_at
   FROM worker_accruals s
   WHERE $1::bigint IS NULL OR s.executor_id=$1 ORDER BY s.created_at DESC,s.source,s.order_id DESC,s.position LIMIT 200`, financeOwner(a))
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		entries := []settlement{}
		for rows.Next() {
			var s settlement
			if rows.Scan(&s.Source, &s.Position, &s.OrderID, &s.ExecutorID, &s.Executor, &s.Title, &s.Gross, &s.Commission, &s.Organization, &s.Net, &s.Created) != nil {
				c.Status(500)
				return
			}
			entries = append(entries, s)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"totals": totals, "entries": entries})
	})
	api.GET("/payouts", func(c *gin.Context) {
		a := current(c)
		if !canReadFinance(a) {
			c.Status(403)
			return
		}
		rows, err := db.Query(c.Request.Context(), `SELECT p.id,p.executor_id,a.name,p.amount_minor,p.status,p.created_at,p.resolved_at
   FROM payout_requests p JOIN accounts a ON a.id=p.executor_id WHERE $1::bigint IS NULL OR executor_id=$1
   ORDER BY (p.status='requested') DESC,p.id DESC LIMIT 200`, financeOwner(a))
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		entries := []payout{}
		for rows.Next() {
			var p payout
			if rows.Scan(&p.ID, &p.ExecutorID, &p.Executor, &p.Amount, &p.Status, &p.Created, &p.Resolved) != nil {
				c.Status(500)
				return
			}
			entries = append(entries, p)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, entries)
	})
	api.POST("/payouts", func(c *gin.Context) {
		a := current(c)
		if a.Role != "executor" {
			c.Status(403)
			return
		}
		var in struct {
			Amount int64  `json:"amount_minor"`
			Key    string `json:"request_key"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Amount < 1 || in.Amount > 100000000000 || len(in.Key) < 16 || len(in.Key) > 80 || strings.TrimSpace(in.Key) != in.Key {
			c.JSON(400, gin.H{"error": "Некорректная сумма или ключ запроса", "code": "invalid_payout"})
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		// Serialize all withdrawal requests for this worker before checking balance.
		var locked int64
		if tx.QueryRow(ctx, "SELECT id FROM accounts WHERE id=$1 FOR UPDATE", a.ID).Scan(&locked) != nil {
			c.Status(500)
			return
		}
		var receipt payoutReceipt
		err = tx.QueryRow(ctx, "SELECT id,amount_minor,status FROM payout_requests WHERE executor_id=$1 AND request_key=$2", a.ID, in.Key).Scan(&receipt.ID, &receipt.Amount, &receipt.Status)
		if err == nil {
			if receipt.Amount != in.Amount {
				c.JSON(409, gin.H{"error": "Ключ уже использован для другой суммы. Проверьте историю выплат.", "code": "request_key_conflict"})
				return
			}
			c.JSON(200, receipt)
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			c.Status(500)
			return
		}
		totals, err := financeBalance(ctx, tx, &a.ID)
		if err != nil {
			c.Status(500)
			return
		}
		if in.Amount > totals.Available {
			c.JSON(409, gin.H{"error": "Недостаточно доступных средств", "code": "insufficient_funds"})
			return
		}
		var id int64
		if tx.QueryRow(ctx, "INSERT INTO payout_requests(executor_id,amount_minor,request_key) VALUES($1,$2,$3) RETURNING id", a.ID, in.Amount, in.Key).Scan(&id) != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(201, payoutReceipt{ID: id, Amount: in.Amount, Status: "requested"})
	})
	api.PATCH("/payouts/:id", func(c *gin.Context) {
		a := current(c)
		if a.Role != "admin" {
			c.Status(403)
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var in struct {
			Status string `json:"status"`
		}
		if err != nil || id < 1 || c.ShouldBindJSON(&in) != nil || (in.Status != "paid" && in.Status != "rejected") {
			badInput(c, "Некорректное решение")
			return
		}
		// Both paid and requested reserve funds. Rejecting only releases them.
		tag, err := db.Exec(c.Request.Context(), "UPDATE payout_requests SET status=$2,resolved_at=now(),resolved_by=$3 WHERE id=$1 AND status='requested'", id, in.Status, a.ID)
		if err != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() != 1 {
			c.JSON(409, gin.H{"error": "Заявка отсутствует или уже обработана"})
			return
		}
		c.JSON(200, gin.H{"ok": true})
	})
}

func settleOrder(ctx context.Context, tx pgx.Tx, id int64) error {
	// Historical orders without a V9 quote remain unpriced; never infer or
	// retroactively charge a price. The order PK prevents duplicate accruals.
	_, err := tx.Exec(ctx, `INSERT INTO order_settlements(order_id,executor_id,gross_minor,commission_minor)
 SELECT id,executor_id,price_minor,commission_minor FROM orders
 WHERE id=$1 AND status='completed' AND price_minor IS NOT NULL AND executor_id IS NOT NULL`, id)
	return err
}
