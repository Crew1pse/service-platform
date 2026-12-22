package main

import (
	"context"
	"testing"
	"time"
)

func TestDependencySamplesRunConcurrentlyAndPublishTogether(t *testing.T) {
	var metrics dependencyMetrics
	if metrics.sample().sampledAt != 0 {
		t.Fatal("uninitialized metrics reported a completed probe")
	}
	started := make(chan struct{}, 5)
	release := make(chan struct{})
	done := make(chan struct{})
	probe := func(value int64) func(context.Context) int64 {
		return func(ctx context.Context) int64 {
			started <- struct{}{}
			select {
			case <-release:
				return value
			case <-ctx.Done():
				return -1
			}
		}
	}
	go func() {
		defer close(done)
		sample := collectDependencies(context.Background(), probe(1), probe(0), probe(1), probe(3), probe(1))
		metrics.latest.Store(&sample)
	}()
	for i := 0; i < 5; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("probes did not start independently")
		}
	}
	if metrics.sample().sampledAt != 0 {
		t.Fatal("incomplete sample published")
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sample did not publish")
	}
	s := metrics.sample()
	if s.database != 1 || s.redis != 0 || s.optimizer != 1 || s.workers != 3 || s.publisher != 1 || s.sampledAt <= 0 {
		t.Fatalf("unexpected sample: %+v", s)
	}
}
