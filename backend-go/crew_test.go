package main

import (
	"testing"
	"time"
)

func TestCrewPlanValidation(t *testing.T) {
	candidates := []crewCandidate{
		{ProviderID: 2, WorkerID: 1, Earliest: 10, Latest: 20, Rating: 90, ETA: 5, Skills: []string{"general", "electrical"}},
		{ProviderID: 2, WorkerID: 3, Earliest: 15, Latest: 25, Rating: 80, ETA: 10, Skills: []string{"plumbing"}},
		{ProviderID: 4, WorkerID: 9, Earliest: 15, Latest: 25, Rating: 100, ETA: 0, Skills: []string{"plumbing"}},
	}
	good := crewPlan{ProviderID: 2, WorkerIDs: []int64{1, 3}, Start: 15, Score: 325}
	if !validCrewPlan(good, []string{"electrical", "plumbing"}, candidates) {
		t.Fatal("valid crew rejected")
	}
	for _, bad := range []crewPlan{
		{ProviderID: 2, WorkerIDs: []int64{1, 1}, Start: 15, Score: 350},
		{ProviderID: 2, WorkerIDs: []int64{1, 9}, Start: 15, Score: 375},
		{ProviderID: 2, WorkerIDs: []int64{1, 3}, Start: 14, Score: 325},
		{ProviderID: 2, WorkerIDs: []int64{1, 3}, Start: 15, Score: 999},
		{ProviderID: 2, WorkerIDs: []int64{3, 1}, Start: 15, Score: 325},
	} {
		if validCrewPlan(bad, []string{"electrical", "plumbing"}, candidates) {
			t.Errorf("accepted invalid plan: %+v", bad)
		}
	}
}

func TestCrewRequestValidation(t *testing.T) {
	now := time.Now()
	r := crewRequest{Skill: "general", Description: "Replace equipment", Address: "Example street 1",
		Latitude: 55, Longitude: 37, WindowStart: now.Add(time.Hour), WindowEnd: now.Add(3 * time.Hour),
		Duration: 90, Size: 2, ProviderKind: "company", RequiredSkills: []string{"general", "plumbing"}}
	if !validCrewRequest(r, now) {
		t.Fatal("valid request rejected")
	}
	r.Size = 1
	if validCrewRequest(r, now) {
		t.Fatal("invalid group size accepted")
	}
	r.Size = 2
	r.WindowEnd = r.WindowStart.Add(time.Minute)
	if validCrewRequest(r, now) {
		t.Fatal("short window accepted")
	}
}

func TestCrewRetryDelay(t *testing.T) {
	for attempt, want := range []int{15, 15, 30, 60, 120, 120, 120} {
		if got := crewRetryDelay(attempt); got != want {
			t.Fatalf("attempt %d: got %d want %d", attempt, got, want)
		}
	}
}
