package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type catalogService struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Skill       string `json:"skill"`
	Base        int64  `json:"base_minor"`
	Hourly      int64  `json:"hourly_minor"`
	Active      bool   `json:"active"`
	Revision    int64  `json:"revision"`
}
type commissionSettings struct {
	BasisPoints int   `json:"commission_bps"`
	Revision    int64 `json:"revision"`
}
type priceQuote struct {
	ServiceID  int64  `json:"service_id"`
	Duration   int    `json:"duration_minutes"`
	Price      int64  `json:"price_minor"`
	Commission int64  `json:"commission_minor"`
	Net        int64  `json:"net_minor"`
	Revision   string `json:"revision"`
}

const serviceFields = "id,name,description,skill,base_minor,hourly_minor,active,revision"

func scanService(row scanner) (catalogService, error) {
	var s catalogService
	err := row.Scan(&s.ID, &s.Name, &s.Description, &s.Skill, &s.Base, &s.Hourly, &s.Active, &s.Revision)
	return s, err
}

func validCatalog(s catalogService) bool {
	return len([]rune(s.Name)) >= 1 && len([]rune(s.Name)) <= 120 && len([]rune(s.Description)) <= 1000 &&
		validSkill(s.Skill) && s.Base >= 0 && s.Base <= 100000000 && s.Hourly >= 0 && s.Hourly <= 100000000 && (s.Base > 0 || s.Hourly > 0)
}

func calculateQuote(s catalogService, settings commissionSettings, duration int) (priceQuote, error) {
	if !s.Active || !validCatalog(s) || duration < 15 || duration > 480 || settings.BasisPoints < 0 || settings.BasisPoints > 5000 {
		return priceQuote{}, errors.New("Услуга недоступна или длительность некорректна")
	}
	// Round the time component to the nearest kopeck; a nonzero tariff
	// produces at least one kopeck. Commission uses the same rounding rule.
	price := s.Base + (s.Hourly*int64(duration)+30)/60
	if price < 1 {
		price = 1
	}
	fee := (price*int64(settings.BasisPoints) + 5000) / 10000
	return priceQuote{s.ID, duration, price, fee, price - fee, fmt.Sprintf("%d:%d", s.Revision, settings.Revision)}, nil
}

type commerceQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadQuote(ctx context.Context, q commerceQuerier, id int64, duration int, lock bool) (catalogService, commissionSettings, priceQuote, error) {
	suffix := ""
	if lock {
		suffix = " FOR SHARE"
	}
	service, err := scanService(q.QueryRow(ctx, "SELECT "+serviceFields+" FROM catalog_services WHERE id=$1 AND active"+suffix, id))
	if err != nil {
		return service, commissionSettings{}, priceQuote{}, err
	}
	var settings commissionSettings
	err = q.QueryRow(ctx, "SELECT commission_bps,revision FROM commerce_settings WHERE id=1"+suffix).Scan(&settings.BasisPoints, &settings.Revision)
	if err != nil {
		return service, settings, priceQuote{}, err
	}
	quote, err := calculateQuote(service, settings, duration)
	return service, settings, quote, err
}

// The public catalog deliberately exposes only published services and retail tariffs.
type publicService struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Skill       string `json:"skill"`
	Base        int64  `json:"base_minor"`
	Hourly      int64  `json:"hourly_minor"`
}

