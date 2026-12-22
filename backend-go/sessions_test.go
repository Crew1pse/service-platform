package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

func TestSessionDatabase(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	random, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	schema := "session_test_" + random[:16]
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := root.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := root.Exec(cleanup, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(ctx, `
CREATE TABLE accounts(id bigint PRIMARY KEY,email text UNIQUE NOT NULL,name text NOT NULL,
 role text NOT NULL,phone text NOT NULL,password_hash text NOT NULL,email_verified boolean DEFAULT true,approved boolean DEFAULT true);
CREATE TABLE sessions(token text PRIMARY KEY,account_id bigint NOT NULL REFERENCES accounts(id),
 expires_at timestamptz NOT NULL DEFAULT now()+interval '1 day');
CREATE TABLE account_audit(account_id bigint,actor_id bigint,action text);
CREATE TABLE account_tokens(account_id bigint,purpose text,used_at timestamptz);
CREATE TABLE auth_rate_windows(key text PRIMARY KEY,hits integer NOT NULL,expires_at timestamptz NOT NULL);
`); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("SamplePassword123!"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx,
		`INSERT INTO accounts VALUES (1,'one@example.test','One','client','',$1,true,true),
		(2,'two@example.test','Two','executor','',$1,true,true)`, string(hash)); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/login", login(db))
	r.GET("/me", auth(db), func(c *gin.Context) { c.Status(204) })
	r.GET("/sessions", auth(db), sessionSummary(db))
	r.POST("/revoke", auth(db), revokeOtherSessions(db))
	// Simulate a request which was authenticated before another request
	// committed a revocation. This route exists only in this test.
	r.POST("/stale", func(c *gin.Context) { c.Set("account", account{ID: 1}) }, revokeOtherSessions(db))
	r.POST("/stale-password", func(c *gin.Context) { c.Set("account", account{ID: 1}) }, changePassword(db))
	r.POST("/password", auth(db), changePassword(db))
	call := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Platform-Request", "1")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	signIn := func(email string) (*http.Cookie, error) {
		res := call("POST", "/login", fmt.Sprintf(`{"email":%q,"password":"SamplePassword123!"}`, email), nil)
		if res.Code != 200 || len(res.Result().Cookies()) != 1 {
			return nil, fmt.Errorf("login status %d", res.Code)
		}
		return res.Result().Cookies()[0], nil
	}
	first, err := signIn("one@example.test")
	if err != nil {
		t.Fatal(err)
	}
	other, err := signIn("two@example.test")
	if err != nil {
		t.Fatal(err)
	}
	// Parallel logins use independent transactions and must not exceed the limit.
	var wg sync.WaitGroup
	for i := 0; i < maxAccountSessions+2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := signIn("one@example.test"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	latest, err := signIn("one@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if w := call("GET", "/sessions", "", latest); w.Code != 200 || w.Body.String() != `{"active":10,"limit":10}` {
		t.Fatalf("session summary: %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", "/me", "", first); w.Code != 401 {
		t.Fatalf("evicted session: %d", w.Code)
	}
	if w := call("POST", "/stale", "", first); w.Code != 401 {
		t.Fatalf("stale revocation: %d", w.Code)
	}
	if w := call("GET", "/me", "", latest); w.Code != 204 {
		t.Fatalf("latest session: %d", w.Code)
	}
	retained, err := signIn("one@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/revoke", "", retained); w.Code != 200 || w.Body.String() != `{"active":1,"limit":10}` {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		cookie *http.Cookie
		want   int
	}{{latest, 401}, {retained, 204}, {other, 204}} {
		if w := call("GET", "/me", "", tc.cookie); w.Code != tc.want {
			t.Fatalf("session access: %d want %d", w.Code, tc.want)
		}
	}
	if w := call("POST", "/revoke", "", retained); w.Code != 200 {
		t.Fatalf("repeat revoke: %d", w.Code)
	}
	passwordBody := `{"old_password":"SamplePassword123!","new_password":"NewSamplePassword123!"}`
	if w := call("POST", "/stale-password", passwordBody, latest); w.Code != 401 {
		t.Fatalf("stale password change: %d", w.Code)
	}
	if w := call("POST", "/password", passwordBody, retained); w.Code != 200 {
		t.Fatalf("valid password change: %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", "/me", "", retained); w.Code != 401 {
		t.Fatalf("session after password change: %d", w.Code)
	}
	if w := call("GET", "/me", "", other); w.Code != 204 {
		t.Fatalf("other account after password change: %d", w.Code)
	}
	// Two devices attempt distinct password changes using the same old
	// credential. Only the winner may commit; both old sessions are revoked.
	var devices []*http.Cookie
	for i := 0; i < 2; i++ {
		w := call("POST", "/login", `{"email":"one@example.test","password":"NewSamplePassword123!"}`, nil)
		if w.Code != 200 {
			t.Fatalf("new password login: %d", w.Code)
		}
		devices = append(devices, w.Result().Cookies()[0])
	}
	results := make(chan int, 2)
	for i, device := range devices {
		go func() {
			body := fmt.Sprintf(`{"old_password":"NewSamplePassword123!","new_password":"WinnerPassword%d123!"}`, i)
			results <- call("POST", "/password", body, device).Code
		}()
	}
	a, b := <-results, <-results
	if !(a == 200 && b == 401 || a == 401 && b == 200) {
		t.Fatalf("concurrent change statuses: %d, %d", a, b)
	}
	for _, device := range devices {
		if w := call("GET", "/me", "", device); w.Code != 401 {
			t.Fatalf("prior session after concurrent password change: %d", w.Code)
		}
	}
	var audit int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM account_audit WHERE account_id=1 AND action='other_sessions_revoked'`).Scan(&audit); err != nil || audit != 1 {
		t.Fatalf("audit count %d, err=%v", audit, err)
	}
}
