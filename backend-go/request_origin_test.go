package main

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestOriginGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, mode, base, method, site string
		origins                        []string
		status                         int
	}{
		{"private same", "private", "https://service.example/", "POST", "same-origin", []string{"https://service.example"}, 204},
		{"private default port", "private", "https://service.example", "POST", "", []string{"https://SERVICE.example:443"}, 204},
		{"private subdomain", "private", "https://service.example", "POST", "same-site", []string{"https://other.service.example"}, 403},
		{"private downgrade", "private", "https://service.example", "POST", "", []string{"http://service.example"}, 403},
		{"private wrong port", "private", "https://service.example", "PUT", "", []string{"https://service.example:444"}, 403},
		{"private loopback", "private", "https://service.example", "POST", "", []string{"http://localhost:5173"}, 403},
		{"opaque", "private", "https://service.example", "POST", "", []string{"null"}, 403},
		{"multiple", "private", "https://service.example", "DELETE", "", []string{"https://service.example", "https://evil.example"}, 403},
		{"empty", "private", "https://service.example", "POST", "", []string{""}, 403},
		{"path", "private", "https://service.example", "POST", "", []string{"https://service.example/"}, 403},
		{"userinfo", "private", "https://service.example", "POST", "", []string{"https://evil@service.example"}, 403},
		{"cli", "private", "https://service.example", "POST", "", nil, 204},
		{"cross-site no origin", "private", "https://service.example", "POST", "cross-site", nil, 403},
		{"cross-site origin", "private", "https://service.example", "POST", "cross-site", []string{"https://service.example"}, 403},
		{"read", "private", "https://service.example", "GET", "cross-site", nil, 204},
		{"demo alias", "demo", "http://localhost:8080", "POST", "same-origin", []string{"http://127.0.0.1:8080"}, 204},
		{"demo vite", "demo", "", "POST", "same-origin", []string{"http://localhost:5173"}, 204},
		{"demo preview", "demo", "", "POST", "same-origin", []string{"http://[::1]:4173"}, 204},
		{"demo wrong port", "demo", "", "POST", "", []string{"http://localhost:8081"}, 403},
		{"demo deceptive", "demo", "", "POST", "", []string{"http://localhost.evil.example:5173"}, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(apiPrivacy(), requestOriginGuard(runtimeConfig{mode: tc.mode, mailer: localMailer{origin: tc.base}}))
			r.Any("/api/v1/test", func(c *gin.Context) { c.Status(204) })
			req := httptest.NewRequest(tc.method, "/api/v1/test", nil)
			for _, origin := range tc.origins {
				req.Header.Add("Origin", origin)
			}
			req.Header.Set("Sec-Fetch-Site", tc.site)
			req.Header.Set("X-Platform-Request", "1")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.status || rec.Header().Get("Cache-Control") != "private, no-store" ||
				rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Fatalf("status %d, headers %v", rec.Code, rec.Header())
			}
		})
	}
}
