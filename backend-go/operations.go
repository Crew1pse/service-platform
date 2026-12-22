package main

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

type operationMetrics struct {
	started                                                           time.Time
	admission, accountWork, eventHandshake                            chan struct{}
	requests, serverErrors, rateLimited, busyRejected                 atomic.Uint64
	accountWorkRejected, eventHandshakeRejected                       atomic.Uint64
	latency                                                           latencyHistogram
	timedRequests, durationMicros, durationMax                        atomic.Uint64
	inflight                                                          atomic.Int64
	dispatchBatches, dispatchClaimed, dispatchOffered, dispatchErrors atomic.Uint64
}

func newOperationMetrics(limit int) *operationMetrics {
	// Limit costly entry points independently of normal business traffic.
	// At very small total limits there is no capacity to reserve.
	return &operationMetrics{
		started: time.Now(), admission: make(chan struct{}, limit),
		accountWork:    make(chan struct{}, max(1, min(8, limit/4))),
		eventHandshake: make(chan struct{}, max(1, min(16, limit/4))),
	}
}

func healthPath(path string) bool {
	return path == "/api/v1/health" || path == "/api/v1/health/live"
}

func (m *operationMetrics) middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		m.inflight.Add(1)
		defer func() {
			m.inflight.Add(-1)
			m.requests.Add(1)
			status := c.Writer.Status()
			if status >= 500 {
				m.serverErrors.Add(1)
			}
			if status == http.StatusTooManyRequests {
				m.rateLimited.Add(1)
			}
			if c.Request.URL.Path != "/api/v1/events" {
				m.timedRequests.Add(1)
				duration := time.Since(start)
				m.latency.observe(duration)
				elapsed := uint64(duration.Microseconds())
				m.durationMicros.Add(elapsed)
				for old := m.durationMax.Load(); elapsed > old && !m.durationMax.CompareAndSwap(old, elapsed); old = m.durationMax.Load() {
				}
			}
		}()
		if !healthPath(c.Request.URL.Path) {
			stream := c.Request.Method == http.MethodGet && c.FullPath() == "/api/v1/events"
			var specialized chan struct{}
			var rejected *atomic.Uint64
			switch {
			case stream:
				specialized, rejected = m.eventHandshake, &m.eventHandshakeRejected
			case accountWorkPath(c.FullPath()):
				specialized, rejected = m.accountWork, &m.accountWorkRejected
			}
			if specialized != nil {
				select {
				case specialized <- struct{}{}:
				default:
					rejected.Add(1)
					m.rejectBusy(c)
					return
				}
			}
			var once sync.Once
			// A handshake holds both permits until the authenticated stream
			// handler starts. Denied/cancelled requests release in the defer.
			acquired := false
			release := func() {
				once.Do(func() {
					if acquired {
						<-m.admission
					}
					if specialized != nil {
						<-specialized
					}
				})
			}
			defer release()
			select {
			case m.admission <- struct{}{}:
				acquired = true
			default:
				m.rejectBusy(c)
				return
			}
			if stream {
				c.Set(eventHandshakeReleaseKey, release)
			}
		}
		c.Next()
	}
}

const eventHandshakeReleaseKey = "event-handshake-release"

func accountWorkPath(path string) bool {
	switch path {
	case "/api/v1/login", "/api/v1/auth/register", "/api/v1/auth/resend",
		"/api/v1/auth/forgot", "/api/v1/auth/verify", "/api/v1/auth/reset", "/api/v1/profile/password":
		return true
	default:
		return false
	}
}

func releaseEventHandshake(c *gin.Context) {
	if value, ok := c.Get(eventHandshakeReleaseKey); ok {
		value.(func())()
	}
}

func (m *operationMetrics) rejectBusy(c *gin.Context) {
	m.busyRejected.Add(1)
	c.Header("Retry-After", "1")
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Сервис занят. Повторите запрос позже."})
}

type trafficLimits struct{ Public, Reads, Writes, AdminWrites, Concurrent int }

func readTrafficLimits(get func(string) string) (trafficLimits, error) {
	out := trafficLimits{Public: 1200, Reads: 900, Writes: 180, AdminWrites: 900, Concurrent: 128}
	for _, entry := range []struct {
		name  string
		value *int
		max   int
	}{
		{"API_PUBLIC_LIMIT", &out.Public, 100000}, {"API_READ_LIMIT", &out.Reads, 100000},
		{"API_WRITE_LIMIT", &out.Writes, 100000}, {"API_ADMIN_WRITE_LIMIT", &out.AdminWrites, 100000},
		{"API_CONCURRENCY", &out.Concurrent, 2048},
	} {
		if raw := get(entry.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > entry.max {
				return out, fmt.Errorf("%s must be between 1 and %d", entry.name, entry.max)
			}
			*entry.value = n
		}
	}
	return out, nil
}

func (l trafficLimits) publicMiddleware(db *pgxpool.Pool) gin.HandlerFunc {
	check := (authLimiter{db: db, scope: "public-api", max: l.Public, window: time.Minute}).middleware()
	return func(c *gin.Context) {
		if healthPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		check(c)
	}
}

