package main

import (
	"testing"
	"time"
)

func TestRouteSlots(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	w := dispatchWorker{Online: true, Skill: "general", ShiftStart: now.Add(-time.Hour), ShiftEnd: now.Add(4 * time.Hour), LocationUpdated: &now, Location: point{50, 8}}
	first := now.Add(30 * time.Minute)
	item := reservation{Start: &first, Status: "accepted", Duration: 30, HasLocation: true, Location: point{50.1, 8.1}}
	tail, ok := routeTail(now, w, []reservation{item})
	if !ok || !tail.Available.Equal(now.Add(time.Hour)) || tail.Location != item.Location {
		t.Fatal("wrong tail")
	}
	o := dispatchOrder{Skill: "general", HasLocation: true, WindowStart: now, WindowEnd: now.Add(2 * time.Hour), Duration: 30}
	start, latest, ok := slotBounds(now, o, w, tail, 10, 2*time.Minute)
	if !ok || !start.Equal(now.Add(75*time.Minute)) || !latest.Equal(now.Add(90*time.Minute)) {
		t.Fatal("wrong bounds", start, latest, ok)
	}
	o.WindowEnd = now.Add(100 * time.Minute)
	if _, _, ok := slotBounds(now, o, w, tail, 10, 0); ok {
		t.Fatal("impossible slot allowed")
	}
	if _, ok := routeTail(now, w, []reservation{item, item}); ok {
		t.Fatal("overlap allowed")
	}
	old := now.Add(-time.Hour)
	item.Start = &old
	if _, ok := routeTail(now, w, []reservation{item}); ok {
		t.Fatal("overdue reservation allowed")
	}
}

func TestMixedRouteNamespacesAndLoad(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	first, second := now.Add(10*time.Minute), now.Add(50*time.Minute)
	items := []reservation{
		{Source: "crew", ID: 7, Status: "accepted", Start: &first, Duration: 30, HasLocation: true, Location: point{50, 8}},
		{Source: "order", ID: 7, Status: "offered", Start: &second, Duration: 20, HasLocation: true, Location: point{50.1, 8}},
	}
	prefix, target := reservationPrefix(items, "order", 7)
	if target == nil || target.Source != "order" || len(prefix) != 1 || prefix[0].Source != "crew" {
		t.Fatal("reservation IDs collided")
	}
	worker := dispatchWorker{ShiftStart: now.Add(-time.Hour), ShiftEnd: now.Add(4 * time.Hour)}
	anchor, ok := routeTail(now, worker, items)
	if !ok || anchor.Available != now.Add(70*time.Minute) || anchor.Location != items[1].Location {
		t.Fatal("mixed route tail wrong", anchor, ok)
	}
	if reservedMinutes(items) != 50 {
		t.Fatal("wrong workload")
	}
	items[1].Start = &first
	if _, ok = routeTail(now, worker, items); ok {
		t.Fatal("overlap allowed")
	}
	items[0].Status = "in_progress"
	if _, ok = routeTail(now, worker, items[:1]); ok {
		t.Fatal("legacy group with unknown actual start allowed")
	}
}

func TestCrewScoreIncludesBookedMinutes(t *testing.T) {
	a := crewCandidate{Rating: 95, ETA: 12, Load: 180}
	b := crewCandidate{Rating: 95, ETA: 12}
	if crewCandidateScore(a) != 160 || crewCandidateScore(b) != 178 {
		t.Fatal("workload score mismatch")
	}
}

func TestGapInsertionChecksBothLegsAndKeepsAppointments(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	worker := dispatchWorker{Location: point{50, 8}, ShiftStart: now.Add(-time.Hour), ShiftEnd: now.Add(4 * time.Hour)}
	a, b := now.Add(60*time.Minute), now.Add(150*time.Minute)
	items := []reservation{
		{Source: "crew", ID: 1, Status: "accepted", Start: &a, Duration: 30, HasLocation: true, Location: point{50, 8.1}},
		{Source: "order", ID: 1, Status: "accepted", Start: &b, Duration: 30, HasLocation: true, Location: point{50, 8.2}},
	}
	gaps, ok := routeGaps(now, worker, items)
	if !ok || len(gaps) != 3 {
		t.Fatalf("gaps: %v %v", gaps, ok)
	}
	target := point{50, 8.05}
	travel := func(from, to point) (int, bool) {
		if from == target && to == items[0].Location {
			return 40, true
		}
		return 5, true
	}
	slots := gapSlots(now, now, worker.ShiftEnd, 30, gaps, target, 0, travel)
	if len(slots) != 2 || slots[0].Start != now.Add(100*time.Minute) || slots[0].Latest != now.Add(110*time.Minute) {
		t.Fatalf("outbound leg must eliminate first gap: %+v", slots)
	}
	if _, ok := slotAt(slots, now.Add(90*time.Minute)); ok {
		t.Fatal("accepted a blocked slot")
	}
	remaining, current := withoutReservation(items, "order", 1)
	if current == nil || current.Source != "order" || len(remaining) != 1 || remaining[0].Source != "crew" {
		t.Fatal("wrong reservation removed")
	}
	items[0].Status = "arrived"
	gaps, ok = routeGaps(now, worker, items)
	if !ok || len(gaps) != 2 || gaps[0].Next != &items[1] {
		t.Fatal("allowed insertion before physically engaged visit")
	}
}

func TestCrewCommonDisjointWindows(t *testing.T) {
	c := []crewCandidate{
		{Earliest: 10, Latest: 50, Windows: []startWindow{{10, 20}, {40, 50}}},
		{Earliest: 25, Latest: 47, Windows: []startWindow{{25, 30}, {45, 47}}},
	}
	if start, ok := commonCrewStart(c, 10); !ok || start != 45 {
		t.Fatalf("common start %d, %v", start, ok)
	}
	if _, ok := commonCrewStart(c, 48); ok {
		t.Fatal("invalid common time")
	}
}

func TestMatchRadius(t *testing.T) {
	t.Setenv("MATCH_RADIUS_KM", "200")
	if matchRadiusMeters() != 200000 {
		t.Fatal("custom radius ignored")
	}
	t.Setenv("MATCH_RADIUS_KM", "999")
	if matchRadiusMeters() != 50000 {
		t.Fatal("invalid radius not defaulted")
	}
}
