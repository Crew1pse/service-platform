package main

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type reportCount struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}
type reportDay struct {
	Date    string `json:"date"`
	Created int64  `json:"created"`
	Settled int64  `json:"settled"`
}
type reportFinance struct {
	Organization int64 `json:"organization_minor"`
	Gross        int64 `json:"gross_minor"`
	Commission   int64 `json:"commission_minor"`
	Net          int64 `json:"net_minor"`
}
type analyticsReport struct {
	Total    int64         `json:"total"`
	Statuses []reportCount `json:"statuses"`
	Skills   []reportCount `json:"skills"`
	Daily    []reportDay   `json:"daily"`
	Finance  reportFinance `json:"finance"`
}

// UTC calendar dates, both endpoints inclusive for the caller. All counts
// refer to the creation cohort except settlements, which use posting dates.
func reportRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/admin/analytics", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		from, e := time.Parse("2006-01-02", c.Query("from"))
		last, e2 := time.Parse("2006-01-02", c.Query("to"))
		to := last.AddDate(0, 0, 1)
		if e != nil || e2 != nil || !to.After(from) || to.Sub(from) > 366*24*time.Hour {
			badInput(c, "Выберите период от 1 до 366 дней")
			return
		}
		ctx := c.Request.Context()
		tx, e := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if e != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		r := analyticsReport{Statuses: []reportCount{}, Skills: []reportCount{}, Daily: []reportDay{}}
		for _, group := range []struct {
			column string
			target *[]reportCount
		}{{"status", &r.Statuses}, {"skill", &r.Skills}} {
			rows, e := tx.Query(ctx, "SELECT "+group.column+",count(*) FROM (SELECT status,skill,created_at FROM orders UNION ALL SELECT status,skill,created_at FROM crew_requests) q WHERE created_at >= $1 AND created_at < $2 GROUP BY 1 ORDER BY 1", from, to)
			if e != nil {
				c.Status(500)
				return
			}
			for rows.Next() {
				var n reportCount
				if rows.Scan(&n.Key, &n.Count) != nil {
					rows.Close()
					c.Status(500)
					return
				}
				*group.target = append(*group.target, n)
			}
			rows.Close()
			if rows.Err() != nil {
				c.Status(500)
				return
			}
		}
		for _, n := range r.Statuses {
			r.Total += n.Count
		}
		rows, e := tx.Query(ctx, `WITH days AS (
			SELECT generate_series(($1::timestamptz AT TIME ZONE 'UTC'),(($2::timestamptz AT TIME ZONE 'UTC') - interval '1 day'),interval '1 day')::date AS d
		), created AS (
			SELECT (created_at AT TIME ZONE 'UTC')::date AS d,count(*) AS n FROM (SELECT created_at FROM orders UNION ALL SELECT created_at FROM crew_requests) q
			WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz GROUP BY 1
		), settled AS (
			SELECT (created_at AT TIME ZONE 'UTC')::date AS d,count(*) AS n FROM (SELECT created_at FROM order_settlements UNION ALL SELECT created_at FROM crew_settlements) q
			WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz GROUP BY 1
		)
		SELECT to_char(days.d,'YYYY-MM-DD'),coalesce(created.n,0),coalesce(settled.n,0)
		FROM days LEFT JOIN created USING(d) LEFT JOIN settled USING(d) ORDER BY days.d`, from, to)
		if e != nil {
			c.Status(500)
			return
		}
		for rows.Next() {
			var d reportDay
			if rows.Scan(&d.Date, &d.Created, &d.Settled) != nil {
				rows.Close()
				c.Status(500)
				return
			}
			r.Daily = append(r.Daily, d)
		}
		rows.Close()
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		e = tx.QueryRow(ctx, `SELECT coalesce(sum(gross_minor),0)::bigint,coalesce(sum(commission_minor),0)::bigint,coalesce(sum(net_minor),0)::bigint,coalesce(sum(organization_minor),0)::bigint
			FROM worker_accruals WHERE created_at >= $1 AND created_at < $2`, from, to).Scan(&r.Finance.Gross, &r.Finance.Commission, &r.Finance.Net, &r.Finance.Organization)
		if e != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, r)
	})
}
