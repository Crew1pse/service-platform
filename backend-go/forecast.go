package main

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	forecastHistoryDays  = 90
	forecastHistoryLimit = 300
	forecastMinSamples   = 20
	forecastMinClients   = 5
)

// A sample is private to the API process. No client identity, order ID,
// description, address or individual observation is returned to the caller.
type durationObservation struct {
	Minutes    int
	ClientID   int64
	Competency string
}

type durationForecast struct {
	Status         string `json:"status"`
	Method         string `json:"method"`
	Scope          string `json:"scope,omitempty"`
	HistoryDays    int    `json:"history_days"`
	Samples        int    `json:"samples,omitempty"`
	Lower          *int   `json:"lower_minutes,omitempty"`
	Median         *int   `json:"median_minutes,omitempty"`
	Upper          *int   `json:"upper_minutes,omitempty"`
	Suggested      *int   `json:"suggested_minutes,omitempty"`
	PriceLower     *int64 `json:"price_low_minor,omitempty"`
	PriceSuggested *int64 `json:"price_suggested_minor,omitempty"`
	PriceUpper     *int64 `json:"price_high_minor,omitempty"`
	TariffRevision string `json:"tariff_revision,omitempty"`
}

const forecastObservationsSQL = `
WITH recent AS (
 SELECT id,client_id,competency,completed_at FROM orders
 WHERE service_id=$1 AND status='completed' AND completed_at>=$2 AND completed_at<=$3
 AND client_id IS NOT NULL AND ($4='any' OR provider_kind=$4)
 ORDER BY completed_at DESC,id DESC LIMIT $5
)
SELECT CEIL(EXTRACT(EPOCH FROM (ev.finished-ev.started))/60)::integer,
       o.client_id,o.competency
FROM recent o
JOIN LATERAL (
 SELECT min(created_at) FILTER(WHERE status='in_progress') AS started,
        min(created_at) FILTER(WHERE status='awaiting_confirmation') AS finished,
        count(*) FILTER(WHERE status='in_progress') AS starts,
        count(*) FILTER(WHERE status='awaiting_confirmation') AS finishes
 FROM order_events WHERE order_id=o.id AND status IN ('in_progress','awaiting_confirmation')
) ev ON ev.starts=1 AND ev.finishes=1
WHERE ev.finished>=ev.started+interval '5 minutes'
  AND ev.finished<=ev.started+interval '24 hours'
  AND ev.finished<=o.completed_at
`

func observedDurations(ctx context.Context, tx pgx.Tx, service int64, preference string, now time.Time) ([]durationObservation, error) {
	rows, err := tx.Query(ctx, forecastObservationsSQL, service, now.AddDate(0, 0, -forecastHistoryDays), now, preference, forecastHistoryLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]durationObservation, 0, forecastHistoryLimit)
	for rows.Next() {
		var item durationObservation
		if err = rows.Scan(&item.Minutes, &item.ClientID, &item.Competency); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func usableForecastSamples(items []durationObservation, competency string) []int {
	minutes := make([]int, 0, len(items))
	clients := make(map[int64]struct{})
	for _, item := range items {
		if item.ClientID <= 0 || item.Minutes < 5 || item.Minutes > 1440 || (competency != "" && item.Competency != competency) {
			continue
		}
		minutes = append(minutes, item.Minutes)
		clients[item.ClientID] = struct{}{}
	}
	if len(minutes) < forecastMinSamples || len(clients) < forecastMinClients {
		return nil
	}
	sort.Ints(minutes)
	return minutes
}

// Nearest-rank empirical percentiles. Bounds describe the middle half of
// the observed population, not a statistically calibrated prediction interval.
func percentile(sorted []int, percent int) int {
	return sorted[(len(sorted)*percent+99)/100-1]
}

func estimateDuration(items []durationObservation, competency string, service catalogService, cfg commissionSettings) (durationForecast, error) {
	result := durationForecast{Status: "insufficient", Method: "historical-quantiles-v1", HistoryDays: forecastHistoryDays}
	minutes := usableForecastSamples(items, competency)
	scope := "competency"
	if competency == "" || len(minutes) == 0 {
		minutes = usableForecastSamples(items, "")
		scope = "service"
	}
	if len(minutes) == 0 {
		return result, nil
	}
	low, median, high := percentile(minutes, 25), percentile(minutes, 50), percentile(minutes, 75)
	result.Status = "available"
	result.Scope = scope
	result.Samples = len(minutes)
	result.Lower, result.Median, result.Upper = &low, &median, &high
	// Round up a suggested visit to a 15-minute booking slot. Never silently
	// clamp a long job to the platform's eight-hour booking limit.
	priceAt := func(minutes int) (*int64, error) {
		if minutes > 480 {
			return nil, nil
		}
		q, err := calculateQuote(service, cfg, max(15, minutes))
		if err != nil {
			return nil, err
		}
		result.TariffRevision = q.Revision
		return &q.Price, nil
	}
	var err error
	if result.PriceLower, err = priceAt(low); err != nil {
		return result, err
	}
	if result.PriceUpper, err = priceAt(high); err != nil {
		return result, err
	}
	suggestion := max(15, ((median+14)/15)*15)
	if suggestion > 480 {
		result.Status = "outside_limit"
		return result, nil
	}
	result.Suggested = &suggestion
	result.PriceSuggested, err = priceAt(suggestion)
	return result, err
}

func forecastRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.POST("/catalog/forecast", func(c *gin.Context) {
		role := current(c).Role
		if role != "client" && role != "admin" {
			c.Status(403)
			return
		}
		var in struct {
			ServiceID  int64  `json:"service_id"`
			Competency string `json:"competency"`
			Preference string `json:"provider_preference"`
		}
		if c.ShouldBindJSON(&in) != nil || in.ServiceID <= 0 || (in.Competency != "" && competencySkills[in.Competency] == "") || !validProviderPreference(in.Preference) {
			badInput(c, "Выберите услугу, компетенцию и тип исполнителя")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
		defer cancel()
		tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		service, cfg, _, err := loadQuote(ctx, tx, in.ServiceID, 60, false)
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(409, gin.H{"error": "Услуга недоступна"})
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		if in.Competency != "" && competencySkills[in.Competency] != service.Skill {
			badInput(c, "Компетенция не соответствует услуге")
			return
		}
		items, err := observedDurations(ctx, tx, service.ID, in.Preference, time.Now().UTC())
		if err != nil {
			c.Status(500)
			return
		}
		result, err := estimateDuration(items, in.Competency, service, cfg)
		if err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(200, result)
	})
}
