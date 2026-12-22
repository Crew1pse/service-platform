package main

import (
	"sync"
	"testing"
	"time"
)

func TestHistogramEmptyAndBoundaries(t *testing.T) {
	var h latencyHistogram
	if got := h.snapshot(); got.Samples != 0 || got.P95 != nil {
		t.Fatalf("empty snapshot: %+v", got)
	}
	for i := 0; i < 95; i++ {
		h.observe(25 * time.Millisecond)
	}
	for i := 0; i < 4; i++ {
		h.observe(25*time.Millisecond + time.Nanosecond)
	}
	h.observe(11 * time.Second)
	got := h.snapshot()
	if got.Samples != 100 || got.Over != 1 || got.P50 == nil || *got.P50 != 25 || got.P95 == nil || *got.P95 != 25 || got.P99 == nil || *got.P99 != 50 {
		t.Fatalf("wrong bucket quantile: %+v", got)
	}
	h.observe(11 * time.Second)
	if s := h.snapshot(); s.P99 != nil || s.Over != 2 {
		t.Fatalf("overflow should not claim a finite bound: %+v", s)
	}
}

func TestHistogramConcurrentObservations(t *testing.T) {
	var h latencyHistogram
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				h.observe(time.Millisecond)
			}
		}()
	}
	wg.Wait()
	got := h.snapshot()
	if got.Samples != 16000 || got.P95 == nil || *got.P95 != 5 {
		t.Fatalf("lost observations: %+v", got)
	}
}

func TestRuntimeTelemetry(t *testing.T) {
	if report := readProcessTelemetry(); report.HeapBytes == 0 || report.Goroutines == 0 {
		t.Fatalf("invalid runtime gauges: %+v", report)
	}
}
