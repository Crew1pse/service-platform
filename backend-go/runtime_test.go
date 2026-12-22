package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

func TestRuntimeConfig(t *testing.T) {
	base := map[string]string{
		"PLATFORM_MODE": "private", "PUBLIC_BASE_URL": "https://service.example",
		"SECURE_COOKIE": "true", "DATABASE_URL": "postgres://test:ExamplePassword123@db:5432/platform",
		"SMTP_ADDR": "smtp.example:587", "SMTP_FROM": "accounts@example.com",
		"SMTP_STARTTLS": "true", "SMTP_USERNAME": "user", "SMTP_PASSWORD": "example",
		"BOOTSTRAP_ADMIN_EMAIL": " Admin@Example.com ", "BOOTSTRAP_ADMIN_PASSWORD": "ExamplePassword123",
		"TRUSTED_PROXIES": "172.29.231.2, ::1",
	}
	cfg, err := readRuntimeConfig(func(k string) string { return base[k] })
	if err != nil || cfg.adminEmail != "admin@example.com" || len(cfg.trustedProxies) != 2 {
		t.Fatalf("valid configuration rejected: %v", err)
	}
	for name, value := range map[string]string{
		"PLATFORM_MODE": "anything", "PUBLIC_BASE_URL": "http://service.example",
		"SECURE_COOKIE": "false", "DATABASE_URL": "postgres://test:localdev@db/platform",
		"SMTP_ADDR": "bad", "SMTP_FROM": "Name <a@example.com>", "SMTP_STARTTLS": "false",
		"SMTP_USERNAME": "", "SMTP_PASSWORD": "", "DEMO_PASSWORD": "LocalDemo123!",
		"BOOTSTRAP_ADMIN_EMAIL": "admin@demo.local", "BOOTSTRAP_ADMIN_PASSWORD": "short",
		"TRUSTED_PROXIES": "0.0.0.0/0",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readRuntimeConfig(func(k string) string {
				if k == name {
					return value
				}
				return base[k]
			})
			if err == nil {
				t.Fatal("unsafe configuration accepted")
			}
		})
	}
	cfg, err = readRuntimeConfig(func(string) string { return "" })
	if err != nil || cfg.mode != "demo" || len(cfg.trustedProxies) != 0 {
		t.Fatal("unexpected local defaults", err)
	}
}

func TestProxyClientIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.RemoteIPHeaders = []string{"X-Forwarded-For"}
	if err := r.SetTrustedProxies([]string{"172.29.231.2"}); err != nil {
		t.Fatal(err)
	}
	r.GET("/", func(c *gin.Context) { c.String(200, c.ClientIP()) })
	for _, tc := range []struct{ peer, want string }{
		{"203.0.113.20:1234", "203.0.113.20"},
		{"172.29.231.2:1234", "198.51.100.5"},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = tc.peer
		req.Header.Set("X-Forwarded-For", "198.51.100.5")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Body.String() != tc.want {
			t.Fatalf("peer %s: got %s want %s", tc.peer, rec.Body.String(), tc.want)
		}
	}
}

