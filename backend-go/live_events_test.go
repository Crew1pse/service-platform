package main

import "testing"

func TestEventHubIsolationAndCoalescing(t *testing.T) {
	h := newEventHub()
	first, release, ok := h.subscribe(100)
	if !ok {
		t.Fatal("subscribe")
	}
	defer release()
	second, releaseSecond, ok := h.subscribe(200)
	if !ok {
		t.Fatal("subscribe")
	}
	defer releaseSecond()
	for i := 0; i < 10; i++ {
		h.publish(100)
	}
	if len(first) != 1 || len(second) != 0 {
		t.Fatal("event was not coalesced or scoped to account")
	}
	<-first
	h.publish(0)
	if len(first) != 1 || len(second) != 1 {
		t.Fatal("resync not broadcast")
	}
	release()
	release()
	if h.total != 1 {
		t.Fatal("subscription leaked or released twice")
	}
}

func TestEventHubLimit(t *testing.T) {
	h := newEventHub()
	var stops []func()
	for i := 0; i < 6; i++ {
		_, stop, ok := h.subscribe(1)
		if !ok {
			t.Fatal("unexpected limit")
		}
		stops = append(stops, stop)
	}
	if _, _, ok := h.subscribe(1); ok {
		t.Fatal("account stream limit exceeded")
	}
	for _, stop := range stops {
		stop()
	}
	if h.total != 0 {
		t.Fatal("subscriptions leaked")
	}
}
