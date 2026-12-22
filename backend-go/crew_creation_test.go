package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func sampleCrewCreation() createCrewRequest {
	latitude, longitude, price := 50.11, 8.68, int64(20000)
	return createCrewRequest{
		RequestKey: "test-crew-request-key", Skill: "general", Description: "Work", Address: "Example street",
		Latitude: &latitude, Longitude: &longitude, WindowStart: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
		WindowEnd: time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC),
		Duration:  60, Size: 2, ProviderKind: "company", RequiredSkills: []string{"general", "general"},
		ServiceIDs: []int64{1, 1}, QuoteRevision: "revision", QuotePrice: &price,
	}
}

func TestCrewCreationFingerprint(t *testing.T) {
	original := sampleCrewCreation()
	hash, err := crewCreationFingerprint(original)
	if err != nil {
		t.Fatal(err)
	}
	same := sampleCrewCreation()
	same.RequestKey = "another-key-not-part-of-payload"
	same.Description = "  Work  "
	same.Address = " Example street "
	same.RequiredSkills = nil // legacy homogeneous request
	same.WindowStart = same.WindowStart.In(time.FixedZone("UTC+3", 3*3600))
	if got, err := crewCreationFingerprint(same); err != nil || got != hash {
		t.Fatalf("equivalent payload: %v %v", got, err)
	}
	for name, modify := range map[string]func(*createCrewRequest){
		"address":           func(r *createCrewRequest) { r.Address += " 2" },
		"ordered positions": func(r *createCrewRequest) { r.RequiredSkills = []string{"general", "plumbing"} },
		"ordered services":  func(r *createCrewRequest) { r.ServiceIDs = []int64{1, 2} },
		"price":             func(r *createCrewRequest) { p := *r.QuotePrice + 1; r.QuotePrice = &p },
		"revision":          func(r *createCrewRequest) { r.QuoteRevision += "changed" },
		"automatic":         func(r *createCrewRequest) { r.AutoMatch = true },
		"provider":          func(r *createCrewRequest) { r.ProviderKind = "team" },
		"window":            func(r *createCrewRequest) { r.WindowEnd = r.WindowEnd.Add(time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := sampleCrewCreation()
			modify(&changed)
			got, err := crewCreationFingerprint(changed)
			if err != nil || got == hash {
				t.Fatalf("changed payload not distinguished: %v %v", got, err)
			}
		})
	}
}

// Use a dedicated schema and temporary synthetic rows; never modify the
// existing platform tables. The migration and reservation SQL are real.
func TestCrewCreationLedger(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	schema := fmt.Sprintf("crew_creation_test_%d", time.Now().UnixNano())
	name := pgx.Identifier{schema}.Sanitize()
	if _, err := root.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := root.Exec(cleanup, "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, `
CREATE TABLE accounts(id bigint PRIMARY KEY);
CREATE TABLE crew_requests(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, client_id bigint NOT NULL REFERENCES accounts(id));
INSERT INTO accounts VALUES(1),(2);
`); err != nil {
		t.Fatal(err)
	}
	if err := migrateCrewCreation(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := migrateCrewCreation(ctx, db); err != nil {
		t.Fatalf("migration retry: %v", err)
	}

	create := func(client int64, in createCrewRequest) (id int64, err error) {
		tx, err := db.Begin(ctx)
		if err != nil {
			return 0, err
		}
		defer tx.Rollback(ctx)
		previous, err := reserveCrewCreation(ctx, tx, client, in)
		if err != nil {
			return 0, err
		}
		if previous != nil {
			id = *previous
		} else {
			if err := tx.QueryRow(ctx, "INSERT INTO crew_requests(client_id) VALUES($1) RETURNING id", client).Scan(&id); err != nil {
				return 0, err
			}
			if _, err := tx.Exec(ctx, "UPDATE crew_creation_requests SET request_id=$3 WHERE client_id=$1 AND request_key=$2", client, in.RequestKey, id); err != nil {
				return 0, err
			}
		}
		return id, tx.Commit(ctx)
	}
	in := sampleCrewCreation()
	type result struct {
		id  int64
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			id, err := create(1, in)
			results <- result{id, err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.id != b.id || a.id <= 0 {
		t.Fatalf("concurrent creation: %+v %+v", a, b)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM crew_requests WHERE client_id=1").Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one request: count=%d err=%v", count, err)
	}
	conflict := in
	conflict.Address += " different"
	if _, err := create(1, conflict); !errors.Is(err, errKeyConflict) {
		t.Fatalf("different payload: %v", err)
	}
	other, err := create(2, in)
	if err != nil || other == a.id {
		t.Fatalf("account isolation: id=%d err=%v", other, err)
	}
	rollback := in
	rollback.RequestKey = "rollback-crew-key"
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := reserveCrewCreation(ctx, tx, 1, rollback); err != nil || id != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("reserve: %v %v", id, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if id, err := create(1, rollback); err != nil || id == a.id {
		t.Fatalf("key after rollback: %v %v", id, err)
	}
	// The DB itself rejects an attempt to attach another client's request.
	if _, err := db.Exec(ctx, "INSERT INTO crew_creation_requests(client_id,request_key,payload_hash,request_id) VALUES(1,'foreign-key-probe',repeat('a',64),$1)", other); err == nil {
		t.Fatal("foreign account request was accepted")
	}
}
