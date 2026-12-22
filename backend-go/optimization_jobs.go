package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

var solveRequestKey = regexp.MustCompile(`^[a-f0-9]{32}$`)
var solveJobID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-5[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

func optimizationJobRoutes(api *gin.RouterGroup) {
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	forward := func(c *gin.Context, path string, body []byte) {
		base := strings.TrimRight(os.Getenv("OPTIMIZER_URL"), "/")
		req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, base+path, bytes.NewReader(body))
		if err != nil {
			c.JSON(503, gin.H{"error": "Фоновый расчёт недоступен"})
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			c.JSON(503, gin.H{"error": "Фоновый расчёт недоступен"})
			return
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case 200, 202:
			data, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
			if err != nil || len(data) > 65536 || !json.Valid(data) {
				c.JSON(502, gin.H{"error": "Некорректный ответ решателя"})
				return
			}
			c.Data(resp.StatusCode, "application/json", data)
		case 404:
			c.JSON(404, gin.H{"error": "Расчёт не найден или срок хранения истёк"})
		case 409:
			c.JSON(409, gin.H{"error": "Ключ расчёта уже использован для другой матрицы"})
		case 422:
			c.JSON(422, gin.H{"error": "Некорректная матрица затрат"})
		case 503:
			c.Header("Retry-After", "5")
			c.JSON(503, gin.H{"error": "Очередь фоновых расчётов переполнена или недоступна"})
		default:
			c.JSON(502, gin.H{"error": "Фоновый решатель недоступен"})
		}
	}
	api.POST("/optimization/jobs", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var payload struct {
			Costs      [][]int `json:"costs"`
			RequestKey string  `json:"request_key"`
		}
		if c.ShouldBindJSON(&payload) != nil || !validSolveCosts(payload.Costs) || !solveRequestKey.MatchString(payload.RequestKey) {
			c.JSON(422, gin.H{"error": "Некорректная матрица затрат"})
			return
		}
		body, _ := json.Marshal(struct {
			Costs      [][]int `json:"costs"`
			RequestKey string  `json:"request_key"`
			OwnerID    int64   `json:"owner_id"`
		}{payload.Costs, payload.RequestKey, current(c).ID})
		forward(c, "/internal/jobs/solve", body)
	})
	api.GET("/optimization/jobs/:id", func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		id := c.Param("id")
		if !solveJobID.MatchString(id) {
			c.Status(404)
			return
		}
		forward(c, "/internal/jobs/solve/"+id+"?owner_id="+strconv.FormatInt(current(c).ID, 10), nil)
	})
}

func validSolveCosts(costs [][]int) bool {
	if len(costs) == 0 || len(costs) > 50 || len(costs[0]) < len(costs) || len(costs[0]) > 50 {
		return false
	}
	for _, row := range costs {
		if len(row) != len(costs[0]) {
			return false
		}
		for _, x := range row {
			if x < 0 || x > 1000000 {
				return false
			}
		}
	}
	return true
}
