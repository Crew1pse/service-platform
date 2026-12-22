package main

import "testing"

func TestDatabasePoolBudget(t *testing.T) {
	for _, tc := range []struct {
		name, dsn, max string
		want           int32
	}{
		{"default", "postgres://user:password@db/platform", "", 16},
		{"two", "postgres://user:password@db/platform", "2", 2},
		{"upper", "postgres://user:password@db/platform", "128", 128},
		{"explicit-wins", "postgres://user:password@db/platform?pool_max_conns=90", "8", 8},
		{"one", "postgres://user:password@db/platform", "1", 0},
		{"large", "postgres://user:password@db/platform", "129", 0},
		{"invalid", "postgres://user:password@db/platform", "oops", 0},
		{"bad-min", "postgres://user:password@db/platform?pool_min_conns=9", "8", 0},
		{"bad-url", "postgres://%invalid", "8", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := readDatabasePool(func(k string) string {
				switch k {
				case "DATABASE_URL":
					return tc.dsn
				case "DB_POOL_MAX_CONNS":
					return tc.max
				}
				return ""
			})
			if tc.want == 0 {
				if err == nil {
					t.Fatal("unsafe config accepted")
				}
				return
			}
			if err != nil || cfg.MaxConns != tc.want {
				t.Fatalf("pool: %v %v", cfg, err)
			}
		})
	}
}
