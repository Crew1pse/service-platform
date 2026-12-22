package main

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRegionAndTrafficConfiguration(t *testing.T) {
	for _, region := range []string{"", "u0y", "000", "zzz"} {
		if !validQueueRegion(region) {
			t.Fatalf("invalid %q", region)
		}
	}
	for _, region := range []string{"U0Y", "abc", "zz", "u0y1", "_12"} {
		if validQueueRegion(region) {
			t.Fatalf("accepted %q", region)
		}
	}
	limits, err := readTrafficLimits(func(key string) string {
		if key == "API_WRITE_LIMIT" {
			return "25"
		}
		return ""
	})
	if err != nil || limits.Writes != 25 || limits.Concurrent != 128 {
		t.Fatalf("limits %+v %v", limits, err)
	}
	if _, err = readTrafficLimits(func(key string) string {
		if key == "API_CONCURRENCY" {
			return "0"
		}
		return ""
	}); err == nil {
		t.Fatal("zero concurrency")
	}
}

// Opt-in test, only on an empty disposable database. Run init.sql first.
func TestDispatchQueuePostgres(t *testing.T) {
	url := os.Getenv("PLATFORM_QUEUE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set PLATFORM_QUEUE_TEST_DATABASE_URL for a disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var database string
	if err = db.QueryRow(ctx, "SELECT current_database()").Scan(&database); err != nil || database != "platform_queue_test" {
		t.Fatal("refusing non-test database", database, err)
	}
	if err = upgradeDatabase(ctx, db, runtimeConfig{mode: "demo", demoPassword: "LocalDemo123!"}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM orders").Scan(&count); err != nil || count != 0 {
		t.Fatal("queue test needs empty orders")
	}
	t.Setenv("MATCH_QUEUE_REGION", "")
	_, err = db.Exec(ctx, `INSERT INTO orders(title,address,status,location,skill,window_start,window_end,duration_minutes,auto_match)
 SELECT 'queue test','synthetic','created',ST_SetSRID(ST_MakePoint(
 CASE WHEN n<=33 THEN 8.68 ELSE 37.6 END,CASE WHEN n<=33 THEN 50.11 ELSE 55.75 END),4326)::geography,
 'general',now()+interval '10 minutes',now()+interval '2 hours',15,true FROM generate_series(1,37) n`)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		claim dispatchClaim
		err   error
	}
	results := make(chan outcome, 3)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c, e := claimDispatchBatch(ctx, db); results <- outcome{c, e} }()
	}
	wg.Wait()
	close(results)
	claims := []dispatchClaim{}
	seen := map[int64]bool{}
	check := func(c dispatchClaim) {
		if len(c.IDs) == 0 {
			return
		}
		if len(c.IDs) > 25 || len(c.Region) != 3 {
			t.Fatalf("bad batch %+v", c)
		}
		for _, id := range c.IDs {
			if seen[id] {
				t.Fatalf("duplicate leased order %d", id)
			}
			seen[id] = true
			var region string
			if e := db.QueryRow(ctx, "SELECT ST_GeoHash(location::geometry,3) FROM orders WHERE id=$1", id).Scan(&region); e != nil || region != c.Region {
				t.Fatal(region, c.Region, e)
			}
		}
		claims = append(claims, c)
	}
	for res := range results {
		if res.err != nil {
			t.Fatal(res.err)
		}
		check(res.claim)
	}
	for len(seen) < 37 {
		c, e := claimDispatchBatch(ctx, db)
		if e != nil || len(c.IDs) == 0 {
			t.Fatal("unclaimed orders", len(seen), e)
		}
		check(c)
	}
	if len(claims) < 3 {
		t.Fatal("expected multiple local batches")
	}
	old := claims[0]
	id := old.IDs[0]
	if _, err = db.Exec(ctx, "UPDATE orders SET match_due_at=now()-interval '1 second',match_lease_until=now()-interval '1 second' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	fresh, err := claimDispatchBatch(ctx, db)
	if err != nil || len(fresh.IDs) != 1 || fresh.IDs[0] != id || fresh.Token == old.Token {
		t.Fatalf("lease recovery: %+v %v", fresh, err)
	}
	if err = releaseDispatchClaim(ctx, db, old); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldAllowed, err := ownsDispatchClaim(ctx, tx, id, old.Token)
	if err != nil || oldAllowed {
		t.Fatal("stale claim allowed", err)
	}
	freshAllowed, err := ownsDispatchClaim(ctx, tx, id, fresh.Token)
	if err != nil || !freshAllowed {
		t.Fatal("new claim removed", err)
	}
	_ = tx.Rollback(ctx)
	if err = releaseDispatchClaim(ctx, db, fresh); err != nil {
		t.Fatal(err)
	}
	var deferred bool
	if err = db.QueryRow(ctx, "SELECT match_lease_token IS NULL AND match_due_at>now() FROM orders WHERE id=$1", id).Scan(&deferred); err != nil || !deferred {
		t.Fatal("missing backoff", err)
	}
	for _, c := range claims[1:] {
		if err = releaseDispatchClaim(ctx, db, c); err != nil {
			t.Fatal(err)
		}
	}
	// Re-enabling a request clears the old delay and the old ownership.
	if _, err = db.Exec(ctx, "UPDATE orders SET auto_match=false WHERE id=$1; ", id); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "UPDATE orders SET auto_match=true WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MATCH_QUEUE_REGION", fresh.Region)
	again, err := claimDispatchBatch(ctx, db)
	if err != nil || len(again.IDs) != 1 || again.IDs[0] != id {
		t.Fatal("regional claim", again, err)
	}
}
