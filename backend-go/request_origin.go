package main

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

type httpOrigin struct {
	scheme, host, port string
}

func parseHTTPOrigin(value string, allowSlash bool) (httpOrigin, bool) {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || strings.Contains(value, "#") ||
		(u.Path != "" && !(allowSlash && u.EscapedPath() == "/")) {
		return httpOrigin{}, false
	}
	port := u.Port()
	switch u.Scheme {
	case "http":
		if port == "" {
			port = "80"
		}
	case "https":
		if port == "" {
			port = "443"
		}
	default:
		return httpOrigin{}, false
	}
	return httpOrigin{u.Scheme, strings.ToLower(u.Hostname()), port}, true
}

func (o httpOrigin) loopback() bool {
	ip := net.ParseIP(o.host)
	return o.host == "localhost" || (ip != nil && ip.IsLoopback())
}

// Browser-origin checks complement SameSite cookies and the required request
// marker. Non-browser API clients need not send Origin. Never trust Host or
// forwarded headers to define the allowed production origin.
func requestOriginGuard(cfg runtimeConfig) gin.HandlerFunc {
	base := cfg.mailer.origin
	if base == "" && cfg.mode == "demo" {
		base = "http://localhost:8080"
	}
	allowed, configured := parseHTTPOrigin(base, true)
	return func(c *gin.Context) {
		method := c.Request.Method
		if !strings.HasPrefix(c.Request.URL.Path, "/api/v1/") || method == http.MethodGet ||
			method == http.MethodHead || method == http.MethodOptions {
			c.Next()
			return
		}
		origins := c.Request.Header.Values("Origin")
		fetchSite := c.Request.Header.Get("Sec-Fetch-Site")
		ok := fetchSite != "cross-site"
		if len(origins) > 0 {
			got, valid := parseHTTPOrigin(origins[0], false)
			same := configured && got == allowed
			// The demo gateway and documented Vite dev/preview servers run on
			// loopback. Private installations have no such exceptions.
			local := cfg.mode == "demo" && configured && allowed.loopback() && got.loopback() &&
				got.scheme == allowed.scheme && (got.port == allowed.port ||
				(got.scheme == "http" && (got.port == "5173" || got.port == "4173")))
			ok = ok && len(origins) == 1 && valid && (same || local)
		}
		if !ok {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Источник запроса не разрешён"})
			return
		}
		c.Next()
	}
}
