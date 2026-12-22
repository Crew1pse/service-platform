package main

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
)

func migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, e := db.Exec(ctx, `CREATE TABLE IF NOT EXISTS accounts(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,email text UNIQUE NOT NULL,name text NOT NULL,role text NOT NULL CHECK(role IN ('client','executor','admin')),password_hash text NOT NULL); CREATE TABLE IF NOT EXISTS sessions(token text PRIMARY KEY,account_id bigint NOT NULL REFERENCES accounts(id),expires_at timestamptz NOT NULL DEFAULT now()+interval '1 day'); ALTER TABLE orders ADD COLUMN IF NOT EXISTS client_id bigint REFERENCES accounts(id); ALTER TABLE orders ADD COLUMN IF NOT EXISTS executor_id bigint REFERENCES accounts(id); ALTER TABLE orders DROP CONSTRAINT IF EXISTS orders_status_check; ALTER TABLE orders ADD CONSTRAINT orders_status_check CHECK(status IN ('created','offered','accepted','on_the_way','arrived','in_progress','awaiting_confirmation','completed','cancelled')); ALTER TABLE workspace_records ADD COLUMN IF NOT EXISTS owner_id bigint REFERENCES accounts(id); ALTER TABLE orders ADD COLUMN IF NOT EXISTS location geography(Point,4326); ALTER TABLE accounts ADD COLUMN IF NOT EXISTS location geography(Point,4326); CREATE INDEX IF NOT EXISTS orders_location_idx ON orders USING gist(location); CREATE INDEX IF NOT EXISTS accounts_location_idx ON accounts USING gist(location); CREATE INDEX IF NOT EXISTS orders_client_idx ON orders(client_id); CREATE INDEX IF NOT EXISTS orders_executor_idx ON orders(executor_id);`)
	return e
}
