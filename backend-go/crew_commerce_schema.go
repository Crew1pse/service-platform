package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

func migrateCrewCommerce(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS crew_commerce_settings (
 id integer PRIMARY KEY CHECK(id=1),
 organization_bps integer NOT NULL CHECK(organization_bps BETWEEN 0 AND 5000),
 revision bigint NOT NULL DEFAULT 1
);
INSERT INTO crew_commerce_settings(id,organization_bps) VALUES(1,1000) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS crew_quotes (
 request_id bigint PRIMARY KEY REFERENCES crew_requests(id),
 revision text NOT NULL CHECK(length(revision)=64),
 commission_bps integer NOT NULL CHECK(commission_bps BETWEEN 0 AND 5000),
 organization_bps integer NOT NULL CHECK(organization_bps BETWEEN 0 AND 5000),
 gross_minor bigint NOT NULL CHECK(gross_minor>0),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS crew_quote_lines (
 request_id bigint NOT NULL REFERENCES crew_quotes(request_id),
 position integer NOT NULL CHECK(position BETWEEN 1 AND 4),
 service_id bigint NOT NULL REFERENCES catalog_services(id),
 service_name text NOT NULL,
 skill text NOT NULL CHECK(skill IN ('general','plumbing','electrical','cleaning')),
 base_minor bigint NOT NULL CHECK(base_minor BETWEEN 0 AND 100000000),
 hourly_minor bigint NOT NULL CHECK(hourly_minor BETWEEN 0 AND 100000000),
 tariff_revision bigint NOT NULL CHECK(tariff_revision>0),
 gross_minor bigint NOT NULL CHECK(gross_minor>0),
 commission_minor bigint NOT NULL CHECK(commission_minor BETWEEN 0 AND gross_minor),
 organization_minor bigint NOT NULL CHECK(organization_minor BETWEEN 0 AND gross_minor-commission_minor),
 net_minor bigint GENERATED ALWAYS AS (gross_minor-commission_minor-organization_minor) STORED,
 PRIMARY KEY(request_id,position)
);
CREATE TABLE IF NOT EXISTS crew_settlements (
 request_id bigint PRIMARY KEY REFERENCES crew_quotes(request_id),
 attempt_id bigint NOT NULL UNIQUE REFERENCES crew_attempts(id),
 provider_id bigint NOT NULL,
 organization_id bigint NOT NULL,
 provider_name text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(provider_id,organization_id) REFERENCES providers(id,organization_id)
);
CREATE INDEX IF NOT EXISTS crew_settlements_org_idx ON crew_settlements(organization_id,request_id DESC);
CREATE TABLE IF NOT EXISTS crew_settlement_members (
 request_id bigint NOT NULL REFERENCES crew_settlements(request_id),
 position integer NOT NULL,
 executor_id bigint NOT NULL REFERENCES accounts(id),
 worker_name text NOT NULL,
 PRIMARY KEY(request_id,position),
 UNIQUE(request_id,executor_id),
 FOREIGN KEY(request_id,position) REFERENCES crew_quote_lines(request_id,position)
);
CREATE INDEX IF NOT EXISTS crew_settlement_worker_idx ON crew_settlement_members(executor_id,request_id DESC);
CREATE TABLE IF NOT EXISTS organization_payout_requests (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 organization_id bigint NOT NULL REFERENCES organizations(id),
 requested_by bigint NOT NULL REFERENCES accounts(id),
 amount_minor bigint NOT NULL CHECK(amount_minor>0),
 request_key text NOT NULL,
 status text NOT NULL DEFAULT 'requested' CHECK(status IN ('requested','paid','rejected')),
 created_at timestamptz NOT NULL DEFAULT now(),
 resolved_at timestamptz,
 resolved_by bigint REFERENCES accounts(id),
 UNIQUE(organization_id,request_key)
);
CREATE INDEX IF NOT EXISTS organization_payouts_status_idx ON organization_payout_requests(organization_id,status,id DESC);

CREATE OR REPLACE VIEW worker_accruals AS
 SELECT 'order'::text AS source,s.order_id,0 AS position,s.executor_id,a.name AS executor,o.title,
 s.gross_minor,s.commission_minor,0::bigint AS organization_minor,s.net_minor,s.created_at
 FROM order_settlements s JOIN orders o ON o.id=s.order_id JOIN accounts a ON a.id=s.executor_id
 UNION ALL
 SELECT 'crew',s.request_id,m.position,m.executor_id,m.worker_name,l.service_name,
 l.gross_minor,l.commission_minor,l.organization_minor,l.net_minor,s.created_at
 FROM crew_settlements s JOIN crew_settlement_members m ON m.request_id=s.request_id
 JOIN crew_quote_lines l ON l.request_id=m.request_id AND l.position=m.position;

CREATE OR REPLACE VIEW organization_accruals AS
 SELECT s.request_id,s.organization_id,s.provider_name,q.gross_minor,
 (SELECT sum(l.organization_minor)::bigint FROM crew_quote_lines l WHERE l.request_id=s.request_id) AS net_minor,s.created_at
 FROM crew_settlements s JOIN crew_quotes q ON q.request_id=s.request_id;
`)
	return err
}
