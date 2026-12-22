package main

import "testing"

func TestTransitions(t *testing.T) {
	client, executor := int64(1), int64(2)
	for _, tc := range []struct {
		a         account
		old, next string
		want      bool
	}{{account{ID: 1, Role: "client"}, "awaiting_confirmation", "completed", true}, {account{ID: 3, Role: "client"}, "awaiting_confirmation", "completed", false}, {account{ID: 2, Role: "executor"}, "offered", "accepted", true}, {account{ID: 2, Role: "executor"}, "accepted", "completed", false}, {account{Role: "admin"}, "created", "offered", true}} {
		if got := canTransition(tc.a, &client, &executor, tc.old, tc.next); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

// Exhaust the status pairs for each owner/outsider role. This protects the
// whitelist from accidental expansion when additional states are introduced.
func TestTransitionMatrix(t *testing.T) {
	client, executor := int64(11), int64(22)
	states := []string{"created", "offered", "accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation", "completed", "cancelled", "", "unknown"}
	for _, tc := range []struct {
		a       account
		allowed map[string]bool
	}{
		{account{ID: client, Role: "client"}, map[string]bool{"awaiting_confirmation/completed": true, "created/cancelled": true, "offered/cancelled": true}},
		{account{ID: executor, Role: "executor"}, map[string]bool{"offered/created": true, "offered/accepted": true, "accepted/on_the_way": true, "on_the_way/arrived": true, "arrived/in_progress": true, "in_progress/awaiting_confirmation": true}},
		{account{Role: "admin"}, map[string]bool{"offered/created": true, "created/offered": true, "created/cancelled": true, "offered/cancelled": true, "accepted/cancelled": true}},
		{account{ID: 33, Role: "client"}, nil},
		{account{ID: 33, Role: "executor"}, nil},
		{account{ID: client, Role: "unknown"}, nil},
	} {
		for _, old := range states {
			for _, next := range states {
				if got := canTransition(tc.a, &client, &executor, old, next); got != tc.allowed[old+"/"+next] {
					t.Errorf("role %s id %d: %s -> %s: got %v", tc.a.Role, tc.a.ID, old, next, got)
				}
			}
		}
	}
	if canTransition(account{ID: executor, Role: "executor"}, &client, nil, "offered", "accepted") {
		t.Fatal("unassigned executor accepted")
	}
}
