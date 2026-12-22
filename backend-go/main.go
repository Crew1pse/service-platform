package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Order struct {
	ProviderPreference string     `json:"provider_preference"`
	ProviderID         *int64     `json:"provider_id"`
	ProviderKind       *string    `json:"provider_kind"`
	ProviderName       string     `json:"provider_name"`
	ID                 int64      `json:"id"`
	Title              string     `json:"title"`
	Address            string     `json:"address"`
	Status             string     `json:"status"`
	Executor           string     `json:"executor"`
	CreatedAt          time.Time  `json:"created_at"`
	Skill              string     `json:"skill"`
	WindowStart        *time.Time `json:"window_start"`
	WindowEnd          *time.Time `json:"window_end"`
	Duration           int        `json:"duration_minutes"`
	PlannedStart       *time.Time `json:"planned_start"`
	Price              *int64     `json:"price_minor"`
	Net                *int64     `json:"net_minor"`
	ReviewRating       *int       `json:"review_rating"`
	ReviewComment      *string    `json:"review_comment"`
	Description        string     `json:"description"`
	Competency         string     `json:"competency"`
	AutoMatch          bool       `json:"auto_match"`
	OfferExpires       *time.Time `json:"offer_expires_at"`
	OfferAttempts      int        `json:"offer_attempts"`
	LastMatch          *time.Time `json:"last_match_attempt"`
	EstimatedFinish    *time.Time `json:"estimated_finish_at"`
}

