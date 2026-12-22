package main

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
)

func migrateDispatchQueue(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
ALTER TABLE orders ADD COLUMN IF NOT EXISTS match_due_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE orders ADD COLUMN IF NOT EXISTS match_lease_token text;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS match_lease_until timestamptz;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS match_search_count integer NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS orders_auto_due_idx ON orders(match_due_at,id)
 WHERE status='created' AND auto_match AND location IS NOT NULL;
CREATE INDEX IF NOT EXISTS orders_auto_region_idx ON orders(ST_GeoHash(location::geometry,3),match_due_at,id)
 WHERE status='created' AND auto_match AND location IS NOT NULL;
CREATE INDEX IF NOT EXISTS crew_auto_region_idx ON crew_requests(ST_GeoHash(location::geometry,3),next_match_at,id)
 WHERE status='requested' AND auto_match;
CREATE OR REPLACE FUNCTION reset_dispatch_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status IS DISTINCT FROM OLD.status OR NEW.auto_match IS DISTINCT FROM OLD.auto_match THEN
  NEW.match_lease_token=NULL;
  NEW.match_lease_until=NULL;
  IF NEW.status='created' THEN
   NEW.match_due_at=clock_timestamp();
   NEW.match_search_count=0;
  END IF;
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS orders_reset_dispatch_lease ON orders;
CREATE TRIGGER orders_reset_dispatch_lease BEFORE UPDATE OF status,auto_match ON orders
 FOR EACH ROW EXECUTE FUNCTION reset_dispatch_lease();
`)
	return err
}
