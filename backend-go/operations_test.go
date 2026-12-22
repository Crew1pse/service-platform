package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAdmissionRejectsBeforeHandlerAndKeepsHealth(t *testing.T) {
	r := gin.New()
	m := newOperationMetrics(1)
	r.Use(m.middleware())
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r.GET("/slow", func(c *gin.Context) { close(entered); <-release; c.Status(200) })
	r.GET("/api/v1/health/live", func(c *gin.Context) { c.Status(200) })
	go func() {
		defer close(done)
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/slow", nil))
	}()
	<-entered
	busy := httptest.NewRecorder()
	r.ServeHTTP(busy, httptest.NewRequest(http.MethodGet, "/slow", nil))
	health := httptest.NewRecorder()
	r.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/api/v1/health/live", nil))
	close(release)
	<-done
	if busy.Code != 503 || busy.Header().Get("Retry-After") != "1" || health.Code != 200 {
		t.Fatal(busy.Code, health.Code)
	}
	if m.busyRejected.Load() != 1 || m.requests.Load() != 3 || m.inflight.Load() != 0 {
		t.Fatal("incorrect counters")
	}
}

func TestHTTPMetricsExcludeStreams(t *testing.T) {
	r := gin.New()
	m := newOperationMetrics(2)
	r.Use(m.middleware())
	r.GET("/api/v1/events", func(c *gin.Context) { c.Status(200) })
	r.GET("/normal", func(c *gin.Context) { c.Status(200) })
	r.GET("/failed", func(c *gin.Context) { c.Status(503) })
	for _, route := range []string{"/api/v1/events", "/normal", "/failed"} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, route, nil))
	}
	if m.requests.Load() != 3 || m.serverErrors.Load() != 1 || m.latency.snapshot().Samples != 2 {
		t.Fatal("SSE or errors incorrectly counted")
	}
}

func TestAccountAndHandshakeBudgetsPreserveOrdinaryTraffic(t *testing.T) {
	r := gin.New()
	m := newOperationMetrics(4) // one account form, one event opening
	r.Use(m.middleware())
	accountEntered, releaseAccount := make(chan struct{}), make(chan struct{})
	handshakeEntered, allowStream := make(chan struct{}), make(chan struct{})
	streamEntered, closeStream := make(chan struct{}), make(chan struct{})
	accountDone, streamDone := make(chan struct{}), make(chan struct{})
	r.POST("/api/v1/login", func(c *gin.Context) {
		close(accountEntered)
		<-releaseAccount
		c.Status(200)
	})
	r.GET("/api/v1/events", func(c *gin.Context) {
		if c.Query("denied") == "1" {
			c.AbortWithStatus(401)
			return
		}
		close(handshakeEntered)
		<-allowStream
		releaseEventHandshake(c)
		close(streamEntered)
		<-closeStream
		c.Status(200)
	})
	r.GET("/api/v1/orders", func(c *gin.Context) { c.Status(200) })
	call := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	go func() { defer close(accountDone); call("POST", "/api/v1/login") }()
	<-accountEntered
	go func() { defer close(streamDone); call("GET", "/api/v1/events") }()
	<-handshakeEntered
	if w := call("POST", "/api/v1/login"); w.Code != 503 || w.Header().Get("Retry-After") != "1" {
		t.Errorf("account overload: %d", w.Code)
	}
	if w := call("GET", "/api/v1/events?denied=1"); w.Code != 503 {
		t.Errorf("handshake bypassed cap: %d", w.Code)
	}
	if w := call("GET", "/api/v1/orders"); w.Code != 200 {
		t.Errorf("ordinary traffic blocked: %d", w.Code)
	}
	close(allowStream)
	<-streamEntered
	// An established stream no longer occupies either short-lived permit.
	for i := 0; i < 3; i++ {
		if w := call("GET", "/api/v1/events?denied=1"); w.Code != 401 {
			t.Errorf("denied handshake leaked a permit: %d", w.Code)
		}
	}
	close(closeStream)
	<-streamDone
	close(releaseAccount)
	<-accountDone
	if len(m.admission) != 0 || len(m.accountWork) != 0 || len(m.eventHandshake) != 0 {
		t.Fatal("admission permit leaked")
	}
	if m.accountWorkRejected.Load() != 1 || m.eventHandshakeRejected.Load() != 1 || m.busyRejected.Load() != 2 {
		t.Fatal("specialized rejection counters are inconsistent")
	}
}

func TestSpecializedPermitReleasedWhenGeneralBudgetFull(t *testing.T) {
	m := newOperationMetrics(1)
	m.admission <- struct{}{}
	r := gin.New()
	r.Use(m.middleware())
	r.POST("/api/v1/login", func(c *gin.Context) { t.Error("handler must not be reached") })
	r.GET("/api/v1/events", func(c *gin.Context) { t.Error("handler must not be reached") })
	for _, req := range [][2]string{{"POST", "/api/v1/login"}, {"GET", "/api/v1/events"}} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(req[0], req[1], nil))
		if w.Code != 503 {
			t.Errorf("unexpected status: %d", w.Code)
		}
	}
	if len(m.accountWork) != 0 || len(m.eventHandshake) != 0 || len(m.admission) != 1 {
		t.Fatal("failed admission leaked or released a permit")
	}
	<-m.admission
}
