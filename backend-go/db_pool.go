package main

import (
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Each API replica has its own pool plus one dedicated LISTEN connection.
// A fixed explicit budget avoids multiplying a CPU-derived default by
// the number of replicas. Minimum two: startup holds a migration lock
// connection while running migrations through the pool.
func readDatabasePool(get func(string) string) (*pgxpool.Config, error) {
	max := 16
	if raw := get("DB_POOL_MAX_CONNS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 2 || n > 128 {
			return nil, fmt.Errorf("DB_POOL_MAX_CONNS must be between 2 and 128")
		}
		max = n
	}
	cfg, err := pgxpool.ParseConfig(get("DATABASE_URL"))
	if err != nil {
		return nil, fmt.Errorf("invalid DATABASE_URL or pool configuration")
	}
	if cfg.MinConns > int32(max) {
		return nil, fmt.Errorf("pool_min_conns must not exceed DB_POOL_MAX_CONNS")
	}
	cfg.MaxConns = int32(max)
	return cfg, nil
}
