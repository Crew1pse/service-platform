package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Legacy V18 schema, preserved for safe import by migration 015.
func migrateTeams(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS work_teams(
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 owner_id bigint NOT NULL UNIQUE REFERENCES accounts(id),
 name text NOT NULL CHECK(length(trim(name)) BETWEEN 1 AND 120),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS work_team_members(
 executor_id bigint PRIMARY KEY REFERENCES accounts(id),
 team_id bigint NOT NULL REFERENCES work_teams(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS team_members_team_idx ON work_team_members(team_id);
CREATE TABLE IF NOT EXISTS work_team_invites(
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 team_id bigint NOT NULL REFERENCES work_teams(id) ON DELETE CASCADE,
 executor_id bigint NOT NULL REFERENCES accounts(id),
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','accepted','rejected')),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(team_id,executor_id)
);
CREATE INDEX IF NOT EXISTS team_invites_executor_idx ON work_team_invites(executor_id,status);
`)
	return err
}
