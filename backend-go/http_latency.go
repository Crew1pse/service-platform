package main

import (
	"runtime/metrics"
	"sync"
	"time"
)

// Fixed buckets bound memory independently of request volume. Every
// observation is counted exactly once; a snapshot copies a small fixed array.
var latencyBoundsMS = [...]uint64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

type latencyHistogram struct {
	mu     sync.Mutex
	counts [len(latencyBoundsMS) + 1]uint64
	sum    float64
}

func (h *latencyHistogram) observe(elapsed time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sum += elapsed.Seconds()
	for i, bound := range latencyBoundsMS {
		if elapsed <= time.Duration(bound)*time.Millisecond {
			h.counts[i]++
			return
		}
	}
	h.counts[len(latencyBoundsMS)]++
}

func (h *latencyHistogram) buckets() ([len(latencyBoundsMS) + 1]uint64, float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.counts, h.sum
}

type latencySnapshot struct {
	Samples uint64  `json:"samples"`
	P50     *uint64 `json:"p50_upper_ms"`
	P95     *uint64 `json:"p95_upper_ms"`
	P99     *uint64 `json:"p99_upper_ms"`
	Over    uint64  `json:"over_10000_ms"`
}

func (h *latencyHistogram) snapshot() latencySnapshot {
	var result latencySnapshot
	counts, _ := h.buckets()
	for _, count := range counts {
		result.Samples += count
	}
	result.Over = counts[len(latencyBoundsMS)]
	quantile := func(percent uint64) *uint64 {
		if result.Samples == 0 {
			return nil
		}
		// ceil(samples*percent/100), without overflowing the product.
		rank := result.Samples/100*percent + (result.Samples%100*percent+99)/100
		var seen uint64
		for i, bound := range latencyBoundsMS {
			seen += counts[i]
			if seen >= rank {
				return &bound
			}
		}
		return nil // quantile is in the open-ended >10s bucket
	}
	result.P50, result.P95, result.P99 = quantile(50), quantile(95), quantile(99)
	return result
}

type processTelemetry struct {
	HeapBytes  uint64 `json:"heap_object_bytes"`
	Goroutines uint64 `json:"goroutines"`
	GCCycles   uint64 `json:"gc_cycles"`
}

func readProcessTelemetry() processTelemetry {
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/sched/goroutines:goroutines"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(samples)
	return processTelemetry{samples[0].Value.Uint64(), samples[1].Value.Uint64(), samples[2].Value.Uint64()}
}
