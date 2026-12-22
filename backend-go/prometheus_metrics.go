package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Only fixed metric names and numeric values are emitted. No routes, IDs,
// emails, tokens, or arbitrary labels are included in the exposition.
type dependencySample struct {
	database, redis, optimizer, workers, publisher int64
	sampledAt                                      int64
}

type dependencyMetrics struct {
	latest atomic.Pointer[dependencySample]
}

func (d *dependencyMetrics) sample() dependencySample {
	if sample := d.latest.Load(); sample != nil {
		return *sample
	}
	return dependencySample{}
}

// Independent probes have independent deadlines. Publish a complete snapshot
// together so a scrape cannot mix values from two different refreshes.
func collectDependencies(ctx context.Context, database, redis, optimizer, workers, publisher func(context.Context) int64) dependencySample {
	var sample dependencySample
	var wg sync.WaitGroup
	probes := []struct {
		run func(context.Context) int64
		out *int64
	}{
		{database, &sample.database}, {redis, &sample.redis},
		{optimizer, &sample.optimizer}, {workers, &sample.workers},
		{publisher, &sample.publisher},
	}
	for _, probe := range probes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			check, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			*probe.out = probe.run(check)
		}()
	}
	wg.Wait()
	sample.sampledAt = time.Now().Unix()
	return sample
}

