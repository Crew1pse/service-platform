package main

import "testing"

func TestAccountBindingMatches(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		ok     bool
	}{
		{"legacy client", nil, true},
		{"authenticated account", []string{"27"}, true},
		{"other account", []string{"28"}, false},
		{"malformed", []string{"027"}, false},
		{"empty explicit binding", []string{""}, false},
		{"duplicate header", []string{"27", "27"}, false},
		{"combined header", []string{"27, 28"}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := accountBindingMatches(test.values, 27); got != test.ok {
				t.Fatalf("got %v, want %v", got, test.ok)
			}
		})
	}
}
