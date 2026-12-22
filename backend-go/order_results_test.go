package main

import (
	"strings"
	"testing"
	"time"
)

func TestOrderFilters(t *testing.T) {
	f, err := parseOrderFilters(func(key string) string {
		return map[string]string{"scope": "history", "status": "completed", "q": "a_%", "limit": "20", "offset": "40"}[key]
	})
	if err != nil || f.Offset != 40 {
		t.Fatalf("%+v %v", f, err)
	}
	where, args := f.predicate(account{Role: "client", ID: 42})
	if !strings.Contains(where, orderAccess) || !strings.Contains(where, "status IN") || strings.Contains(where, "a_%") || args[len(args)-1] != "a_%" {
		t.Fatalf("%s %v", where, args)
	}
	for _, p := range [][2]string{{"scope", "bad"}, {"limit", "101"}, {"offset", "-1"}, {"id", "0"}, {"skill", "bad"}, {"status", "bad"}, {"q", strings.Repeat("я", 161)}} {
		_, err := parseOrderFilters(func(key string) string {
			if key == p[0] {
				return p[1]
			}
			return ""
		})
		if err == nil {
			t.Errorf("accepted %v", p)
		}
	}
}
func TestRange(t *testing.T) {
	from, to, err := parseInterval("2026-01-02T00:00:00+03:00", "2026-01-03T00:00:00+03:00", 32*24*time.Hour)
	if err != nil || from.Hour() != 21 || to.Sub(from) != 24*time.Hour {
		t.Fatalf("%v %v %v", from, to, err)
	}
	if _, _, err = parseInterval("2026-01-02T00:00:00Z", "2026-01-01T00:00:00Z", 32*24*time.Hour); err == nil {
		t.Fatal("reversed range accepted")
	}
}
