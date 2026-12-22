package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

func migrateInteraction(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS order_creation_requests (
 client_id bigint NOT NULL REFERENCES accounts(id),
 request_key text NOT NULL CHECK(length(request_key) BETWEEN 16 AND 80),
 payload_hash text NOT NULL CHECK(length(payload_hash)=64),
 order_id bigint UNIQUE REFERENCES orders(id),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(client_id,request_key)
);
CREATE TABLE IF NOT EXISTS order_chat_messages (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 order_id bigint NOT NULL REFERENCES orders(id),
 executor_id bigint NOT NULL REFERENCES accounts(id),
 sender_id bigint NOT NULL REFERENCES accounts(id),
 request_key text NOT NULL CHECK(length(request_key) BETWEEN 16 AND 80),
 body text NOT NULL CHECK(length(trim(body)) BETWEEN 1 AND 2000),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(order_id,sender_id,request_key)
);
CREATE INDEX IF NOT EXISTS order_chat_thread_idx ON order_chat_messages(order_id,executor_id,id);
CREATE INDEX IF NOT EXISTS order_chat_rate_idx ON order_chat_messages(order_id,sender_id,created_at);
`)
	return err
}
