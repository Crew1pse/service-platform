package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Provider identity is separate from the physical resource (accounts.id).
// Existing appointments and financial records still refer to that resource.
func migrateProviderDispatch(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
ALTER TABLE orders ADD COLUMN IF NOT EXISTS provider_preference text NOT NULL DEFAULT 'solo'
 CHECK(provider_preference IN ('solo','team','company','any'));
ALTER TABLE orders ADD COLUMN IF NOT EXISTS provider_id bigint REFERENCES providers(id);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS provider_kind text CHECK(provider_kind IN ('solo','team','company'));
ALTER TABLE orders ADD COLUMN IF NOT EXISTS provider_name text NOT NULL DEFAULT '';
ALTER TABLE dispatch_offers ADD COLUMN IF NOT EXISTS provider_id bigint REFERENCES providers(id);
ALTER TABLE dispatch_offers ADD COLUMN IF NOT EXISTS provider_kind text CHECK(provider_kind IN ('solo','team','company'));
ALTER TABLE dispatch_offers ADD COLUMN IF NOT EXISTS provider_name text NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS providers_identity_kind_idx ON providers(id,kind);
CREATE UNIQUE INDEX IF NOT EXISTS providers_identity_org_idx ON providers(id,organization_id);
CREATE TABLE IF NOT EXISTS provider_consents (
 provider_id bigint NOT NULL,
 organization_id bigint NOT NULL,
 executor_id bigint NOT NULL,
 enabled boolean NOT NULL DEFAULT true,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(provider_id,executor_id),
 FOREIGN KEY(provider_id,organization_id) REFERENCES providers(id,organization_id),
 FOREIGN KEY(organization_id,executor_id) REFERENCES organization_members(organization_id,account_id)
);
CREATE INDEX IF NOT EXISTS provider_consents_executor_idx ON provider_consents(executor_id,provider_id) WHERE enabled;
CREATE INDEX IF NOT EXISTS provider_consents_org_idx ON provider_consents(organization_id,executor_id) WHERE enabled;
CREATE INDEX IF NOT EXISTS orders_provider_page_idx ON orders(provider_id,id DESC) WHERE provider_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS orders_provider_open_idx ON orders(provider_id,executor_id) WHERE status IN ('offered','accepted','on_the_way','arrived','in_progress','awaiting_confirmation');

-- Membership alone never authorizes assignment on behalf of an organization.
-- The same executor_id may appear under several providers; it is still one resource.
CREATE OR REPLACE VIEW eligible_provider_members AS
 SELECT p.id AS provider_id,p.kind,p.public_name,p.organization_id,p.team_id,p.status,p.solo_master_id AS executor_id
 FROM providers p JOIN accounts a ON a.id=p.solo_master_id
 WHERE p.kind='solo' AND p.status<>'archived' AND a.role='executor' AND a.approved AND a.email_verified
 UNION ALL
 SELECT p.id,p.kind,p.public_name,p.organization_id,p.team_id,p.status,c.executor_id
 FROM provider_consents c JOIN providers p ON p.id=c.provider_id AND p.organization_id=c.organization_id
 JOIN organizations o ON o.id=p.organization_id AND o.status='active'
 JOIN organization_members m ON m.organization_id=c.organization_id AND m.account_id=c.executor_id AND m.status='active'
 JOIN accounts a ON a.id=c.executor_id AND a.role='executor' AND a.approved AND a.email_verified
 WHERE c.enabled AND p.kind IN ('company','team') AND p.status<>'archived'
 AND (p.kind='company' OR EXISTS(
  SELECT 1 FROM teams t JOIN team_members tm ON tm.team_id=t.id AND tm.organization_id=t.organization_id
  WHERE t.id=p.team_id AND t.organization_id=p.organization_id AND t.status='active'
  AND tm.master_id=c.executor_id AND tm.status='active'));

-- Historical V20 offers were individual engagements; do not reinterpret
-- them as company work. Old preview payloads lack provider identity.
UPDATE orders o SET provider_id=p.id,provider_kind=p.kind,provider_name=p.public_name FROM providers p
 WHERE o.executor_id=p.solo_master_id AND p.kind='solo' AND o.provider_id IS NULL AND o.status<>'created';
UPDATE dispatch_offers d SET provider_id=p.id,provider_kind=p.kind,provider_name=p.public_name FROM providers p
 WHERE d.executor_id=p.solo_master_id AND p.kind='solo' AND d.provider_id IS NULL;
UPDATE dispatch_plans SET expires_at=LEAST(expires_at,now()) WHERE applied_at IS NULL;
DO $$
BEGIN
 IF NOT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='orders'::regclass AND conname='orders_provider_snapshot_check') THEN
  ALTER TABLE orders ADD CONSTRAINT orders_provider_snapshot_check CHECK(
   (provider_id IS NULL AND provider_kind IS NULL AND provider_name='') OR
   (provider_id IS NOT NULL AND provider_kind IS NOT NULL AND length(trim(provider_name)) BETWEEN 1 AND 120 AND status<>'created'));
  ALTER TABLE orders ADD CONSTRAINT orders_provider_kind_fk FOREIGN KEY(provider_id,provider_kind) REFERENCES providers(id,kind);
 END IF;
 IF NOT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='dispatch_offers'::regclass AND conname='offers_provider_snapshot_check') THEN
  ALTER TABLE dispatch_offers ADD CONSTRAINT offers_provider_snapshot_check CHECK(
   (provider_id IS NULL AND provider_kind IS NULL AND provider_name='') OR
   (provider_id IS NOT NULL AND provider_kind IS NOT NULL AND length(trim(provider_name)) BETWEEN 1 AND 120));
  ALTER TABLE dispatch_offers ADD CONSTRAINT offers_provider_kind_fk FOREIGN KEY(provider_id,provider_kind) REFERENCES providers(id,kind);
 END IF;
END $$;
`)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
