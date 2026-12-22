package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Real SQL regression with isolated temporary relations. Duplicate provider
// membership must not multiply people; another provider's work must count
// towards physical availability but never towards the organization's own jobs.
func TestOrganizationWorkloadAggregation(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	_, err = tx.Exec(ctx, `
CREATE TEMP TABLE eligible_provider_members(executor_id bigint, organization_id bigint, status text);
CREATE TEMP TABLE accounts(id bigint, online boolean, location text, location_updated_at timestamptz);
CREATE TEMP TABLE work_shifts(executor_id bigint, starts_at timestamptz, ends_at timestamptz);
CREATE TEMP TABLE worker_reservations(source text,reference_id bigint,job_id bigint,worker_id bigint,status text,planned_start timestamptz,duration_minutes int);
CREATE TEMP TABLE orders(id bigint,provider_id bigint);
CREATE TEMP TABLE crew_attempts(id bigint,provider_id bigint);
CREATE TEMP TABLE providers(id bigint,organization_id bigint);
INSERT INTO eligible_provider_members VALUES (1,10,'active'),(1,10,'active'),(2,10,'active'),(3,10,'active'),(4,10,'archived'),(4,20,'active');
INSERT INTO accounts VALUES (1,true,'x','2026-12-21 11:50Z'),(2,false,'x','2026-12-21 11:50Z'),(3,true,'x','2026-12-21 10:00Z'),(4,true,'x','2026-12-21 11:50Z');
INSERT INTO work_shifts VALUES (1,'2026-12-21 10:00Z','2026-12-21 18:00Z'),(2,'2026-12-21 10:00Z','2026-12-21 18:00Z'),(3,'2026-12-21 10:00Z','2026-12-21 18:00Z');
INSERT INTO providers VALUES (100,10),(200,20);
INSERT INTO orders VALUES (11,100),(12,200),(13,100);
INSERT INTO crew_attempts VALUES (21,100);
INSERT INTO worker_reservations VALUES
 ('order',11,11,1,'accepted','2026-12-21 12:30Z',30),
 ('order',12,12,2,'in_progress','2026-12-21 12:00Z',60),
 ('order',13,13,1,'accepted','2026-12-22 13:00Z',30),
 ('crew',21,31,1,'accepted','2026-12-21 14:00Z',30),
 ('crew',21,31,3,'arrived','2026-12-21 14:00Z',30);
`)
	if err != nil {
		t.Fatal(err)
	}
	check := func(org int64, want [7]int64) {
		t.Helper()
		var got [7]int64
		err := tx.QueryRow(ctx, organizationWorkloadSQL, org, now).Scan(&got[0], &got[1], &got[2], &got[3], &got[4], &got[5], &got[6])
		if err != nil || got != want {
			t.Fatalf("org %d got %v want %v error=%v", org, got, want, err)
		}
	}
	// 3 unique active workers; 1 ready; all booked; 2 engaged; 2 own
	// ordinary jobs (one beyond window), 1 distinct crew, 90 person-minutes.
	check(10, [7]int64{3, 1, 3, 2, 2, 1, 90})
	// Org 20 has an own booking for a worker not currently in its roster.
	check(20, [7]int64{1, 0, 0, 0, 1, 0, 60})
	check(999, [7]int64{})
}
