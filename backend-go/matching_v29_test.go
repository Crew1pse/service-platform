package main

import (
	"encoding/json"
	"testing"
)

func TestAvailabilitySnapshotPreservesKnownZero(t *testing.T) {
	old := matchFeatures{}
	if old.ReservedMinutes != nil {
		t.Fatal("legacy snapshot should not invent availability")
	}
	for _, tc := range []struct{ input, want int }{{0, 0}, {300, 300}, {900, 600}, {-1, 0}} {
		f := old.withReservedMinutes(tc.input)
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		var decoded matchFeatures
		if err := json.Unmarshal(raw, &decoded); err != nil || decoded.ReservedMinutes == nil || *decoded.ReservedMinutes != tc.want {
			t.Fatalf("snapshot: %s (%v)", raw, err)
		}
	}
}

func TestAvailabilityFactorValidation(t *testing.T) {
	f := map[string]int{"qualification": 100, "travel": 90, "rating": 80, "experience": 50,
		"load": 100, "availability": 50, "reliability": 80, "punctuality": 80}
	if !validFactors(f) {
		t.Fatal("valid current policy factors rejected")
	}
	f["availability"] = 101
	if validFactors(f) {
		t.Fatal("out of range availability accepted")
	}
	delete(f, "availability")
	if validFactors(f) {
		t.Fatal("missing availability accepted")
	}
}

func TestCandidateSummaryKeepsSelectedOutsideTopFive(t *testing.T) {
	items := make([]candidateSummary, 7)
	for i := range items {
		items[i] = candidateSummary{ExecutorID: int64(i + 1), Rank: i + 1}
	}
	plan := dispatchResult{
		Assignments: []assignment{{OrderID: 1, ExecutorID: 7}},
		Candidates:  map[int64][]candidateSummary{1: items, 2: items},
	}
	limitCandidateSummaries(&plan)
	if len(plan.Candidates[1]) != 6 || plan.Candidates[1][5].ExecutorID != 7 || plan.Candidates[1][5].Rank != 7 {
		t.Fatal("selected candidate or real rank lost")
	}
	if len(plan.Candidates[2]) != 5 {
		t.Fatal("unassigned order should show only top five")
	}
}
