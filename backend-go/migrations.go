package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

type migration struct {
	id  string
	run func(context.Context, *pgxpool.Pool) error
}

func migrateBase(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
ALTER TABLE orders ADD COLUMN IF NOT EXISTS executor text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS workspace_records(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 section text NOT NULL, name text NOT NULL, detail text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS order_events(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 order_id bigint NOT NULL REFERENCES orders(id), status text NOT NULL, executor text NOT NULL, created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS order_events_order_id_idx ON order_events(order_id,id DESC);
`)
	return err
}

var migrations = []migration{
	{"001-base", migrateBase},
	{"002-accounts-core", migrate},
	{"003-planning", migratePlanning},
	{"004-accounts", migrateAccounts},
	{"005-commerce", migrateCommerce},
	{"006-support", migrateSupport},
	{"007-teams", migrateTeams},
	{"008-matching", migrateMatching},
	{"009-interaction", migrateInteraction},
	{"010-reports", migrateReports},
	{"011-schedule-health", migrateScheduleHealth},
	{"012-live-events", migrateLiveEvents},
	{"013-photos", migratePhotos},
	{"014-runtime", migrateRuntime},
	{"015-organizations", migrateOrganizations},
	{"016-provider-dispatch", migrateProviderDispatch},
	{"017-crew-requests", migrateCrew},
	{"018-crew-positions-auto", migrateCrewPositions},
	{"019-crew-commerce", migrateCrewCommerce},
	{"020-mixed-schedule", migrateMixedSchedule},
	{"021-dispatch-scale", migrateDispatchScale},
	{"022-dispatch-queue", migrateDispatchQueue},
	{"023-forecast-history", migrateForecast},
	{"024-crew-creation-idempotency", migrateCrewCreation},
}

// A dedicated connection holds the advisory lock for the entire upgrade and
// bootstrap. Older databases have no ledger; the existing migrations are
// idempotent and can populate it on the first V18 start.
func upgradeDatabase(ctx context.Context, db *pgxpool.Pool, cfg runtimeConfig) error {
	lock, err := pgx.Connect(ctx, db.Config().ConnString())
	if err != nil {
		return fmt.Errorf("connect migration coordinator: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = lock.Close(closeCtx)
	}()
	if _, err := lock.Exec(ctx, "SELECT pg_advisory_lock(827342)"); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	if _, err := lock.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
 id text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	for _, m := range migrations {
		var exists bool
		if err := lock.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE id=$1)", m.id).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		if err := m.run(ctx, db); err != nil {
			return fmt.Errorf("migration %s: %w", m.id, err)
		}
		if _, err := lock.Exec(ctx, "INSERT INTO schema_migrations(id) VALUES($1)", m.id); err != nil {
			return err
		}
	}
	return configureAccounts(ctx, db, cfg)
}

func configureAccounts(ctx context.Context, db *pgxpool.Pool, cfg runtimeConfig) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Pin the mode to the database. A misconfigured restart must not seed
	// public demo credentials into a private installation.
	if _, err := tx.Exec(ctx, "INSERT INTO platform_runtime(id,mode) VALUES(1,$1) ON CONFLICT(id) DO NOTHING", cfg.mode); err != nil {
		return err
	}
	var databaseMode string
	if err := tx.QueryRow(ctx, "SELECT mode FROM platform_runtime WHERE id=1 FOR UPDATE").Scan(&databaseMode); err != nil {
		return err
	}
	if databaseMode != cfg.mode {
		return fmt.Errorf("database mode does not match PLATFORM_MODE; use a separate database")
	}

	if cfg.mode == "private" {
		var demoExists, adminExists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM accounts WHERE lower(email) LIKE '%@demo.local'),
 EXISTS(SELECT 1 FROM accounts WHERE role='admin' AND approved AND email_verified)`).Scan(&demoExists, &adminExists); err != nil {
			return err
		}
		if demoExists {
			return fmt.Errorf("private mode requires a database without demo accounts; use a separate database")
		}
		if !adminExists {
			if cfg.adminEmail == "" {
				return fmt.Errorf("no active administrator: set BOOTSTRAP_ADMIN_EMAIL and BOOTSTRAP_ADMIN_PASSWORD")
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(cfg.adminPassword), bcrypt.DefaultCost)
			if err != nil {
				return err
			}
			var id int64
			err = tx.QueryRow(ctx, `INSERT INTO accounts(email,name,role,password_hash,email_verified,approved)
 VALUES($1,'Администратор','admin',$2,true,true) ON CONFLICT(email) DO NOTHING RETURNING id`,
				cfg.adminEmail, string(hash)).Scan(&id)
			if err == pgx.ErrNoRows {
				return fmt.Errorf("bootstrap email already belongs to an account; no role or password was changed")
			}
			if err != nil {
				return err
			}
			if err := auditAccount(ctx, tx, id, nil, "admin_bootstrapped"); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}
	if cfg.demoPassword != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(cfg.demoPassword), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		for _, a := range [][3]string{{"client@demo.local", "Клиент", "client"}, {"executor@demo.local", "Исполнитель 1", "executor"}, {"admin@demo.local", "Диспетчер", "admin"}, {"executor2@demo.local", "Исполнитель 2", "executor"}} {
			if _, err := tx.Exec(ctx, `INSERT INTO accounts(email,name,role,password_hash) VALUES($1,$2,$3,$4) ON CONFLICT(email) DO NOTHING`, a[0], a[1], a[2], string(hash)); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

func migrateRuntime(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS platform_runtime(id integer PRIMARY KEY CHECK(id=1), mode text NOT NULL CHECK(mode IN ('demo','private')));
CREATE TABLE IF NOT EXISTS auth_rate_windows (
 key text PRIMARY KEY, hits integer NOT NULL CHECK(hits>0), expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS auth_rate_expiry_idx ON auth_rate_windows(expires_at);
CREATE INDEX IF NOT EXISTS sessions_expiry_idx ON sessions(expires_at);
CREATE INDEX IF NOT EXISTS orders_client_page_idx ON orders(client_id,id DESC);
CREATE INDEX IF NOT EXISTS orders_executor_page_idx ON orders(executor_id,id DESC);
CREATE INDEX IF NOT EXISTS orders_status_page_idx ON orders(status,id DESC);
`)
	return err
}

func cleanupExpired(ctx context.Context, db *pgxpool.Pool) error {
	// Bound row locks and transaction sizes. Order and accounting history,
	// idempotency keys and applied dispatch plans remain intact.
	for _, q := range []string{
		`DELETE FROM sessions WHERE token IN (SELECT token FROM sessions WHERE expires_at<=now() ORDER BY expires_at LIMIT 1000 FOR UPDATE SKIP LOCKED)`,
		`DELETE FROM account_tokens WHERE digest IN (SELECT digest FROM account_tokens WHERE expires_at<=now() ORDER BY expires_at LIMIT 1000 FOR UPDATE SKIP LOCKED)`,
		`DELETE FROM auth_rate_windows WHERE key IN (SELECT key FROM auth_rate_windows WHERE expires_at<=now() ORDER BY expires_at LIMIT 1000 FOR UPDATE SKIP LOCKED)`,
		`DELETE FROM dispatch_plans WHERE id IN (SELECT id FROM dispatch_plans WHERE expires_at<now()-interval '1 day' AND applied_at IS NULL ORDER BY expires_at LIMIT 1000 FOR UPDATE SKIP LOCKED)`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func runMaintenance(ctx context.Context, db *pgxpool.Pool, onError func(error)) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		cleanCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := cleanupExpired(cleanCtx, db)
		cancel()
		if err != nil && ctx.Err() == nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
