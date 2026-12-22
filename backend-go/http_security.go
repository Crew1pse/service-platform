package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const normalBodyLimit int64 = 1 << 20
const accountBodyLimit int64 = 16 << 10

// Apply before admission/auth/recovery, including errors and unmatched API
// paths. Instruct HTTP caches not to store account-specific data.
func apiPrivacy() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.URL.Path == "/api/v1" || strings.HasPrefix(c.Request.URL.Path, "/api/v1/") {
			c.Header("Cache-Control", "private, no-store")
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Referrer-Policy", "no-referrer")
			c.Header("X-Frame-Options", "DENY")
		}
		c.Next()
	}
}

func limitRequestBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		limit := normalBodyLimit
		if accountWorkPath(c.FullPath()) {
			limit = accountBodyLimit
		}
		if c.Request.Method == http.MethodPost && c.FullPath() == "/api/v1/orders/:id/photos" {
			limit = photoUploadLimit + 64*1024
		}
		// Reject oversized declared bodies before auth, parsing or DB work.
		// For unknown lengths, the reader still bounds consumed bytes.
		if c.Request.ContentLength > limit {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Слишком большой запрос"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

// A missing or invisible order always yields 404. Operational DB failures
// must not look like missing data; never send raw database errors to clients.
func orderLookupFailed(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pgx.ErrNoRows) {
		c.Status(http.StatusNotFound)
	} else {
		c.Status(http.StatusInternalServerError)
	}
	return true
}
