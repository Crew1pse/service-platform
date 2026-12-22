package main

import (
	"io"
	"log"
	"time"

	"github.com/gin-gonic/gin"
)

// Use registered route templates instead of raw URLs, query strings, IP
// addresses or session headers. An unmatched path is never echoed into logs.
func accessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		if healthPath(route) {
			return
		}
		log.Printf("http method=%s route=%s status=%d latency=%s", c.Request.Method, route, c.Writer.Status(), time.Since(start).Round(time.Microsecond))
	}
}

// Gin's stock recovery can dump request metadata. Keep diagnostics limited to
// the registered route, without cookies, authorization headers or request body.
func safeRecovery() gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) {
		log.Printf("request panic route=%s", c.FullPath())
		c.AbortWithStatus(500)
	})
}
