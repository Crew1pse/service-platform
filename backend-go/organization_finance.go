package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type organizationBalance struct {
	Net       int64 `json:"net_minor"`
	Requested int64 `json:"requested_minor"`
	Paid      int64 `json:"paid_minor"`
	Available int64 `json:"available_minor"`
}

type organizationEntry struct {
	RequestID int64     `json:"request_id"`
	OrgID     int64     `json:"organization_id"`
	Provider  string    `json:"provider_name"`
	Gross     int64     `json:"gross_minor"`
	Net       int64     `json:"net_minor"`
	Created   time.Time `json:"created_at"`
}

type organizationPayout struct {
	ID       int64      `json:"id"`
	OrgID    int64      `json:"organization_id"`
	Name     string     `json:"organization_name"`
	Amount   int64      `json:"amount_minor"`
	Status   string     `json:"status"`
	Created  time.Time  `json:"created_at"`
	Resolved *time.Time `json:"resolved_at"`
}

type organizationFinance struct {
	Totals  organizationBalance  `json:"totals"`
	Entries []organizationEntry  `json:"entries"`
	Payouts []organizationPayout `json:"payouts"`
}

func orgFinanceBalance(ctx context.Context, q commerceQuerier, org *int64) (organizationBalance, error) {
	var b organizationBalance
	err := q.QueryRow(ctx, `SELECT
 COALESCE((SELECT sum(net_minor) FROM organization_accruals WHERE $1::bigint IS NULL OR organization_id=$1),0)::bigint,
 COALESCE((SELECT sum(amount_minor) FROM organization_payout_requests WHERE status='requested' AND ($1::bigint IS NULL OR organization_id=$1)),0)::bigint,
 COALESCE((SELECT sum(amount_minor) FROM organization_payout_requests WHERE status='paid' AND ($1::bigint IS NULL OR organization_id=$1)),0)::bigint`, org).
		Scan(&b.Net, &b.Requested, &b.Paid)
	b.Available = b.Net - b.Requested - b.Paid
	return b, err
}

func readOrgFinance(ctx context.Context, tx pgx.Tx, org *int64) (organizationFinance, error) {
	f := organizationFinance{Entries: []organizationEntry{}, Payouts: []organizationPayout{}}
	var err error
	f.Totals, err = orgFinanceBalance(ctx, tx, org)
	if err != nil {
		return f, err
	}
	rows, err := tx.Query(ctx, `SELECT request_id,organization_id,provider_name,gross_minor,net_minor,created_at FROM organization_accruals
 WHERE $1::bigint IS NULL OR organization_id=$1 ORDER BY created_at DESC,request_id DESC LIMIT 200`, org)
	if err != nil {
		return f, err
	}
	defer rows.Close()
	for rows.Next() {
		var e organizationEntry
		if err = rows.Scan(&e.RequestID, &e.OrgID, &e.Provider, &e.Gross, &e.Net, &e.Created); err != nil {
			return f, err
		}
		f.Entries = append(f.Entries, e)
	}
	if err = rows.Err(); err != nil {
		return f, err
	}
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT p.id,p.organization_id,o.name,p.amount_minor,p.status,p.created_at,p.resolved_at
 FROM organization_payout_requests p JOIN organizations o ON o.id=p.organization_id
 WHERE $1::bigint IS NULL OR p.organization_id=$1 ORDER BY (p.status='requested') DESC,p.id DESC LIMIT 200`, org)
	if err != nil {
		return f, err
	}
	defer rows.Close()
	for rows.Next() {
		var p organizationPayout
		if err = rows.Scan(&p.ID, &p.OrgID, &p.Name, &p.Amount, &p.Status, &p.Created, &p.Resolved); err != nil {
			return f, err
		}
		f.Payouts = append(f.Payouts, p)
	}
	return f, rows.Err()
}

func organizationFinanceRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/organizations/:orgId/finance", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if o.Role != "owner" && o.Role != "accountant" {
			return 0, nil, orgDenied()
		}
		f, err := readOrgFinance(ctx, tx, &o.ID)
		return 200, f, err
	}))
	api.GET("/organization-finance", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		if a.Role != "admin" {
			return 0, nil, orgDenied()
		}
		f, err := readOrgFinance(ctx, tx, nil)
		return 200, f, err
	}))
	// orgScoped takes a FOR UPDATE lock on the organization before reading its
	// balance, serializing withdrawals made by the owner.
	api.POST("/organizations/:orgId/payouts", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if o.Role != "owner" {
			return 0, nil, orgDenied()
		}
		var in struct {
			Amount int64  `json:"amount_minor"`
			Key    string `json:"request_key"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Amount < 1 || in.Amount > 100000000000 || len(in.Key) < 16 || len(in.Key) > 80 || strings.TrimSpace(in.Key) != in.Key {
			return 400, gin.H{"error": "Некорректная сумма или ключ запроса", "code": "invalid_payout"}, nil
		}
		var receipt payoutReceipt
		err := tx.QueryRow(ctx, `SELECT id,amount_minor,status FROM organization_payout_requests WHERE organization_id=$1 AND request_key=$2`, o.ID, in.Key).Scan(&receipt.ID, &receipt.Amount, &receipt.Status)
		if err == nil {
			if receipt.Amount != in.Amount {
				return 409, gin.H{"error": "Ключ уже использован для другой суммы. Проверьте историю выплат.", "code": "request_key_conflict"}, nil
			}
			return 200, receipt, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, err
		}
		b, err := orgFinanceBalance(ctx, tx, &o.ID)
		if err != nil {
			return 0, nil, err
		}
		if in.Amount > b.Available {
			return 409, gin.H{"error": "Недостаточно доступных средств организации", "code": "insufficient_funds"}, nil
		}
		err = tx.QueryRow(ctx, `INSERT INTO organization_payout_requests(organization_id,requested_by,amount_minor,request_key)
 VALUES($1,$2,$3,$4) RETURNING id`, o.ID, a.ID, in.Amount, in.Key).Scan(&receipt.ID)
		if err != nil {
			return 0, nil, err
		}
		receipt.Amount, receipt.Status = in.Amount, "requested"
		return 201, receipt, orgAudit(ctx, tx, o.ID, a.ID, "payout_requested", receipt.ID)
	}))
	api.PATCH("/organization-payouts/:id", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		if a.Role != "admin" {
			return 0, nil, orgDenied()
		}
		id, err := orgID(c, "id")
		if err != nil {
			return 0, nil, err
		}
		var in struct {
			Status string `json:"status"`
		}
		if c.ShouldBindJSON(&in) != nil || (in.Status != "paid" && in.Status != "rejected") {
			return 0, nil, orgBad("Некорректное решение")
		}
		var org int64
		err = tx.QueryRow(ctx, `UPDATE organization_payout_requests SET status=$2,resolved_at=now(),resolved_by=$3
 WHERE id=$1 AND status='requested' RETURNING organization_id`, id, in.Status, a.ID).Scan(&org)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, orgConflict("Заявка отсутствует или уже обработана")
		}
		if err != nil {
			return 0, nil, err
		}
		return orgOK(orgAudit(ctx, tx, org, a.ID, "payout_"+in.Status, id))
	}))
}
