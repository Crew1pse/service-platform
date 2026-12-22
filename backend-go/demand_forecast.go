package main

import (
	"context"
	"math"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const demandMinWeeks = 4
const demandMaxWeeks = 8
const demandMinOrders = 20

type demandDay struct {
	Date        string  `json:"date"`
	Expected    float64 `json:"expected"`
	ObservedMin int64   `json:"observed_min"`
	ObservedMax int64   `json:"observed_max"`
}

type demandForecast struct {
	Status       string      `json:"status"`
	Method       string      `json:"method"`
	Weeks        int         `json:"weeks"`
	HistoryStart string      `json:"history_start,omitempty"`
	HistoryEnd   string      `json:"history_end_exclusive,omitempty"`
	Days         []demandDay `json:"days"`
}

func utcDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

func mondayUTC(t time.Time) time.Time {
	d := utcDay(t)
	return d.AddDate(0, 0, -(int(d.Weekday())+6)%7)
}

// Ignore the first potentially partial week and the current incomplete week.
func demandPeriod(now time.Time, first *time.Time) (time.Time, time.Time) {
	end := mondayUTC(now)
	start := end.AddDate(0, 0, -7*demandMaxWeeks)
	if first == nil {
		return end, end
	}
	firstComplete := mondayUTC(*first).AddDate(0, 0, 7)
	if firstComplete.After(start) {
		start = firstComplete
	}
	if start.After(end) {
		start = end
	}
	return start, end
}

func predictDemand(now, start, end time.Time, daily map[string]int64) demandForecast {
	out := demandForecast{Status: "insufficient", Method: "weekday-mean-v1", Weeks: int(end.Sub(start) / (7 * 24 * time.Hour)), Days: []demandDay{}}
	if out.Weeks < demandMinWeeks || out.Weeks > demandMaxWeeks {
		return out
	}
	type bucket struct {
		sum, low, high int64
		count          int
	}
	var buckets [7]bucket
	var total int64
	for date := start; date.Before(end); date = date.AddDate(0, 0, 1) {
		count := daily[date.Format("2006-01-02")]
		b := &buckets[date.Weekday()]
		b.sum += count
		total += count
		if b.count == 0 || count < b.low {
			b.low = count
		}
		if count > b.high {
			b.high = count
		}
		b.count++
	}
	if total < demandMinOrders {
		return out
	}
	out.Status = "available"
	out.HistoryStart = start.Format("2006-01-02")
	out.HistoryEnd = end.Format("2006-01-02")
	for i := 1; i <= 7; i++ {
		date := utcDay(now).AddDate(0, 0, i)
		b := buckets[date.Weekday()]
		mean := math.Round(float64(b.sum)/float64(b.count)*10) / 10
		out.Days = append(out.Days, demandDay{date.Format("2006-01-02"), mean, b.low, b.high})
	}
	return out
}

func demandRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/admin/demand-forecast", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		skill := c.Query("skill")
		if skill != "" && !validSkill(skill) {
			badInput(c, "Неизвестная категория")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		var first *time.Time
		if err = tx.QueryRow(ctx, `SELECT LEAST((SELECT min(created_at) FROM orders),(SELECT min(created_at) FROM crew_requests))`).Scan(&first); err != nil {
			c.Status(500)
			return
		}
		now := time.Now().UTC()
		start, end := demandPeriod(now, first)
		counts := map[string]int64{}
		if end.Sub(start) >= demandMinWeeks*7*24*time.Hour {
			rows, err := tx.Query(ctx, `
SELECT to_char((created_at AT TIME ZONE 'UTC')::date,'YYYY-MM-DD'),count(*)
FROM (
 SELECT created_at FROM orders WHERE created_at>=$1 AND created_at<$2 AND ($3='' OR skill=$3)
 UNION ALL
 SELECT created_at FROM crew_requests WHERE created_at>=$1 AND created_at<$2 AND ($3='' OR skill=$3)
) q GROUP BY 1 ORDER BY 1`, start, end, skill)
			if err != nil {
				c.Status(500)
				return
			}
			for rows.Next() {
				var date string
				var n int64
				if err = rows.Scan(&date, &n); err != nil {
					rows.Close()
					c.Status(500)
					return
				}
				counts[date] = n
			}
			rows.Close()
			if rows.Err() != nil {
				c.Status(500)
				return
			}
		}
		if err = tx.Commit(ctx); err != nil {
			c.Status(500)
			return
		}
		result := predictDemand(now, start, end, counts)
		c.Header("Cache-Control", "no-store")
		c.JSON(200, result)
	})
}
