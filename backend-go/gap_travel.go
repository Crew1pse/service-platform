package main

import (
	"context"
	"time"
)

type trip struct{ From, To point }
type travelResult struct {
	Minutes   int
	Reachable bool
}

// The routing table API has a bounded number of coordinates. Deduplicate all
// endpoints and fetch in blocks; each direction is independent (one-way roads).
func gapTravel(ctx context.Context, target point, gaps []routeGap, forceEstimate bool) (travelLookup, bool) {
	const blockSize = 40
	estimated := forceEstimate
	results := make(map[trip]travelResult)
	incoming, outgoing := []point{}, []point{}
	seenIn, seenOut := map[point]bool{}, map[point]bool{}
	for _, gap := range gaps {
		if p := gap.Anchor.Location; !seenIn[p] {
			incoming = append(incoming, p)
			seenIn[p] = true
		}
		if gap.Next != nil {
			if p := gap.Next.Location; !seenOut[p] {
				outgoing = append(outgoing, p)
				seenOut[p] = true
			}
		}
	}
	for _, direction := range []struct {
		points  []point
		reverse bool
	}{{incoming, false}, {outgoing, true}} {
		for offset := 0; offset < len(direction.points); offset += blockSize {
			block := direction.points[offset:min(offset+blockSize, len(direction.points))]
			var matrix [][]*float64
			var err error
			if !estimated {
				if direction.reverse {
					matrix, err = routeTable(ctx, []point{target}, block)
				} else {
					matrix, err = routeTable(ctx, block, []point{target})
				}
				if err != nil {
					estimated = true
				}
			}
			for i, p := range block {
				from, to := p, target
				row, col := i, 0
				if direction.reverse {
					from, to = target, p
					row, col = 0, i
				}
				var eta int
				var ok bool
				if matrix == nil {
					eta, ok = estimateMinutes(from, to), true
				} else {
					eta, ok = travelMinutes(matrix, err, row, col, from, to)
				}
				results[trip{from, to}] = travelResult{eta, ok}
			}
		}
	}
	return func(a, b point) (int, bool) {
		found, ok := results[trip{a, b}]
		return found.Minutes, ok && found.Reachable
	}, estimated
}

func estimatedTravel(a, b point) (int, bool) { return estimateMinutes(a, b), true }

func feasibleOrdinary(ctx context.Context, now time.Time, o dispatchOrder, w dispatchWorker, items []reservation, response time.Duration) []feasibleSlot {
	gaps, ok := routeGaps(now, w, items)
	if !ok {
		return nil
	}
	travel, _ := gapTravel(ctx, o.Location, gaps, false)
	return ordinarySlots(later(now, time.Now().UTC()), o, w, gaps, response, travel)
}
