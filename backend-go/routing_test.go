package main

import "testing"

func TestEstimate(t *testing.T) {
	a := point{50, 8}
	if estimateMinutes(a, a) != 0 {
		t.Fatal("same point")
	}
	if estimateMinutes(a, point{50.1, 8}) <= estimateMinutes(a, point{50.01, 8}) {
		t.Fatal("distance ordering")
	}
	if (point{91, 8}).valid() {
		t.Fatal("invalid latitude")
	}
}

func TestTravelMinutes(t *testing.T) {
	a, b := point{50, 8}, point{50.1, 8}
	seconds := 61.0
	if eta, ok := travelMinutes([][]*float64{{&seconds}}, nil, 0, 0, a, b); !ok || eta != 2 {
		t.Fatal("OSRM duration should round up")
	}
	if _, ok := travelMinutes([][]*float64{{nil}}, nil, 0, 0, a, b); ok {
		t.Fatal("unreachable routes cannot use fallback")
	}
}
