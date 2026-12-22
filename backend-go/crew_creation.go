package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This ledger is deliberately separate from ordinary orders. A crew request
// and its price snapshot commit in the same transaction as the key.
func migrateCrewCreation(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE UNIQUE INDEX IF NOT EXISTS crew_requests_client_id_unique ON crew_requests(client_id,id);
CREATE TABLE IF NOT EXISTS crew_creation_requests (
 client_id bigint NOT NULL REFERENCES accounts(id),
 request_key text NOT NULL CHECK(length(request_key) BETWEEN 16 AND 80),
 payload_hash text NOT NULL CHECK(length(payload_hash)=64),
 request_id bigint UNIQUE,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(client_id,request_key),
 FOREIGN KEY(client_id,request_id) REFERENCES crew_requests(client_id,id)
);
`)
	return err
}

type createCrewRequest struct {
	RequestKey     string    `json:"request_key"`
	Skill          string    `json:"skill"`
	Description    string    `json:"description"`
	Address        string    `json:"address"`
	Latitude       *float64  `json:"latitude"`
	Longitude      *float64  `json:"longitude"`
	WindowStart    time.Time `json:"window_start"`
	WindowEnd      time.Time `json:"window_end"`
	Duration       int       `json:"duration_minutes"`
	Size           int       `json:"crew_size"`
	ProviderKind   string    `json:"provider_kind"`
	RequiredSkills []string  `json:"required_skills"`
	AutoMatch      bool      `json:"auto_match"`
	ServiceIDs     []int64   `json:"service_ids"`
	QuoteRevision  string    `json:"quote_revision"`
	QuotePrice     *int64    `json:"quote_price_minor"`
}

func normalizeCrewCreation(in createCrewRequest) createCrewRequest {
	in.Description = strings.TrimSpace(in.Description)
	in.Address = strings.TrimSpace(in.Address)
	in.WindowStart = in.WindowStart.UTC()
	in.WindowEnd = in.WindowEnd.UTC()
	if in.RequiredSkills == nil && in.Size >= 2 && in.Size <= 4 {
		in.RequiredSkills = make([]string, in.Size)
		for i := range in.RequiredSkills {
			in.RequiredSkills[i] = in.Skill
		}
	}
	if in.Skill == "" && len(in.RequiredSkills) > 0 {
		in.Skill = in.RequiredSkills[0]
	}
	// Normalize IEEE negative zero so equivalent locations hash the same.
	if in.Latitude != nil && *in.Latitude == 0 {
		zero := 0.0
		in.Latitude = &zero
	}
	if in.Longitude != nil && *in.Longitude == 0 {
		zero := 0.0
		in.Longitude = &zero
	}
	return in
}

func crewCreationFingerprint(in createCrewRequest) (string, error) {
	in = normalizeCrewCreation(in)
	in.RequestKey = ""
	raw, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return digest(string(raw)), nil
}

// A conflicting insert waits for the winner. If it rolled back, this call
// acquires the key. If it committed, return the original request, even if the
// quote, appointment window or request status has changed since creation.
func reserveCrewCreation(ctx context.Context, tx pgx.Tx, clientID int64, in createCrewRequest) (*int64, error) {
	hash, err := crewCreationFingerprint(in)
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO crew_creation_requests(client_id,request_key,payload_hash)
 VALUES($1,$2,$3) ON CONFLICT(client_id,request_key) DO NOTHING`, clientID, in.RequestKey, hash)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 1 {
		return nil, nil
	}
	var previous string
	var id *int64
	err = tx.QueryRow(ctx, `SELECT payload_hash,request_id FROM crew_creation_requests
 WHERE client_id=$1 AND request_key=$2`, clientID, in.RequestKey).Scan(&previous, &id)
	if err != nil {
		return nil, err
	}
	if previous != hash {
		return nil, errKeyConflict
	}
	if id == nil {
		return nil, errors.New("incomplete crew creation request")
	}
	return id, nil
}
