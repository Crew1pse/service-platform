package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Amounts are stored as integer kopecks, never floating-point currency.
func migrateCommerce(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS catalog_services (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 name text NOT NULL UNIQUE CHECK(length(trim(name)) BETWEEN 1 AND 120),
 description text NOT NULL DEFAULT '',
 skill text NOT NULL CHECK(skill IN ('general','plumbing','electrical','cleaning')),
 base_minor bigint NOT NULL CHECK(base_minor BETWEEN 0 AND 100000000),
 hourly_minor bigint NOT NULL CHECK(hourly_minor BETWEEN 0 AND 100000000),
 active boolean NOT NULL DEFAULT true,
 revision bigint NOT NULL DEFAULT 1,
 CHECK(base_minor>0 OR hourly_minor>0)
);
CREATE TABLE IF NOT EXISTS commerce_seed (id integer PRIMARY KEY CHECK(id=1));
WITH seed AS (INSERT INTO commerce_seed(id) VALUES(1) ON CONFLICT DO NOTHING RETURNING id)
INSERT INTO catalog_services(name,description,skill,base_minor,hourly_minor) SELECT v.* FROM seed CROSS JOIN (VALUES
 ('Общие бытовые работы','Помощь с мелкими бытовыми задачами','general',30000,90000),
 ('Сантехнические работы','Диагностика и мелкий ремонт сантехники','plumbing',45000,120000),
 ('Электромонтажные работы','Диагностика и мелкие электромонтажные работы','electrical',50000,130000),
 ('Уборка помещения','Поддерживающая уборка помещения','cleaning',20000,70000)) AS v(name,description,skill,base_minor,hourly_minor) WHERE true
 ON CONFLICT(name) DO NOTHING;
CREATE TABLE IF NOT EXISTS commerce_settings (
 id integer PRIMARY KEY CHECK(id=1),
 commission_bps integer NOT NULL CHECK(commission_bps BETWEEN 0 AND 5000),
 revision bigint NOT NULL DEFAULT 1
);
INSERT INTO commerce_settings(id,commission_bps) VALUES(1,1500) ON CONFLICT DO NOTHING;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS service_id bigint REFERENCES catalog_services(id);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS price_minor bigint CHECK(price_minor>=0);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS commission_minor bigint CHECK(commission_minor>=0 AND commission_minor<=price_minor);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS commission_bps integer CHECK(commission_bps BETWEEN 0 AND 5000);
CREATE TABLE IF NOT EXISTS order_settlements (
 order_id bigint PRIMARY KEY REFERENCES orders(id),
 executor_id bigint NOT NULL REFERENCES accounts(id),
 gross_minor bigint NOT NULL CHECK(gross_minor>0),
 commission_minor bigint NOT NULL CHECK(commission_minor BETWEEN 0 AND gross_minor),
 net_minor bigint GENERATED ALWAYS AS (gross_minor-commission_minor) STORED,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS settlements_executor_idx ON order_settlements(executor_id);
CREATE TABLE IF NOT EXISTS payout_requests (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 executor_id bigint NOT NULL REFERENCES accounts(id),
 amount_minor bigint NOT NULL CHECK(amount_minor>0),
 request_key text NOT NULL,
 status text NOT NULL DEFAULT 'requested' CHECK(status IN ('requested','paid','rejected')),
 created_at timestamptz NOT NULL DEFAULT now(),
 resolved_at timestamptz,
 resolved_by bigint REFERENCES accounts(id),
 UNIQUE(executor_id,request_key)
);
CREATE INDEX IF NOT EXISTS payout_executor_idx ON payout_requests(executor_id,status);
CREATE TABLE IF NOT EXISTS order_reviews (
 order_id bigint PRIMARY KEY REFERENCES orders(id),
 client_id bigint NOT NULL REFERENCES accounts(id),
 executor_id bigint NOT NULL REFERENCES accounts(id),
 rating integer NOT NULL CHECK(rating BETWEEN 1 AND 5),
 comment text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS reviews_executor_idx ON order_reviews(executor_id);
`)
	return err
}