func main() {
	cfg, err := loadRuntimeConfig()
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	poolCfg, err := readDatabasePool(func(key string) string {
		if key == "DATABASE_URL" {
			return cfg.databaseURL
		}
		return os.Getenv(key)
	})
	if err != nil {
		log.Fatal(err)
	}
	db, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	limits, err := readTrafficLimits(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	metrics := newOperationMetrics(limits.Concurrent)
	r := gin.New()
	r.Use(apiPrivacy(), accessLog(), metrics.middleware(), safeRecovery(), requestOriginGuard(cfg), limitRequestBody())
	r.RemoteIPHeaders = []string{"X-Forwarded-For"}
	if err := r.SetTrustedProxies(cfg.trustedProxies); err != nil {
		log.Fatal(err)
	}
	startup, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err = upgradeDatabase(startup, db, cfg)
	cancel()
	if err != nil {
		log.Fatal(err)
	}
	go runMaintenance(ctx, db, func(err error) { log.Printf("maintenance: %v", err) })

	hub := newEventHub()
	go hub.listen(ctx, db)
	go automaticDispatch(ctx, db, metrics)
	go automaticCrewDispatch(ctx, db)
	public := r.Group("/api/v1", limits.publicMiddleware(db))
	public.POST("/login", formRequest, (authLimiter{db: db, scope: "login", max: 60, window: time.Minute}).middleware(), login(db))
	api := r.Group("/api/v1")
	api.Use(auth(db), limits.accountMiddleware(db))
	accountRoutes(public, api, db, cfg.mailer)
	public.GET("/config", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(200, gin.H{"demo_mode": cfg.mode == "demo"})
	})
	planningRoutes(api, db)
	commerceRoutes(public, api, db)
	orderHistoryRoutes(api, db)
	orderResultsRoutes(api, db)
	orderChatRoutes(api, db)
	api.GET("/events", liveEvents(db, hub))
	photoRoutes(api, db)
	reportRoutes(api, db)
	scheduleRoutes(api, db)
	scheduleHealthRoutes(api, db)
	supportRoutes(api, db)
	teamsRoutes(api, db)
	organizationRoutes(api, db)
	organizationWorkloadRoute(api, db)
	crewRoutes(api, db)
	integrationsRoutes(api, db)
	optimizationJobRoutes(api)
	operationsRoutes(api, db, metrics, hub)
	matchingRoutes(api, db)
	forecastRoutes(api, db)
	demandRoutes(api, db)
	api.PUT("/location", updateLocation(db))
	api.POST("/dispatch/preview", dispatchPreview(db))
	api.POST("/dispatch/apply", dispatchApply(db))
	api.GET("/me", func(c *gin.Context) { c.JSON(200, current(c)) })
	api.POST("/logout", logout(db))
	public.GET("/health/live", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	public.GET("/health", func(c *gin.Context) {
		check, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if db.Ping(check) != nil {
			c.JSON(503, gin.H{"status": "db unavailable"})
			return
		}
		c.JSON(200, gin.H{"status": "ok"})
	})
	api.GET("/orders", func(c *gin.Context) {
		rows, e := db.Query(c.Request.Context(), "SELECT "+orderProjection+" FROM orders WHERE "+orderAccess+" ORDER BY id DESC LIMIT 100", current(c).Role, current(c).ID)
		if e != nil {
			c.JSON(500, gin.H{"error": "database error"})
			return
		}
		defer rows.Close()
		out := []Order{}
		for rows.Next() {
			o, err := scanOrder(rows)
			if err != nil {
				c.JSON(500, gin.H{"error": "database error"})
				return
			}
			out = append(out, o)
		}
		if rows.Err() != nil {
			c.JSON(500, gin.H{"error": "database error"})
			return
		}
		c.JSON(200, out)
	})
	api.POST("/orders", createOrderHandler(db))
	api.POST("/optimization/demo", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var payload json.RawMessage
		if c.ShouldBindJSON(&payload) != nil {
			c.JSON(400, gin.H{"error": "invalid JSON"})
			return
		}
		req, e := http.NewRequestWithContext(c.Request.Context(), "POST", os.Getenv("OPTIMIZER_URL")+"/internal/optimize", bytes.NewReader(payload))
		if e != nil {
			c.JSON(502, gin.H{"error": "optimizer unavailable"})
			return
		}
		req.Header.Set("Content-Type", "application/json")
		res, e := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if e != nil {
			c.JSON(502, gin.H{"error": "optimizer unavailable"})
			return
		}
		defer res.Body.Close()
		body, e := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if e != nil {
			c.JSON(502, gin.H{"error": "optimizer response error"})
			return
		}
		c.Data(res.StatusCode, "application/json", body)
	})
	api.PATCH("/orders/:id", func(c *gin.Context) {
		id, e := strconv.ParseInt(c.Param("id"), 10, 64)
		if e != nil || id < 1 {
			c.JSON(400, gin.H{"error": "invalid id"})
			return
		}
		var in struct {
			Status                string  `json:"status"`
			Executor              string  `json:"executor"`
			ExpectedStatus        *string `json:"expected_status"`
			ExpectedOfferAttempts *int    `json:"expected_offer_attempts"`
		}
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "invalid body"})
			return
		}
		if (in.ExpectedStatus == nil) != (in.ExpectedOfferAttempts == nil) ||
			(in.ExpectedOfferAttempts != nil && (*in.ExpectedOfferAttempts < 0 || *in.ExpectedStatus == "")) {
			badInput(c, "Укажите статус и число предложений вместе")
			return
		}
		in.Executor = strings.TrimSpace(in.Executor)
		if len([]rune(in.Executor)) > 120 {
			c.JSON(400, gin.H{"error": "invalid executor"})
			return
		}
		tx, e := db.Begin(c.Request.Context())
		if e != nil {
			c.JSON(500, gin.H{"error": "database error"})
			return
		}
		defer tx.Rollback(c.Request.Context())
		ctx := c.Request.Context()
		a := current(c)
		var snapshot *int64
		// Check ownership before acquiring dispatch locks. Recheck after
		// locking the row to cover concurrent assignment changes.
		e = tx.QueryRow(ctx, "SELECT executor_id FROM orders WHERE "+orderAccess+" AND id=$3", a.Role, a.ID, id).Scan(&snapshot)
		if orderLookupFailed(c, e) {
			return
		}
		if _, e = tx.Exec(ctx, dispatchSharedGate); e != nil {
			c.Status(500)
			return
		}
		var assigned int64
		if in.Status == "offered" && current(c).Role == "admin" {
			if tx.QueryRow(ctx, "SELECT id FROM accounts WHERE role='executor' AND email_verified AND approved AND email=$1", strings.ToLower(in.Executor)).Scan(&assigned) != nil {
				badInput(c, "Исполнитель не найден")
				return
			}
		} else if snapshot != nil {
			assigned = *snapshot
		}
		if e = lockPhysicalWorker(ctx, tx, assigned); e != nil {
			c.Status(500)
			return
		}
		var old, executor string
		var clientID, executorID *int64
		e = tx.QueryRow(ctx, "SELECT status,executor,client_id,executor_id FROM orders WHERE "+orderAccess+" AND id=$3 FOR UPDATE", a.Role, a.ID, id).Scan(&old, &executor, &clientID, &executorID)
		if orderLookupFailed(c, e) {
			return
		}
		if !sameWorker(snapshot, executorID) {
			c.JSON(409, gin.H{"error": "Назначение изменилось. Обновите заявку."})
			return
		}
		// Read the offer count after acquiring the order row lock. A status
		// can repeat after redispatch, so comparing only the status is unsafe.
		if in.ExpectedStatus != nil {
			var attempts int
			if e = tx.QueryRow(ctx, "SELECT count(*)::integer FROM dispatch_offers WHERE order_id=$1", id).Scan(&attempts); e != nil {
				c.Status(500)
				return
			}
			if old != *in.ExpectedStatus || attempts != *in.ExpectedOfferAttempts {
				c.JSON(409, gin.H{"error": "Заявка или назначение изменились. Проверьте обновлённый статус.", "code": "stale_order"})
				return
			}
		}
		if !canTransition(a, clientID, executorID, old, in.Status) {
			c.JSON(409, gin.H{"error": "Недопустимое действие"})
			return
		}
		if in.Status == "offered" {
			if err := manualOffer(c.Request.Context(), tx, id, assigned); err != nil {
				c.JSON(409, gin.H{"error": err.Error()})
				return
			}
			if tx.Commit(c.Request.Context()) != nil {
				c.Status(500)
				return
			}
			c.JSON(200, gin.H{"status": "offered"})
			return
		}
		var updatedStart *time.Time
		if old == "offered" && in.Status == "accepted" {
			start, err := validateAcceptance(c.Request.Context(), tx, id, *executorID)
			if err != nil {
				c.JSON(409, gin.H{"error": err.Error()})
				return
			}
			updatedStart = &start
		}
		if a.Role == "executor" && (in.Status == "on_the_way" || in.Status == "arrived" || in.Status == "in_progress") {
			blocked, e := executionBlocked(c.Request.Context(), tx, a.ID, "order", id)
			if e != nil {
				c.Status(500)
				return
			}
			if blocked {
				c.JSON(409, gin.H{"error": "Сначала завершите предыдущий заказ или дождитесь снятия предыдущего предложения"})
				return
			}
		}
		if err := updateOfferOutcome(c.Request.Context(), tx, id, old, in.Status, a.Role == "admin"); err != nil {
			c.JSON(409, gin.H{"error": "Предложение истекло или изменилось. Обновите заявки."})
			return
		}
		eventExecutor := executor
		if in.Status == "created" {
			executorID = nil
			executor = ""
		}
		_, e = tx.Exec(c.Request.Context(), "UPDATE orders SET status=$1,executor=$2,executor_id=$3,planned_start=CASE WHEN $1='created' THEN NULL ELSE COALESCE($5,planned_start) END,offer_expires_at=NULL,provider_id=CASE WHEN $1='created' THEN NULL ELSE provider_id END,provider_kind=CASE WHEN $1='created' THEN NULL ELSE provider_kind END,provider_name=CASE WHEN $1='created' THEN '' ELSE provider_name END,completed_at=CASE WHEN $1='completed' THEN clock_timestamp() ELSE completed_at END WHERE id=$4", in.Status, executor, executorID, id, updatedStart)
		if e == nil {
			_, e = tx.Exec(c.Request.Context(), "INSERT INTO order_events(order_id,status,executor) VALUES($1,$2,$3)", id, in.Status, eventExecutor)
		}
		if e == nil && updatedStart != nil {
			_, e = tx.Exec(c.Request.Context(), "UPDATE dispatch_offers SET planned_start=$2 WHERE order_id=$1 AND status='accepted'", id, *updatedStart)
		}
		if e == nil && in.Status == "completed" {
			e = settleOrder(c.Request.Context(), tx, id)
		}
		if e != nil {
			c.JSON(500, gin.H{"error": "database error"})
			return
		}
		if tx.Commit(c.Request.Context()) != nil {
			c.JSON(500, gin.H{"error": "commit failed"})
			return
		}
		c.JSON(200, gin.H{"status": in.Status})
	})
	sections := map[string]bool{"zones": true}
	api.GET("/records/:section", func(c *gin.Context) {
		section := c.Param("section")
		if !recordAccess(current(c).Role, section, c.Request.Method) {
			c.Status(403)
			return
		}
		if !sections[section] {
			c.Status(404)
			return
		}
		rows, e := db.Query(c.Request.Context(), "SELECT id,name,detail FROM workspace_records WHERE section=$1 AND ($2='admin' OR section='services' OR owner_id=$3) ORDER BY id DESC", section, current(c).Role, current(c).ID)
		if e != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		out := []gin.H{}
		for rows.Next() {
			var id int64
			var name, detail string
			if rows.Scan(&id, &name, &detail) != nil {
				c.Status(500)
				return
			}
			out = append(out, gin.H{"id": id, "name": name, "detail": detail})
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, out)
	})
	api.POST("/records/:section", func(c *gin.Context) {
		section := c.Param("section")
		if !recordAccess(current(c).Role, section, c.Request.Method) {
			c.Status(403)
			return
		}
		if !sections[section] {
			c.Status(404)
			return
		}
		var in struct {
			Name   string `json:"name"`
			Detail string `json:"detail"`
		}
		if c.ShouldBindJSON(&in) != nil || strings.TrimSpace(in.Name) == "" || len([]rune(in.Name)) > 200 || len([]rune(in.Detail)) > 2000 {
			c.Status(400)
			return
		}
		var id int64
		if db.QueryRow(c.Request.Context(), "INSERT INTO workspace_records(section,name,detail,owner_id) VALUES($1,$2,$3,$4) RETURNING id", section, in.Name, in.Detail, current(c).ID).Scan(&id) != nil {
			c.Status(500)
			return
		}
		c.JSON(201, gin.H{"id": id})
	})
	api.DELETE("/records/:section/:id", func(c *gin.Context) {
		section := c.Param("section")
		if !recordAccess(current(c).Role, section, c.Request.Method) {
			c.Status(403)
			return
		}
		id, e := strconv.ParseInt(c.Param("id"), 10, 64)
		if e != nil || !sections[section] {
			c.Status(400)
			return
		}
		tag, e := db.Exec(c.Request.Context(), "DELETE FROM workspace_records WHERE section=$1 AND id=$2 AND ($3='admin' OR owner_id=$4)", section, id, current(c).Role, current(c).ID)
		if e != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() == 0 {
			c.Status(404)
			return
		}
		c.JSON(200, gin.H{"deleted": true})
	})
	monitor, err := startMetricsServer(ctx, os.Getenv("METRICS_ADDR"), metrics, db, hub)
	if err != nil {
		log.Fatal("metrics listener: ", err)
	}
	if monitor != nil {
		defer monitor.Close()
	}
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	server := &http.Server{Addr: addr, Handler: r,
		MaxHeaderBytes: 32 << 10, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("HTTP server stopped: %v", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			log.Printf("HTTP shutdown: %v", err)
		}
	}

}
