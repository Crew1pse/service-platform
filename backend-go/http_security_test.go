package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

func TestAPIPrivacy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(apiPrivacy(), safeRecovery(), limitRequestBody())
	r.GET("/api/v1/ok", func(c *gin.Context) { c.Status(200) })
	r.GET("/api/v1/deny", func(c *gin.Context) { c.AbortWithStatus(403) })
	r.GET("/api/v1/panic", func(c *gin.Context) { panic("not public") })
	r.GET("/", func(c *gin.Context) { c.Status(200) })
	for _, tc := range []struct {
		path string
		code int
		want string
	}{
		{"/api/v1/ok", 200, "private, no-store"},
		{"/api/v1/deny", 403, "private, no-store"},
		{"/api/v1/panic", 500, "private, no-store"},
		{"/api/v1/missing", 404, "private, no-store"},
		{"/", 200, ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
			if rec.Code != tc.code || rec.Header().Get("Cache-Control") != tc.want {
				t.Fatalf("status=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
			}
			if strings.Contains(rec.Body.String(), "not public") {
				t.Fatal("panic details leaked")
			}
		})
	}
}

func TestRequestBodyLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(apiPrivacy(), limitRequestBody())
	handler := func(c *gin.Context) {
		_, err := io.Copy(io.Discard, c.Request.Body)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if !errors.As(err, &tooLarge) {
				t.Errorf("unexpected read error: %v", err)
			}
			c.Status(413)
			return
		}
		c.Status(204)
	}
	r.POST("/api/v1/login", handler)
	r.POST("/api/v1/orders", handler)
	r.POST("/api/v1/orders/:id/photos", handler)
	for _, tc := range []struct {
		path    string
		size    int64
		unknown bool
		want    int
	}{
		{"/api/v1/login", accountBodyLimit, false, 204},
		{"/api/v1/login", accountBodyLimit + 1, false, 413},
		{"/api/v1/login", accountBodyLimit + 1, true, 413},
		{"/api/v1/orders", normalBodyLimit, false, 204},
		{"/api/v1/orders", normalBodyLimit + 1, false, 413},
		{"/api/v1/orders", normalBodyLimit + 1, true, 413},
		{"/api/v1/orders/1/photos", normalBodyLimit + 1, false, 204},
		{"/api/v1/orders/1/photos", photoUploadLimit + 64*1024 + 1, false, 413},
	} {
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(strings.Repeat("x", int(tc.size))))
		if tc.unknown {
			req.ContentLength = -1
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%+v: status %d", tc, rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Error("privacy header missing")
		}
	}
}

func TestSessionCookieFlags(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, secure := range []bool{false, true} {
		value := "false"
		if secure {
			value = "true"
		}
		t.Setenv("SECURE_COOKIE", value)
		for _, age := range []int{86400, -1} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			token, err := randomToken()
			if err != nil || !validToken(token) || digest(token) == token {
				t.Fatal("invalid generated token", err)
			}
			setSession(c, token, age)
			cookies := rec.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatal("expected one session cookie")
			}
			got := cookies[0]
			if got.Name != "session" || got.Value != token || !got.HttpOnly ||
				got.Secure != secure || got.SameSite != http.SameSiteStrictMode ||
				got.Path != "/" || got.Domain != "" || got.MaxAge != age {
				t.Fatalf("unexpected cookie flags: %+v", got)
			}
		}
	}
}

func TestUnauthenticatedAndFormGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/private", auth(nil), func(c *gin.Context) { t.Error("private handler reached") })
	r.POST("/form", formRequest, func(c *gin.Context) { c.Status(204) })
	for _, token := range []string{"", "not-a-token", strings.Repeat("z", 64), strings.Repeat("a", 65)} {
		req := httptest.NewRequest("GET", "/private", nil)
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "session", Value: token})
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Fatalf("invalid session yielded %d", rec.Code)
		}
	}
	for _, header := range []string{"", "0", "true", "1"} {
		req := httptest.NewRequest("POST", "/form", nil)
		req.Header.Set("X-Platform-Request", header)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		want := 403
		if header == "1" {
			want = 204
		}
		if rec.Code != want {
			t.Errorf("header %q: %d", header, rec.Code)
		}
	}
}

func TestOrderLookupFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		err    error
		code   int
		failed bool
	}{
		{nil, 200, false}, {pgx.ErrNoRows, 404, true}, {errors.New("internal database detail"), 500, true},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		got := orderLookupFailed(c, tc.err)
		if got != tc.failed || c.Writer.Status() != tc.code || rec.Body.Len() != 0 {
			t.Fatalf("unexpected lookup result %v %d", got, c.Writer.Status())
		}
	}
}

func TestFinanceRejectsUnauthorizedAndInvalidBeforeDB(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		role, method, path, body string
		want                     int
	}{
		{"client", "GET", "/finance", "", 403},
		{"client", "GET", "/payouts", "", 403},
		{"client", "POST", "/payouts", "{}", 403},
		{"admin", "POST", "/payouts", "{}", 403},
		{"executor", "PATCH", "/payouts/1", "{}", 403},
		{"executor", "POST", "/payouts", `{"amount_minor":0,"request_key":"1234567890123456"}`, 400},
		{"executor", "POST", "/payouts", `{"amount_minor":100000000001,"request_key":"1234567890123456"}`, 400},
		{"executor", "POST", "/payouts", `{"amount_minor":1,"request_key":"short"}`, 400},
		{"admin", "PATCH", "/payouts/-1", `{"status":"paid"}`, 400},
		{"admin", "PATCH", "/payouts/1", `{"status":"requested"}`, 400},
	} {
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set("account", account{ID: 1, Role: tc.role}) })
		financeRoutes(r.Group(""), nil)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%+v: status %d", tc, rec.Code)
		}
	}
}
