package main

import (
	"testing"
	"time"
)

func TestServiceTime(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	order := dispatchOrder{ID: 1, Skill: "plumbing", HasLocation: true, WindowStart: now.Add(30 * time.Minute), WindowEnd: now.Add(2 * time.Hour), Duration: 60}
	worker := dispatchWorker{ID: 2, Skill: "plumbing", Online: true, ShiftStart: now.Add(-time.Hour), ShiftEnd: now.Add(3 * time.Hour)}
	cases := []struct {
		name  string
		alter func(*dispatchOrder, *dispatchWorker)
		eta   int
		want  bool
	}{
		{"waiting_for_window", func(*dispatchOrder, *dispatchWorker) {}, 10, true},
		{"wrong_skill", func(_ *dispatchOrder, w *dispatchWorker) { w.Skill = "cleaning" }, 10, false},
		{"offline", func(_ *dispatchOrder, w *dispatchWorker) { w.Online = false }, 10, false},
		{"future_shift", func(_ *dispatchOrder, w *dispatchWorker) { w.ShiftStart = now.Add(time.Minute) }, 10, false},
		{"shift_ends_early", func(_ *dispatchOrder, w *dispatchWorker) { w.ShiftEnd = now.Add(80 * time.Minute) }, 10, false},
		{"window_too_short", func(o *dispatchOrder, _ *dispatchWorker) { o.WindowEnd = now.Add(time.Hour) }, 10, false},
		{"late_arrival", func(*dispatchOrder, *dispatchWorker) {}, 61, false},
		{"missing_location", func(o *dispatchOrder, _ *dispatchWorker) { o.HasLocation = false }, 10, false},
		{"exact_boundary", func(*dispatchOrder, *dispatchWorker) {}, 60, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, w := order, worker
			tc.alter(&o, &w)
			start, ok := serviceTime(now, o, w, tc.eta)
			if ok != tc.want {
				t.Fatalf("got %v want %v", ok, tc.want)
			}
			if tc.name == "waiting_for_window" && !start.Equal(order.WindowStart) {
				t.Fatal("did not respect window start")
			}
		})
	}
}

func TestDeclineOnlyAssignedExecutor(t *testing.T) {
	id := int64(10)
	if !canTransition(account{ID: id, Role: "executor"}, nil, &id, "offered", "created") {
		t.Fatal("assigned executor must be allowed to decline")
	}
	if canTransition(account{ID: 11, Role: "executor"}, nil, &id, "offered", "created") {
		t.Fatal("unassigned executor must not decline")
	}
}

func TestVerifiedCompetencies(t *testing.T) {
	w := dispatchWorker{Skill: "general", Competencies: []string{"leaks"}}
	if !supports(dispatchOrder{Skill: "plumbing", Competency: "leaks"}, w) {
		t.Fatal("verified secondary skill rejected")
	}
	if supports(dispatchOrder{Skill: "plumbing", Competency: "drain"}, w) {
		t.Fatal("unverified specialty accepted")
	}
	if supports(dispatchOrder{Skill: "cleaning"}, w) {
		t.Fatal("unrelated category accepted")
	}
	if !supports(dispatchOrder{Skill: "general"}, w) {
		t.Fatal("primary category rejected")
	}
}
func TestFreshLocation(t *testing.T) {
	now := time.Now()
	stale := now.Add(-time.Hour - time.Second)
	fresh := now.Add(-time.Hour)
	if locationFresh(now, nil) || locationFresh(now, &stale) || !locationFresh(now, &fresh) {
		t.Fatal("freshness boundary")
	}
}
