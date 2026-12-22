package main

import (
	"context"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Bound the automatic matching region using the existing geographic index.
// Manual dispatch still validates the actual time window and travel.
func matchRadiusMeters() int {
	if km, err := strconv.Atoi(os.Getenv("MATCH_RADIUS_KM")); err == nil && km >= 1 && km <= 200 {
		return km * 1000
	}
	return 50000
}

func migrateDispatchScale(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE INDEX IF NOT EXISTS accounts_worker_page_idx ON accounts(id)
 WHERE role='executor' AND email_verified AND approved;
CREATE INDEX IF NOT EXISTS accounts_online_geo_idx ON accounts USING gist(location)
 WHERE role='executor' AND email_verified AND approved AND online AND location IS NOT NULL;
CREATE INDEX IF NOT EXISTS order_events_started_idx ON order_events(order_id,created_at DESC)
 WHERE status='in_progress';
UPDATE dispatch_plans SET expires_at=LEAST(expires_at,now()) WHERE applied_at IS NULL;
`)
	return err
}