// Opt-in integration test; creates and drops only a generated test schema.
// TEST_DATABASE_URL may point at an ordinary PostgreSQL server: this test
// covers runtime tables, not spatial queries.
func TestRuntimeDatabase(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	token, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	schema := "runtime_test_" + token[:16]
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = root.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := root.Exec(dropCtx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	newPool := func() *pgxpool.Pool {
		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return pool
	}
	db, replica := newPool(), newPool()
	defer db.Close()
	defer replica.Close()
	exec := func(q string, args ...any) {
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
CREATE TABLE accounts(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,email text UNIQUE NOT NULL,
 name text NOT NULL,role text NOT NULL,password_hash text NOT NULL,email_verified boolean DEFAULT true,approved boolean DEFAULT true);
CREATE TABLE account_audit(account_id bigint,actor_id bigint,action text);
CREATE TABLE orders(id bigint PRIMARY KEY,client_id bigint,executor_id bigint,status text);
CREATE TABLE sessions(token text PRIMARY KEY,expires_at timestamptz NOT NULL);
CREATE TABLE account_tokens(digest text PRIMARY KEY,expires_at timestamptz NOT NULL);
CREATE TABLE dispatch_plans(id bigint PRIMARY KEY,expires_at timestamptz NOT NULL,applied_at timestamptz);
`)
	if err := migrateRuntime(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := migrateRuntime(ctx, db); err != nil {
		t.Fatal("repeat migration", err)
	}
	t.Run("shared limiter", func(t *testing.T) {
		var accepted atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 24; i++ {
			pool := db
			if i%2 == 0 {
				pool = replica
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				allowed, err := (authLimiter{db: pool, scope: "login", max: 5, window: time.Minute}).allow(ctx, "same")
				if err != nil {
					t.Error(err)
				}
				if allowed {
					accepted.Add(1)
				}
			}()
		}
		wg.Wait()
		if accepted.Load() != 5 {
			t.Fatalf("shared limit accepted %d", accepted.Load())
		}
		l := authLimiter{db: replica, scope: "login", max: 5, window: time.Minute}
		if allowed, err := l.allow(ctx, "other"); err != nil || !allowed {
			t.Fatal("isolated key", err)
		}
		exec("UPDATE auth_rate_windows SET expires_at=now()-interval '1 second' WHERE key=$1", digest("login\x00same"))
		if allowed, err := l.allow(ctx, "same"); err != nil || !allowed {
			t.Fatal("expired window did not reset", err)
		}
	})
	t.Run("account address quotas across replicas", func(t *testing.T) {
		const address = "target@example.test"
		var accepted atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 32; i++ {
			pool := db
			raw := " TARGET@EXAMPLE.TEST "
			if i%2 == 0 {
				pool, raw = replica, address
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				email, valid := normalizedEmail(raw)
				if !valid {
					t.Error("email validation")
					return
				}
				ok, err := loginTargetQuota(ctx, pool, email)
				if err != nil {
					t.Error(err)
				}
				if ok {
					accepted.Add(1)
				}
			}()
		}
		wg.Wait()
		if accepted.Load() != 20 {
			t.Fatalf("expected 20 shared login permits, got %d", accepted.Load())
		}
		if ok, err := loginTargetQuota(ctx, replica, "independent@example.test"); err != nil || !ok {
			t.Fatal("independent recipient affected", err)
		}
		exec("UPDATE auth_rate_windows SET expires_at=now()-interval '1 second' WHERE key=$1", digest("login-target\x00"+address))
		if ok, err := loginTargetQuota(ctx, db, address); err != nil || !ok {
			t.Fatal("login quota did not reset", err)
		}

		accepted.Store(0)
		for i := 0; i < 12; i++ {
			pool := db
			if i%2 == 0 {
				pool = replica
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, err := mailTargetQuota(ctx, pool, address, "reset")
				if err != nil {
					t.Error(err)
				}
				if ok {
					accepted.Add(1)
				}
			}()
		}
		wg.Wait()
		if accepted.Load() != 1 {
			t.Fatalf("expected one mail permit, got %d", accepted.Load())
		}
		if ok, err := mailTargetQuota(ctx, replica, address, "verify"); err != nil || !ok {
			t.Fatal("different purpose affected", err)
		}
		for i := 0; i < 3; i++ {
			exec("UPDATE auth_rate_windows SET expires_at=now()-interval '1 second' WHERE key=$1", digest("mail-target-minute-reset\x00"+address))
			ok, err := mailTargetQuota(ctx, db, address, "reset")
			if err != nil || ok != (i < 2) {
				t.Fatalf("long-window quota, try %d: allowed %v err %v", i, ok, err)
			}
		}
		var rawKeys int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM auth_rate_windows WHERE key LIKE '%@%'").Scan(&rawKeys); err != nil || rawKeys != 0 {
			t.Fatal("raw email in rate keys", err)
		}
	})
	t.Run("cleanup", func(t *testing.T) {
		exec(`INSERT INTO sessions VALUES('old',now()-interval '1 day'),('live',now()+interval '1 day');
INSERT INTO account_tokens VALUES('old',now()-interval '1 hour'),('live',now()+interval '1 hour');
INSERT INTO auth_rate_windows VALUES('expired',1,now()-interval '1 second');
INSERT INTO dispatch_plans VALUES(1,now()-interval '2 days',NULL),(2,now()-interval '2 days',now()),(3,now()+interval '1 hour',NULL);`)
		if err := cleanupExpired(ctx, db); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			"SELECT count(*) FROM sessions WHERE token='live'",
			"SELECT count(*) FROM account_tokens WHERE digest='live'",
			"SELECT count(*) FROM dispatch_plans WHERE id=2",
			"SELECT count(*) FROM dispatch_plans WHERE id=3",
		} {
			var count int
			if err := db.QueryRow(ctx, q).Scan(&count); err != nil || count != 1 {
				t.Fatal(q, count, err)
			}
		}
		for _, q := range []string{
			"SELECT count(*) FROM sessions WHERE token='old'",
			"SELECT count(*) FROM account_tokens WHERE digest='old'",
			"SELECT count(*) FROM auth_rate_windows WHERE key='expired'",
			"SELECT count(*) FROM dispatch_plans WHERE id=1",
		} {
			var count int
			if err := db.QueryRow(ctx, q).Scan(&count); err != nil || count != 0 {
				t.Fatal(q, count, err)
			}
		}
	})
	t.Run("bootstrap", func(t *testing.T) {
		cfg := runtimeConfig{mode: "private", adminEmail: "admin@example.com", adminPassword: "ExamplePassword123"}
		if err := configureAccounts(ctx, db, runtimeConfig{mode: "private"}); err == nil {
			t.Fatal("missing administrator not rejected")
		}
		exec("INSERT INTO accounts(email,name,role,password_hash) VALUES('admin@example.com','Test','client','old')")
		if err := configureAccounts(ctx, db, cfg); err == nil {
			t.Fatal("existing user promoted")
		}
		exec("DELETE FROM accounts")
		if err := configureAccounts(ctx, db, cfg); err != nil {
			t.Fatal(err)
		}
		if err := configureAccounts(ctx, replica, runtimeConfig{mode: "private", adminEmail: cfg.adminEmail, adminPassword: "DifferentPassword123"}); err != nil {
			t.Fatal(err)
		}
		var hash, role string
		if err := db.QueryRow(ctx, "SELECT password_hash,role FROM accounts WHERE email=$1", cfg.adminEmail).Scan(&hash, &role); err != nil {
			t.Fatal(err)
		}
		if role != "admin" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(cfg.adminPassword)) != nil {
			t.Fatal("bootstrap replaced account")
		}
		if err := configureAccounts(ctx, db, runtimeConfig{mode: "demo", demoPassword: "LocalDemo123!"}); err == nil || !strings.Contains(err.Error(), "mode") {
			t.Fatal("mode switch was not blocked", err)
		}
		var count int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM account_audit WHERE action='admin_bootstrapped'").Scan(&count); err != nil || count != 1 {
			t.Fatal(fmt.Sprintf("audit count %d", count), err)
		}
	})
}
