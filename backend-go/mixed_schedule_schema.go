package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Physical workers are shared resources. Both dispatchers read this calendar;
// assignmentLock serializes validation and writes across the two job types.
// The view deliberately excludes jobs waiting only for customer confirmation.
func migrateMixedSchedule(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
ALTER TABLE crew_attempts ADD COLUMN IF NOT EXISTS started_at timestamptz;
CREATE INDEX IF NOT EXISTS crew_worker_calendar_idx ON crew_slots(worker_id,attempt_id)
 WHERE released_at IS NULL;
CREATE INDEX IF NOT EXISTS orders_worker_calendar_idx ON orders(executor_id,planned_start,id)
 WHERE status IN ('offered','accepted','on_the_way','arrived','in_progress');
CREATE OR REPLACE VIEW worker_reservations AS
 SELECT 'order'::text AS source,o.id AS reference_id,o.id AS job_id,o.executor_id AS worker_id,
 o.title,o.status,o.planned_start,o.duration_minutes,o.location,o.window_end,
 (SELECT max(e.created_at) FROM order_events e WHERE e.order_id=o.id AND e.status='in_progress') AS started_at,
 o.estimated_finish_at,o.offer_expires_at
 FROM orders o
 WHERE o.executor_id IS NOT NULL AND o.status IN ('offered','accepted','on_the_way','arrived','in_progress')
 UNION ALL
 SELECT 'crew'::text,ca.id,r.id,cs.worker_id,'Сложный заказ'::text,
 CASE WHEN ca.status='confirmed' AND cs.status='arrived' THEN 'arrived'
      WHEN ca.status='confirmed' THEN 'accepted' ELSE ca.status END,
 ca.planned_start,r.duration_minutes,r.location,r.window_end,ca.started_at,NULL::timestamptz,
 CASE WHEN ca.status='offered' THEN ca.expires_at END
 FROM crew_slots cs JOIN crew_attempts ca ON ca.id=cs.attempt_id
 JOIN crew_requests r ON r.id=ca.request_id
 WHERE cs.released_at IS NULL AND ca.status IN ('offered','confirmed','in_progress');
-- Previous releases allowed only one crew for an entire engagement.
-- The shared route checks now protect the planned interval instead.
DROP INDEX IF EXISTS crew_worker_busy_idx;
-- Plans built under the old availability policy must be recomputed.
UPDATE dispatch_plans SET expires_at=LEAST(expires_at,now()) WHERE applied_at IS NULL;
`)
	return err
}
