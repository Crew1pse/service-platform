package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

var competencySkills = map[string]string{
	"assembly": "general", "mounting": "general", "minor_repair": "general",
	"leaks": "plumbing", "drain": "plumbing", "fixtures": "plumbing",
	"outlets": "electrical", "lighting": "electrical", "wiring": "electrical",
	"kitchen_clean": "cleaning", "bathroom_clean": "cleaning", "deep_clean": "cleaning",
}

func migrateMatching(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS location_updated_at timestamptz;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS description text NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN IF NOT EXISTS competency text NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN IF NOT EXISTS auto_match boolean NOT NULL DEFAULT false;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS offer_expires_at timestamptz;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS completed_at timestamptz;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS last_match_attempt timestamptz;
CREATE TABLE IF NOT EXISTS worker_competencies (
 executor_id bigint NOT NULL REFERENCES accounts(id),
 code text NOT NULL CHECK(code IN ('assembly','mounting','minor_repair','leaks','drain','fixtures','outlets','lighting','wiring','kitchen_clean','bathroom_clean','deep_clean')),
 PRIMARY KEY(executor_id,code)
);
CREATE TABLE IF NOT EXISTS dispatch_offers (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 order_id bigint NOT NULL REFERENCES orders(id),
 executor_id bigint NOT NULL REFERENCES accounts(id),
 source text NOT NULL CHECK(source IN ('manual','plan','auto','legacy')),
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','accepted','declined','expired','cancelled','completed')),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 responded_at timestamptz,
 planned_start timestamptz,
 arrival_at timestamptz,
 completed_at timestamptz,
 features jsonb,
 score integer CHECK(score BETWEEN 0 AND 10000),
 policy_version text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS one_pending_order_offer ON dispatch_offers(order_id) WHERE status='pending';
DROP INDEX IF EXISTS one_pending_worker_offer;
CREATE INDEX IF NOT EXISTS dispatch_worker_schedule_idx ON orders(executor_id,planned_start) WHERE status IN ('offered','accepted','on_the_way','arrived','in_progress');
CREATE INDEX IF NOT EXISTS offer_worker_history_idx ON dispatch_offers(executor_id,created_at DESC);
CREATE INDEX IF NOT EXISTS offer_order_history_idx ON dispatch_offers(order_id);
CREATE INDEX IF NOT EXISTS offer_expiry_idx ON dispatch_offers(expires_at) WHERE status='pending';
CREATE INDEX IF NOT EXISTS completed_worker_skill_idx ON orders(executor_id,skill,completed_at) WHERE status='completed';
UPDATE orders o SET completed_at=(SELECT max(e.created_at) FROM order_events e WHERE e.order_id=o.id AND e.status='completed')
 WHERE o.status='completed' AND o.completed_at IS NULL;
-- V9 outstanding offers had no deadline. Give them a fresh response window
-- on migration; existing accepted work is left untouched.
UPDATE orders SET offer_expires_at=now()+interval '2 minutes' WHERE status='offered' AND executor_id IS NOT NULL AND offer_expires_at IS NULL;
INSERT INTO dispatch_offers(order_id,executor_id,source,expires_at,planned_start)
 SELECT id,executor_id,'legacy',offer_expires_at,planned_start FROM orders o
 WHERE status='offered' AND executor_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM dispatch_offers d WHERE d.order_id=o.id AND d.status='pending')
 ON CONFLICT DO NOTHING;
`)
	return err
}
