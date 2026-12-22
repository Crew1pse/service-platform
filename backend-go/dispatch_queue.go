package main

import (
	"context"
	"errors"
	"log"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A geohash is a queue partition, not a service area. The spatial candidate
// search still crosses cell boundaries when the location and time fit.
const dispatchQueueLease = 45 * time.Second

const readyOrders = `status='created' AND auto_match AND location IS NOT NULL
 AND window_end>now()+duration_minutes*interval '1 minute'
 AND match_due_at<=now() AND (match_lease_until IS NULL OR match_lease_until<=now())
 AND (SELECT count(*) FROM dispatch_offers d WHERE d.order_id=orders.id)<5`

type dispatchClaim struct {
	Token, Region string
	IDs           []int64
}

func queueRegion() string { return os.Getenv("MATCH_QUEUE_REGION") }

func validQueueRegion(region string) bool {
	if region == "" {
		return true
	}
	if len(region) != 3 {
		return false
	}
	const alphabet = "0123456789bcdefghjkmnpqrstuvwxyz"
	for _, r := range region {
		if !slices.Contains([]rune(alphabet), r) {
			return false
		}
	}
	return true
}

// Locks are held only while claiming. No HTTP request or optimizer call runs
// inside this transaction. A crashed process leaves a bounded database lease.
func claimDispatchBatch(ctx context.Context, db *pgxpool.Pool) (dispatchClaim, error) {
	var claim dispatchClaim
	token, err := randomToken()
	if err != nil {
		return claim, err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return claim, err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `SELECT ST_GeoHash(location::geometry,3) FROM orders WHERE `+readyOrders+
		` AND ($1='' OR ST_GeoHash(location::geometry,3)=$1)
 ORDER BY match_due_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`, queueRegion()).Scan(&claim.Region)
	if errors.Is(err, pgx.ErrNoRows) {
		return dispatchClaim{}, nil
	}
	if err != nil {
		return dispatchClaim{}, err
	}
	rows, err := tx.Query(ctx, `WITH due AS (
 SELECT id FROM orders WHERE `+readyOrders+` AND ST_GeoHash(location::geometry,3)=$1
 ORDER BY match_due_at,id LIMIT 25 FOR UPDATE SKIP LOCKED
) UPDATE orders o SET match_lease_token=$2,match_lease_until=now()+$3::integer*interval '1 second',
 match_due_at=now()+$3::integer*interval '1 second',last_match_attempt=now(),
 match_search_count=LEAST(match_search_count+1,10)
 FROM due WHERE o.id=due.id RETURNING o.id`, claim.Region, token, int(dispatchQueueLease.Seconds()))
	if err != nil {
		return dispatchClaim{}, err
	}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return dispatchClaim{}, err
		}
		claim.IDs = append(claim.IDs, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return dispatchClaim{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return dispatchClaim{}, err
	}
	claim.Token = token
	return claim, nil
}

// A stale owner cannot clear a new owner's lease. Skipping busy rows lets
// other dispatch transactions finish; any skipped lease expires by itself.
func releaseDispatchClaim(ctx context.Context, db *pgxpool.Pool, claim dispatchClaim) error {
	_, err := db.Exec(ctx, `WITH owned AS (
 SELECT id FROM orders WHERE match_lease_token=$1 AND id=ANY($2::bigint[])
 FOR UPDATE SKIP LOCKED
 ) UPDATE orders o SET match_lease_token=NULL,match_lease_until=NULL,
 match_due_at=clock_timestamp()+LEAST(120,15*(1<<LEAST(GREATEST(match_search_count-1,0),3)))*interval '1 second'
 FROM owned WHERE o.id=owned.id AND o.match_lease_token=$1`, claim.Token, claim.IDs)
	return err
}

func ownsDispatchClaim(ctx context.Context, tx pgx.Tx, orderID int64, token string) (bool, error) {
	var allowed bool
	err := tx.QueryRow(ctx, `SELECT auto_match AND match_lease_token IS NOT DISTINCT FROM $2::text
 AND COALESCE(match_lease_until>clock_timestamp(),false)
 AND (SELECT count(*) FROM dispatch_offers WHERE order_id=$1)<5
 FROM orders WHERE id=$1`, orderID, token).Scan(&allowed)
	return token != "" && allowed, err
}

// One stale worker must not roll back assignments for unrelated workers.
// Per-worker transactions retain the shared global gate from V26.
func commitClaimedPlan(ctx context.Context, db *pgxpool.Pool, claim dispatchClaim, items []assignment) (int, error) {
	sortAssignments(items)
	total := 0
	var lastErr error
	for len(items) > 0 && ctx.Err() == nil {
		end := 1
		for end < len(items) && items[end].ExecutorID == items[0].ExecutorID {
			end++
		}
		group := items[:end]
		items = items[end:]
		err := func() error {
			tx, err := db.Begin(ctx)
			if err != nil {
				return err
			}
			defer tx.Rollback(ctx)
			if err = lockSingleWorker(ctx, tx, group[0].ExecutorID); err != nil {
				return err
			}
			if err = applyAssignments(ctx, tx, group, "auto", claim.Token); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}()
		if err != nil {
			lastErr = err
			continue
		}
		total += len(group)
	}
	if ctx.Err() != nil {
		return total, ctx.Err()
	}
	return total, lastErr
}

func runDispatchBatch(ctx context.Context, db *pgxpool.Pool, metrics *operationMetrics) {
	claim, err := claimDispatchBatch(ctx, db)
	if err != nil {
		metrics.dispatchErrors.Add(1)
		log.Printf("dispatch claim: %v", err)
		return
	}
	if len(claim.IDs) == 0 {
		return
	}
	metrics.dispatchBatches.Add(1)
	metrics.dispatchClaimed.Add(uint64(len(claim.IDs)))
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := releaseDispatchClaim(cleanup, db, claim); err != nil {
			log.Printf("dispatch lease release: %v", err)
		}
	}()
	plan, err := buildDispatchPlan(ctx, db, &claim)
	if err == nil && len(plan.Assignments) > 0 {
		var committed int
		committed, err = commitClaimedPlan(ctx, db, claim, plan.Assignments)
		metrics.dispatchOffered.Add(uint64(committed))
	}
	if err != nil {
		metrics.dispatchErrors.Add(1)
		log.Printf("dispatch batch %s: %v", claim.Region, err)
	}
}
