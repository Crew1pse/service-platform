package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

func migrateForecast(ctx context.Context, db *pgxpool.Pool) error {
	// Partial index avoids scanning open/cancelled orders for each estimate.
	// Existing financial and event data remain unchanged.
	_, err := db.Exec(ctx, `
CREATE INDEX IF NOT EXISTS orders_forecast_history_idx
 ON orders(service_id,completed_at DESC,id DESC) WHERE status='completed' AND client_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS orders_demand_created_idx ON orders(created_at);
CREATE INDEX IF NOT EXISTS crew_demand_created_idx ON crew_requests(created_at);
`)
	return err
}