func commerceRoutes(public, api *gin.RouterGroup, db *pgxpool.Pool) {
	public.GET("/public/catalog", func(c *gin.Context) {
		rows, err := db.Query(c.Request.Context(), "SELECT id,name,description,skill,base_minor,hourly_minor FROM catalog_services WHERE active ORDER BY skill,name,id")
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		result := []publicService{}
		for rows.Next() {
			var s publicService
			if err := rows.Scan(&s.ID, &s.Name, &s.Description, &s.Skill, &s.Base, &s.Hourly); err != nil {
				c.Status(500)
				return
			}
			result = append(result, s)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, result)
	})
	api.GET("/catalog", func(c *gin.Context) {
		rows, err := db.Query(c.Request.Context(), "SELECT "+serviceFields+" FROM catalog_services WHERE active OR $1='admin' ORDER BY skill,name", current(c).Role)
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		result := []catalogService{}
		for rows.Next() {
			s, e := scanService(rows)
			if e != nil {
				c.Status(500)
				return
			}
			result = append(result, s)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, result)
	})
	saveService := func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var in catalogService
		if c.ShouldBindJSON(&in) != nil {
			badInput(c, "Некорректные данные")
			return
		}
		in.Name = strings.TrimSpace(in.Name)
		in.Description = strings.TrimSpace(in.Description)
		if !validCatalog(in) {
			badInput(c, "Проверьте название, категорию и тариф")
			return
		}
		ctx := c.Request.Context()
		sql := "INSERT INTO catalog_services(name,description,skill,base_minor,hourly_minor,active) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(name) DO NOTHING RETURNING " + serviceFields
		args := []any{in.Name, in.Description, in.Skill, in.Base, in.Hourly, in.Active}
		status := 201
		if c.Request.Method == "PUT" {
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil || in.Revision < 1 {
				badInput(c, "Некорректный ID или ревизия")
				return
			}
			sql = "UPDATE catalog_services SET name=$1,description=$2,skill=$3,base_minor=$4,hourly_minor=$5,active=$6,revision=revision+1 WHERE id=$7 AND revision=$8 AND NOT EXISTS(SELECT 1 FROM catalog_services WHERE name=$1 AND id<>$7) RETURNING " + serviceFields
			args = append(args, id, in.Revision)
			status = 200
		}
		service, err := scanService(db.QueryRow(ctx, sql, args...))
		var pgErr *pgconn.PgError
		if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "23505") {
			c.JSON(409, gin.H{"error": "Название занято или запись уже изменена. Обновите список."})
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		c.JSON(status, service)
	}
	api.POST("/catalog", saveService)
	api.PUT("/catalog/:id", saveService)
	api.POST("/catalog/quote", func(c *gin.Context) {
		if current(c).Role != "client" && current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var in struct {
			ID       int64 `json:"service_id"`
			Duration int   `json:"duration_minutes"`
		}
		if c.ShouldBindJSON(&in) != nil || in.ID < 1 || in.Duration < 15 || in.Duration > 480 {
			badInput(c, "Выберите услугу и длительность 15–480 минут")
			return
		}
		tx, err := db.Begin(c.Request.Context())
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(c.Request.Context())
		_, _, quote, err := loadQuote(c.Request.Context(), tx, in.ID, in.Duration, true)
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(409, gin.H{"error": "Услуга недоступна"})
			return
		}
		if err != nil || tx.Commit(c.Request.Context()) != nil {
			c.Status(500)
			return
		}
		// The client sees the price, not internal commission unless they use
		// an admin/worker endpoint. The revision is rechecked at order creation.
		c.JSON(200, gin.H{"service_id": quote.ServiceID, "duration_minutes": quote.Duration, "price_minor": quote.Price, "revision": quote.Revision})
	})
	api.GET("/commerce/commission", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var cfg commissionSettings
		if db.QueryRow(c.Request.Context(), "SELECT commission_bps,revision FROM commerce_settings WHERE id=1").Scan(&cfg.BasisPoints, &cfg.Revision) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, cfg)
	})
	api.PUT("/commerce/commission", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var in commissionSettings
		if c.ShouldBindJSON(&in) != nil || in.Revision < 1 || in.BasisPoints < 0 || in.BasisPoints > 5000 {
			badInput(c, "Комиссия должна быть от 0 до 50%")
			return
		}
		var cfg commissionSettings
		err := db.QueryRow(c.Request.Context(), "UPDATE commerce_settings SET commission_bps=$1,revision=revision+1 WHERE id=1 AND revision=$2 RETURNING commission_bps,revision", in.BasisPoints, in.Revision).Scan(&cfg.BasisPoints, &cfg.Revision)
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(409, gin.H{"error": "Настройки изменились. Обновите страницу."})
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		c.JSON(200, cfg)
	})
	financeRoutes(api, db)
	organizationFinanceRoutes(api, db)
	reviewRoutes(api, db)
}
