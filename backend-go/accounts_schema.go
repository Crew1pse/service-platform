package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Existing V7 accounts were provisioned by the operator. New signups set
// verification and approval explicitly instead of inheriting these defaults.
func migrateAccounts(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS email_verified boolean NOT NULL DEFAULT true;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS approved boolean NOT NULL DEFAULT true;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS phone text NOT NULL DEFAULT '';
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS created_at timestamptz NOT NULL DEFAULT now();
CREATE TABLE IF NOT EXISTS account_tokens (
    digest text PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    purpose text NOT NULL CHECK (purpose IN ('verify','reset')),
    expires_at timestamptz NOT NULL,
    used_at timestamptz
);
CREATE INDEX IF NOT EXISTS account_tokens_owner_idx ON account_tokens(account_id,purpose);
CREATE INDEX IF NOT EXISTS account_tokens_expiry_idx ON account_tokens(expires_at);
CREATE INDEX IF NOT EXISTS sessions_account_idx ON sessions(account_id);
CREATE TABLE IF NOT EXISTS account_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES accounts(id),
    actor_id bigint REFERENCES accounts(id),
    action text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
`)
	return err
}
