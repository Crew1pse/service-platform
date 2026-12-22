package main

import (
	"slices"
	"testing"
	"time"
)

func TestProjectionPropagatesReportedOverrun(t *testing.T) {
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	at := func(min int) *time.Time { v := now.Add(time.Duration(min) * time.Minute); return &v }
	loc := &point{50, 8}
	var offerID int64 = 10
	worker := monitoredWorker{Location: loc, ShiftEnd: at(240), Online: true}
	visits := []monitoredVisit{
		{ID: 1, Status: "in_progress", Planned: at(-20), Started: at(-20), Estimate: at(80), Duration: 30, Location: loc, WindowEnd: at(100)},
		{ID: 2, Status: "offered", Planned: at(45), Duration: 30, Location: loc, WindowEnd: at(90), Expiry: at(1), OfferID: &offerID},
		{ID: 3, Status: "accepted", Planned: at(110), Duration: 30, Location: loc, WindowEnd: at(170)},
	}
	result := projectSchedule(now, worker, visits)
	if len(result) != 3 || !slices.Contains(result[0].Reasons, "overrun") || result[0].CanRequeue {
		t.Fatalf("unexpected first visit: %+v", result[0])
	}
	if !result[1].CanRequeue || !result[1].ProjectedStart.Equal(*at(85)) || result[1].Delay != 40 ||
		!slices.Contains(result[1].Reasons, "customer_window") {
		t.Fatalf("expected risky offer: %+v", result[1])
	}
	if result[2].CanRequeue || !result[2].ProjectedStart.Equal(*at(120)) {
		t.Fatalf("accepted appointment must remain protected: %+v", result[2])
	}
	if !visits[2].Planned.Equal(*at(110)) {
		t.Fatal("projection changed committed schedule")
	}
}

func TestProjectionUnknownRemainingAndLocation(t *testing.T) {
	now := time.Now().UTC()
	old := now.Add(-time.Hour)
	next := now.Add(30 * time.Minute)
	end := now.Add(2 * time.Hour)
	result := projectSchedule(now, monitoredWorker{Online: true, ShiftEnd: &end}, []monitoredVisit{
		{ID: 1, Status: "in_progress", Planned: &old, Started: &old, Duration: 30},
		{ID: 2, Status: "accepted", Planned: &next, Duration: 30},
	})
	if !slices.Contains(result[0].Reasons, "remaining_unknown") || !result[0].ProjectedEnd.Equal(now.Add(15*time.Minute)) {
		t.Fatal("missing overdue flag")
	}
	if !slices.Contains(result[1].Reasons, "previous_uncertain") || !slices.Contains(result[1].Reasons, "location_unknown") {
		t.Fatal("missing uncertainty propagation")
	}
	if result[1].CanRequeue {
		t.Fatal("accepted appointment is not a pending offer")
	}
}

func TestRouteTailHonorsReportedFinish(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	start := now.Add(-10 * time.Minute)
	reported := now.Add(time.Hour)
	worker := dispatchWorker{ShiftStart: now.Add(-2 * time.Hour), ShiftEnd: now.Add(3 * time.Hour)}
	item := reservation{Status: "in_progress", Start: &start, Started: &start, EstimatedFinish: &reported, Duration: 30, HasLocation: true}
	anchor, ok := routeTail(now, worker, []reservation{item})
	if !ok || !anchor.Available.Equal(reported) {
		t.Fatal("reported extension ignored", anchor, ok)
	}
	secondStart := now.Add(30 * time.Minute)
	second := reservation{Status: "offered", Start: &secondStart, Duration: 30, HasLocation: true}
	if _, ok := routeTail(now, worker, []reservation{item, second}); ok {
		t.Fatal("appending jobs behind an overlapping reservation must fail")
	}
}

func TestCrewOverrunPropagatesToSingleVisit(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	past := now.Add(-40 * time.Minute)
	next := now.Add(10 * time.Minute)
	end := now.Add(3 * time.Hour)
	loc := &point{50, 8}
	result := projectSchedule(now, monitoredWorker{Location: loc, ShiftEnd: &end, Online: true}, []monitoredVisit{
		{Source: "crew", ID: 5, Status: "in_progress", Planned: &past, Started: &past, Duration: 15, Location: loc},
		{Source: "order", ID: 5, Status: "accepted", Planned: &next, Duration: 30, Location: loc},
	})
	if result[0].Source != "crew" || result[0].CanRequeue || !slices.Contains(result[0].Reasons, "remaining_unknown") {
		t.Fatal("group overrun missing", result[0])
	}
	if result[1].Source != "order" || result[1].Delay <= 0 || !slices.Contains(result[1].Reasons, "previous_uncertain") {
		t.Fatal("group risk not propagated", result[1])
	}
}