func (d *dependencyMetrics) refresh(ctx context.Context, db *pgxpool.Pool) {
	base := strings.TrimRight(os.Getenv("OPTIMIZER_URL"), "/")
	client := &http.Client{Timeout: 2500 * time.Millisecond}
	query := func(ctx context.Context, path string, out any) bool {
		if base == "" {
			return false
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return false
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(out) == nil
	}
	sample := collectDependencies(ctx,
		func(ctx context.Context) int64 { return boolGauge(db.Ping(ctx) == nil) },
		func(ctx context.Context) int64 { return boolGauge(checkSocket(ctx, os.Getenv("REDIS_ADDR"), true)) },
		func(ctx context.Context) int64 {
			var health struct{ Status string }
			return boolGauge(query(ctx, "/health", &health) && health.Status == "ok")
		},
		func(ctx context.Context) int64 {
			var broker struct {
				Status  string
				Workers int
			}
			if query(ctx, "/internal/worker-health", &broker) && broker.Status == "ok" && broker.Workers > 0 {
				return int64(broker.Workers)
			}
			return 0
		},
		func(ctx context.Context) int64 {
			var health struct{ Status string }
			return boolGauge(query(ctx, "/internal/jobs/health", &health) && health.Status == "ok")
		},
	)
	d.latest.Store(&sample)
}

func boolGauge(ok bool) int64 {
	if ok {
		return 1
	}
	return 0
}

type metricsWriter struct {
	w io.Writer
}

func (m metricsWriter) value(name, kind, help string, value any) {
	fmt.Fprintf(m.w, "# HELP %s %s\n# TYPE %s %s\n%s %v\n", name, help, name, kind, name, value)
}

func (m metricsWriter) histogram(h *latencyHistogram) {
	const name = "platform_http_duration_seconds"
	counts, sum := h.buckets()
	fmt.Fprintf(m.w, "# HELP %s Completed HTTP request duration excluding SSE.\n# TYPE %s histogram\n", name, name)
	var cumulative uint64
	for i, bound := range latencyBoundsMS {
		cumulative += counts[i]
		fmt.Fprintf(m.w, "%s_bucket{le=\"%g\"} %d\n", name, float64(bound)/1000, cumulative)
	}
	cumulative += counts[len(latencyBoundsMS)]
	fmt.Fprintf(m.w, "%s_bucket{le=\"+Inf\"} %d\n%s_sum %g\n%s_count %d\n", name, cumulative, name, sum, name, cumulative)
}

func metricsHandler(m *operationMetrics, db *pgxpool.Pool, hub *eventHub, deps *dependencyMetrics) http.Handler {
	mux := http.NewServeMux()
	slots := make(chan struct{}, 2)
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		out := metricsWriter{w}
		out.value("platform_http_requests_total", "counter", "Completed HTTP requests including SSE.", m.requests.Load())
		out.value("platform_http_server_errors_total", "counter", "Completed HTTP 5xx responses.", m.serverErrors.Load())
		out.value("platform_http_rate_limited_total", "counter", "Completed HTTP 429 responses.", m.rateLimited.Load())
		out.value("platform_http_overload_rejected_total", "counter", "Requests rejected by admission control.", m.busyRejected.Load())
		out.value("platform_auth_work_rejected_total", "counter", "Requests rejected by the account-work admission limit.", m.accountWorkRejected.Load())
		out.value("platform_event_handshake_rejected_total", "counter", "Event stream handshakes rejected before authentication.", m.eventHandshakeRejected.Load())
		out.value("platform_auth_work_inflight", "gauge", "Account-form requests admitted on this API.", len(m.accountWork))
		out.value("platform_event_handshake_inflight", "gauge", "Event handshakes admitted on this API.", len(m.eventHandshake))
		out.value("platform_http_inflight", "gauge", "In-flight requests including SSE.", m.inflight.Load())
		out.histogram(&m.latency)
		out.value("platform_dispatch_claimed_total", "counter", "Ordinary orders claimed by this API.", m.dispatchClaimed.Load())
		out.value("platform_dispatch_offered_total", "counter", "Ordinary offers made by this API.", m.dispatchOffered.Load())
		out.value("platform_dispatch_errors_total", "counter", "Ordinary dispatch batch errors.", m.dispatchErrors.Load())
		stat := db.Stat()
		out.value("platform_db_pool_max", "gauge", "Maximum size of this API connection pool.", stat.MaxConns())
		out.value("platform_db_pool_acquired", "gauge", "Connections currently acquired from this pool.", stat.AcquiredConns())
		out.value("platform_db_pool_wait_total", "counter", "Successful acquires that waited for a connection.", stat.EmptyAcquireCount())
		out.value("platform_db_pool_cancelled_total", "counter", "Cancelled connection acquires.", stat.CanceledAcquireCount())
		sample := deps.sample()
		out.value("platform_dependency_sample_timestamp_seconds", "gauge", "Unix time of most recent complete dependency probe; zero before first sample.", sample.sampledAt)
		out.value("platform_db_ready", "gauge", "Latest database ping succeeded (sampled every 15 seconds).", sample.database)
		out.value("platform_redis_ready", "gauge", "Latest Redis ping succeeded.", sample.redis)
		out.value("platform_solve_publisher_ready", "gauge", "Background solve publisher loop has recently completed a poll.", sample.publisher)
		out.value("platform_optimizer_ready", "gauge", "Latest HTTP optimizer health check succeeded.", sample.optimizer)
		out.value("platform_celery_workers", "gauge", "Workers responding to the latest optimizer broker probe.", sample.workers)
		hub.mu.Lock()
		streams := hub.total
		hub.mu.Unlock()
		out.value("platform_live_streams", "gauge", "Active event stream subscribers on this API.", streams)
		runtime := readProcessTelemetry()
		out.value("platform_go_heap_object_bytes", "gauge", "Bytes occupied by Go heap objects.", runtime.HeapBytes)
		out.value("platform_go_goroutines", "gauge", "Live Go goroutines.", runtime.Goroutines)
		out.value("platform_go_gc_cycles_total", "counter", "Completed garbage collection cycles.", runtime.GCCycles)
	})
	return mux
}

func startMetricsServer(ctx context.Context, addr string, m *operationMetrics, db *pgxpool.Pool, hub *eventHub) (*http.Server, error) {
	if addr == "" {
		return nil, nil
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	deps := &dependencyMetrics{}
	server := &http.Server{Handler: metricsHandler(m, db, hub, deps),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 8192}
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			deps.refresh(ctx, db)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("metrics listener stopped: %v", err)
		}
	}()
	return server, nil
}
