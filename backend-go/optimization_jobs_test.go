package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestOptimizationJobsOwnerAndRequestKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const id = "bfa018a4-c91f-58fb-a7b1-42bfa98faa02"
	const key = "1234567890abcdef1234567890abcdef"
	var posts, reads int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
			var body struct {
				Owner int64   `json:"owner_id"`
				Key   string  `json:"request_key"`
				Costs [][]int `json:"costs"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Owner != 42 || body.Key != key {
				t.Errorf("forwarded wrong request: %+v, %v", body, err)
			}
			if len(body.Costs) == 1 && body.Costs[0][0] == 2 {
				w.WriteHeader(409)
				return
			}
			w.WriteHeader(202)
			_, _ = w.Write([]byte(`{"job_id":"` + id + `","status":"queued"}`))
			return
		}
		reads++
		if r.URL.Path != "/internal/jobs/solve/"+id || r.URL.Query().Get("owner_id") != "42" {
			t.Errorf("unexpected read URI: %s", r.URL)
		}
		w.WriteHeader(404)
	}))
	defer upstream.Close()
	t.Setenv("OPTIMIZER_URL", upstream.URL)
	r := gin.New()
	api := r.Group("/api/v1", func(c *gin.Context) {
		role := "admin"
		if c.GetHeader("Test-Non-Admin") == "1" {
			role = "client"
		}
		c.Set("account", account{ID: 42, Role: role})
	})
	optimizationJobRoutes(api)
	call := func(method, path, body string, deny bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if deny {
			req.Header.Set("Test-Non-Admin", "1")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, tc := range []struct {
		method, path, body string
		deny               bool
		want               int
	}{
		{"POST", "/optimization/jobs", `{"costs":[[1]]}`, false, 422},
		{"POST", "/optimization/jobs", `{"costs":[[1]],"request_key":"short"}`, false, 422},
		{"POST", "/optimization/jobs", `{"costs":[[1]],"request_key":"` + key + `","owner_id":999}`, true, 403},
		{"POST", "/optimization/jobs", `{"costs":[[1]],"request_key":"` + key + `","owner_id":999}`, false, 202},
		{"POST", "/optimization/jobs", `{"costs":[[2]],"request_key":"` + key + `"}`, false, 409},
		{"GET", "/optimization/jobs/" + id, "", true, 403},
		{"GET", "/optimization/jobs/" + id + "?owner_id=999", "", false, 404},
	} {
		if w := call(tc.method, tc.path, tc.body, tc.deny); w.Code != tc.want {
			t.Errorf("%s %s: got %d want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
	if posts != 2 || reads != 1 {
		t.Fatalf("unexpected upstream calls %d %d", posts, reads)
	}
}
