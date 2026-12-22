package main

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
)

func migratePlanning(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
ALTER TABLE orders ADD COLUMN IF NOT EXISTS skill text NOT NULL DEFAULT 'general'
 CHECK(skill IN ('general','plumbing','electrical','cleaning'));
ALTER TABLE orders ADD COLUMN IF NOT EXISTS window_start timestamptz;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS window_end timestamptz;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS duration_minutes integer NOT NULL DEFAULT 60 CHECK(duration_minutes BETWEEN 15 AND 480);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS planned_start timestamptz;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS skill text NOT NULL DEFAULT 'general'
 CHECK(skill IN ('general','plumbing','electrical','cleaning'));
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS online boolean NOT NULL DEFAULT false;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS rating integer NOT NULL DEFAULT 80 CHECK(rating BETWEEN 0 AND 100);
CREATE TABLE IF NOT EXISTS work_shifts (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 executor_id bigint NOT NULL REFERENCES accounts(id),
 starts_at timestamptz NOT NULL,
 ends_at timestamptz NOT NULL,
 CHECK(ends_at>starts_at AND ends_at<=starts_at+interval '24 hours')
);
CREATE INDEX IF NOT EXISTS work_shifts_executor_idx ON work_shifts(executor_id,starts_at,ends_at);
CREATE TABLE IF NOT EXISTS dispatch_plans (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 owner_id bigint NOT NULL REFERENCES accounts(id),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL DEFAULT now()+interval '2 minutes',
 payload jsonb NOT NULL,
 applied_at timestamptz
);
CREATE INDEX IF NOT EXISTS dispatch_plans_expiry_idx ON dispatch_plans(expires_at);
`)
	return err
}
