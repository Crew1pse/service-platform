package main

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

type integrationStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func checkSocket(ctx context.Context, addr string, redis bool) bool {
	if addr == "" {
		return false
	}
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if redis {
		if _, err = conn.Write([]byte("*1\r\n$4\r\nPING\r\n")); err != nil {
			return false
		}
	}
	line, err := bufio.NewReaderSize(conn, 512).ReadString('\n')
	if err != nil {
		return false
	}
	if redis {
		return strings.HasPrefix(line, "+PONG")
	}
	return strings.HasPrefix(line, "220")
}
func integrationsRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/admin/integrations", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		checks := []integrationStatus{
			{"PostgreSQL", "unavailable", "Проверка соединения"},
			{"Python / FastAPI", "unavailable", "Проверка /health"},
			{"Redis", "unavailable", "Проверка PING"},
			{"SMTP", "unavailable", "Проверка приветствия SMTP; доставка письма не проверяется"},
			{"OSRM", "not_configured", "При отсутствии OSRM используется приблизительная оценка"},
			{"Яндекс Карты", "deferred", "Интеграция отложена"},
			{"Celery", "unavailable", "Проверка ответа фонового worker через брокер"},
			{"Публикация фоновых расчётов", "unavailable", "Проверка цикла доставки записей очереди"},
		}
		var wg sync.WaitGroup
		run := func(i int, fn func() bool) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if fn() {
					checks[i].Status = "healthy"
				}
			}()
		}
		run(0, func() bool { return db.Ping(ctx) == nil })
		run(1, func() bool {
			url := strings.TrimRight(os.Getenv("OPTIMIZER_URL"), "/")
			if url == "" {
				return false
			}
			req, err := http.NewRequestWithContext(ctx, "GET", url+"/health", nil)
			if err != nil {
				return false
			}
			res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
			if err != nil {
				return false
			}
			defer res.Body.Close()
			return res.StatusCode == 200
		})
		run(2, func() bool { return checkSocket(ctx, os.Getenv("REDIS_ADDR"), true) })
		run(6, func() bool {
			if !checkSocket(ctx, os.Getenv("REDIS_ADDR"), true) {
				return false
			}
			url := strings.TrimRight(os.Getenv("OPTIMIZER_URL"), "/")
			if url == "" {
				return false
			}
			req, err := http.NewRequestWithContext(ctx, "GET", url+"/internal/worker-health", nil)
			if err != nil {
				return false
			}
			res, err := (&http.Client{Timeout: 2500 * time.Millisecond}).Do(req)
			if err != nil {
				return false
			}
			defer res.Body.Close()
			return res.StatusCode == 200
		})
		run(7, func() bool {
			url := strings.TrimRight(os.Getenv("OPTIMIZER_URL"), "/")
			if url == "" {
				return false
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/internal/jobs/health", nil)
			if err != nil {
				return false
			}
			res, err := (&http.Client{Timeout: 2500 * time.Millisecond}).Do(req)
			if err != nil {
				return false
			}
			defer res.Body.Close()
			return res.StatusCode == 200
		})
		run(3, func() bool { return checkSocket(ctx, os.Getenv("SMTP_ADDR"), false) })
		if os.Getenv("OSRM_URL") != "" {
			checks[4].Status = "configured"
			checks[4].Detail = "Настроен; нужна отдельная проверка дорожных данных"
		}
		wg.Wait()
		c.JSON(200, checks)
	})
}
