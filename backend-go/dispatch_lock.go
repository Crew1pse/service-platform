package main

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Independent single-worker operations share the global dispatch gate.
// Crew and batch writers retain the exclusive gate, including expiration and
// shift changes. Within the shared gate use the same physical worker key for
// all brands. Lock acquisition order: gate, worker, then order row.
const dispatchSharedGate = "SELECT pg_advisory_xact_lock_shared(827341)"

func lockPhysicalWorker(ctx context.Context, tx pgx.Tx, workerID int64) error {
	if workerID <= 0 {
		return nil
	}
	// The global and migration keys are positive; account IDs are positive.
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::bigint)", -workerID)
	return err
}

func lockSingleWorker(ctx context.Context, tx pgx.Tx, workerID int64) error {
	if _, err := tx.Exec(ctx, dispatchSharedGate); err != nil {
		return err
	}
	return lockPhysicalWorker(ctx, tx, workerID)
}

func sameWorker(a, b *int64) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