func (l trafficLimits) accountMiddleware(db *pgxpool.Pool) gin.HandlerFunc {
	read := (authLimiter{db: db, scope: "account-read", max: l.Reads, window: time.Minute, accountScoped: true}).middleware()
	write := (authLimiter{db: db, scope: "account-write", max: l.Writes, window: time.Minute, accountScoped: true}).middleware()
	admin := (authLimiter{db: db, scope: "admin-write", max: l.AdminWrites, window: time.Minute, accountScoped: true}).middleware()
	return func(c *gin.Context) {
		if c.Request.Method == "GET" || c.Request.Method == "HEAD" {
			read(c)
			return
		}
		// Always permit an authenticated logout, including after hitting quota.
		if c.FullPath() == "/api/v1/logout" {
			c.Next()
			return
		}
		if current(c).Role == "admin" {
			admin(c)
			return
		}
		write(c)
	}
}

type queueSummary struct {
	Region     string `json:"region"`
	Ready      int64  `json:"ready"`
	Processing int64  `json:"processing"`
	Deferred   int64  `json:"deferred"`
	Blocked    int64  `json:"blocked"`
	Ordinary   int64  `json:"ordinary"`
	Crew       int64  `json:"crew"`
}

const queueSummarySQL = `WITH jobs AS (
 SELECT COALESCE(ST_GeoHash(location::geometry,3),'unknown') AS region,'order' AS kind,
 CASE WHEN location IS NULL OR window_end IS NULL OR window_end<=now()+duration_minutes*interval '1 minute'
 OR (SELECT count(*) FROM dispatch_offers d WHERE d.order_id=orders.id)>=5 THEN 'blocked'
 WHEN match_lease_until>now() THEN 'processing' WHEN match_due_at<=now() THEN 'ready' ELSE 'deferred' END AS state
 FROM orders WHERE status='created' AND auto_match
 UNION ALL
 SELECT COALESCE(ST_GeoHash(location::geometry,3),'unknown'),'crew',
 CASE WHEN window_end<=now()+duration_minutes*interval '1 minute' THEN 'blocked'
 WHEN match_state='searching' AND next_match_at>now() THEN 'processing'
 WHEN next_match_at<=now() THEN 'ready' ELSE 'deferred' END
 FROM crew_requests WHERE status='requested' AND auto_match
), summary AS (
 SELECT region,count(*) FILTER(WHERE state='ready') AS ready,
 count(*) FILTER(WHERE state='processing') AS processing,
 count(*) FILTER(WHERE state='deferred') AS deferred,
 count(*) FILTER(WHERE state='blocked') AS blocked,
 count(*) FILTER(WHERE kind='order') AS ordinary,count(*) FILTER(WHERE kind='crew') AS crew
 FROM jobs GROUP BY GROUPING SETS ((region),())
)
SELECT COALESCE(region,''),ready,processing,deferred,blocked,ordinary,crew
 FROM summary ORDER BY region IS NULL DESC,ordinary+crew DESC,region LIMIT 32`

func operationsRoutes(api *gin.RouterGroup, db *pgxpool.Pool, m *operationMetrics, hub *eventHub) {
	api.GET("/admin/operations", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		rows, err := db.Query(c.Request.Context(), queueSummarySQL)
		if err != nil {
			c.JSON(503, gin.H{"error": "Очередь временно недоступна"})
			return
		}
		defer rows.Close()
		regions := []queueSummary{}
		var total queueSummary
		for rows.Next() {
			var s queueSummary
			if err = rows.Scan(&s.Region, &s.Ready, &s.Processing, &s.Deferred, &s.Blocked, &s.Ordinary, &s.Crew); err != nil {
				c.Status(500)
				return
			}
			if s.Region == "" {
				total = s
			} else {
				regions = append(regions, s)
			}
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		truncated := len(regions) > 30
		if truncated {
			regions = regions[:30]
		}
		pool := db.Stat()
		requests := m.requests.Load()
		avg := float64(0)
		if samples := m.timedRequests.Load(); samples > 0 {
			avg = float64(m.durationMicros.Load()) / float64(samples) / 1000
		}
		hub.mu.Lock()
		streams := hub.total
		hub.mu.Unlock()
		c.Header("Cache-Control", "no-store")
		c.JSON(200, gin.H{
			"instance": os.Getenv("HOSTNAME"), "region_filter": queueRegion(), "started_at": m.started,
			"requests": requests, "inflight": m.inflight.Load(), "server_errors": m.serverErrors.Load(),
			"rate_limited": m.rateLimited.Load(), "overload_rejected": m.busyRejected.Load(),
			"account_work_rejected": m.accountWorkRejected.Load(), "event_handshake_rejected": m.eventHandshakeRejected.Load(),
			"account_work_capacity": cap(m.accountWork), "event_handshake_capacity": cap(m.eventHandshake),
			"average_ms": avg, "max_ms": float64(m.durationMax.Load()) / 1000, "live_streams": streams,
			"latency": m.latency.snapshot(), "runtime": readProcessTelemetry(),
			"dispatch_batches": m.dispatchBatches.Load(), "dispatch_claimed": m.dispatchClaimed.Load(),
			"dispatch_offered": m.dispatchOffered.Load(), "dispatch_errors": m.dispatchErrors.Load(),
			"pool":  gin.H{"total": pool.TotalConns(), "acquired": pool.AcquiredConns(), "idle": pool.IdleConns(), "max": pool.MaxConns(), "wait_count": pool.EmptyAcquireCount(), "acquire_count": pool.AcquireCount(), "acquire_total_ms": float64(pool.AcquireDuration()) / float64(time.Millisecond), "cancelled_acquires": pool.CanceledAcquireCount()},
			"queue": total, "regions": regions, "truncated": truncated,
		})
	})
}
