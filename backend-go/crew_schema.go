package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Crew requests are operational bookings. They are intentionally separate
// from paid individual orders until organization settlement is supported.
func migrateCrew(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS crew_requests (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 client_id bigint NOT NULL REFERENCES accounts(id),
 skill text NOT NULL CHECK(skill IN ('general','plumbing','electrical','cleaning')),
 description text NOT NULL CHECK(length(trim(description)) BETWEEN 1 AND 1500),
 address text NOT NULL CHECK(length(trim(address)) BETWEEN 1 AND 500),
 location geography(Point,4326) NOT NULL,
 window_start timestamptz NOT NULL,
 window_end timestamptz NOT NULL,
 duration_minutes integer NOT NULL CHECK(duration_minutes BETWEEN 15 AND 480),
 crew_size integer NOT NULL CHECK(crew_size BETWEEN 2 AND 4),
 provider_kind text NOT NULL CHECK(provider_kind IN ('team','company')),
 status text NOT NULL DEFAULT 'requested' CHECK(status IN ('requested','offered','confirmed','in_progress','awaiting_confirmation','completed','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK(window_end >= window_start + duration_minutes * interval '1 minute')
);
CREATE INDEX IF NOT EXISTS crew_requests_client_idx ON crew_requests(client_id,id DESC);
CREATE INDEX IF NOT EXISTS crew_requests_status_idx ON crew_requests(status,id DESC);
CREATE TABLE IF NOT EXISTS crew_attempts (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 request_id bigint NOT NULL REFERENCES crew_requests(id),
 provider_id bigint NOT NULL REFERENCES providers(id),
 provider_name text NOT NULL,
 planned_start timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 resolution_note text NOT NULL DEFAULT '' CHECK(length(resolution_note)<=500),
 status text NOT NULL CHECK(status IN ('offered','confirmed','in_progress','awaiting_confirmation','completed','released','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS crew_attempts_request_idx ON crew_attempts(request_id,id DESC);
CREATE INDEX IF NOT EXISTS crew_attempts_expiry_idx ON crew_attempts(expires_at) WHERE status='offered';
CREATE UNIQUE INDEX IF NOT EXISTS crew_attempt_active_idx ON crew_attempts(request_id) WHERE status IN ('offered','confirmed','in_progress','awaiting_confirmation');
CREATE TABLE IF NOT EXISTS crew_slots (
 attempt_id bigint NOT NULL REFERENCES crew_attempts(id),
 worker_id bigint NOT NULL REFERENCES accounts(id),
 worker_name text NOT NULL,
 position integer NOT NULL CHECK(position BETWEEN 1 AND 4),
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','accepted','declined','arrived','done')),
 released_at timestamptz,
 PRIMARY KEY(attempt_id,worker_id), UNIQUE(attempt_id,position)
);
-- One physical master, regardless of provider affiliation. The current policy
-- reserves the worker for the entire active group engagement (not just a slot).
CREATE UNIQUE INDEX IF NOT EXISTS crew_worker_busy_idx ON crew_slots(worker_id) WHERE released_at IS NULL;
CREATE INDEX IF NOT EXISTS crew_worker_history_idx ON crew_slots(worker_id,attempt_id DESC);
`)
	return err
}
