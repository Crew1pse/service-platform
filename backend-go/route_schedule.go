package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

const routeBuffer = 5

type reservation struct {
	Source          string
	ID              int64
	Status          string
	Start           *time.Time
	Started         *time.Time
	EstimatedFinish *time.Time
	Duration        int
	Location        point
	HasLocation     bool
}

type routeAnchor struct {
	Location  point
	Available time.Time
}

type reservationReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

const reservationProjection = `source,reference_id,status,planned_start,duration_minutes,
 ST_Y(location::geometry),ST_X(location::geometry),started_at,estimated_finish_at`

func scanReservation(row scanner, prefix ...any) (reservation, error) {
	var item reservation
	var lat, lon *float64
	err := row.Scan(append(prefix, &item.Source, &item.ID, &item.Status, &item.Start, &item.Duration, &lat, &lon, &item.Started, &item.EstimatedFinish)...)
	if lat != nil && lon != nil {
		item.Location = point{*lat, *lon}
		item.HasLocation = item.Location.valid()
	}
	return item, err
}

func reservations(ctx context.Context, db reservationReader, worker int64) ([]reservation, error) {
	rows, err := db.Query(ctx, `SELECT `+reservationProjection+` FROM worker_reservations WHERE worker_id=$1
 ORDER BY planned_start NULLS FIRST,source,reference_id`, worker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []reservation{}
	for rows.Next() {
		item, e := scanReservation(rows)
		if e != nil {
			return nil, e
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// One ordered result set for the selected physical resources, rather than a
// separate schedule query for each supplier or each order.
func reservationsForWorkers(ctx context.Context, db reservationReader, workers []int64) (map[int64][]reservation, error) {
	result := map[int64][]reservation{}
	if len(workers) == 0 {
		return result, nil
	}
	rows, e := db.Query(ctx, `SELECT worker_id,`+reservationProjection+` FROM worker_reservations
 WHERE worker_id=ANY($1::bigint[]) ORDER BY worker_id,planned_start NULLS FIRST,source,reference_id`, workers)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var worker int64
		item, e := scanReservation(rows, &worker)
		if e != nil {
			return nil, e
		}
		result[worker] = append(result[worker], item)
	}
	return result, rows.Err()
}

// Existing appointments are immutable. If the live work has overrun or the
// existing schedule is inconsistent, stop adding jobs until it is resolved.
type routeGap struct {
	Anchor routeAnchor
	Next   *reservation
}

type startWindow struct {
	Earliest int64 `json:"earliest"`
	Latest   int64 `json:"latest"`
}

type feasibleSlot struct {
	Start, Latest time.Time
	ETA           int
	GapIndex      int
}

func (s feasibleSlot) contains(t time.Time) bool {
	return !t.Before(s.Start) && !t.After(s.Latest)
}

type travelLookup func(point, point) (int, bool)

// Check both legs: a new visit may not delay an already promised appointment.
func gapSlots(now, start, end time.Time, duration int, gaps []routeGap, location point, response time.Duration, travel travelLookup) []feasibleSlot {
	if duration < 15 || duration > 480 || !location.valid() {
		return nil
	}
	slots := []feasibleSlot{}
	for i, gap := range gaps {
		eta, reachable := travel(gap.Anchor.Location, location)
		if !reachable || eta < 0 || eta > 1440 {
			continue
		}
		earliest := ceilingMinute(later(start, later(now.Add(response), gap.Anchor.Available).Add(time.Duration(eta+routeBuffer)*time.Minute)))
		latest := end.Add(-time.Duration(duration) * time.Minute)
		if gap.Next != nil {
			outbound, reachable := travel(location, gap.Next.Location)
			if !reachable || outbound < 0 || outbound > 1440 {
				continue
			}
			depart := gap.Next.Start.Add(-time.Duration(duration+outbound+routeBuffer) * time.Minute)
			if depart.Before(latest) {
				latest = depart
			}
		}
		latest = latest.Truncate(time.Minute)
		if !earliest.After(latest) {
			slots = append(slots, feasibleSlot{earliest, latest, eta, i})
		}
	}
	return slots
}

func ordinarySlots(now time.Time, o dispatchOrder, w dispatchWorker, gaps []routeGap, response time.Duration, travel travelLookup) []feasibleSlot {
	if !o.HasLocation || !w.Online || !supports(o, w) || !locationFresh(now, w.LocationUpdated) || now.Before(w.ShiftStart) || !now.Before(w.ShiftEnd) {
		return nil
	}
	return gapSlots(now, o.WindowStart, earlier(o.WindowEnd, w.ShiftEnd), o.Duration, gaps, o.Location, response, travel)
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func slotAt(slots []feasibleSlot, t time.Time) (feasibleSlot, bool) {
	for _, slot := range slots {
		if slot.contains(t) {
			return slot, true
		}
	}
	return feasibleSlot{}, false
}

// Remove exactly the reservation currently being accepted. Both sides of the
// gap are checked again against the current calendar.
func withoutReservation(items []reservation, source string, id int64) ([]reservation, *reservation) {
	for i := range items {
		if items[i].Source == source && items[i].ID == id {
			remaining := make([]reservation, 0, len(items)-1)
			remaining = append(remaining, items[:i]...)
			remaining = append(remaining, items[i+1:]...)
			return remaining, &items[i]
		}
	}
	return items, nil
}

func routeTail(now time.Time, worker dispatchWorker, items []reservation) (routeAnchor, bool) {
	gaps, ok := routeGaps(now, worker, items)
	if !ok {
		return routeAnchor{worker.Location, now}, false
	}
	return gaps[len(gaps)-1].Anchor, true
}

func routeGaps(now time.Time, worker dispatchWorker, items []reservation) ([]routeGap, bool) {
	anchor := routeAnchor{worker.Location, now}
	gaps := make([]routeGap, 0, len(items)+1)
	for i, item := range items {
		if item.Start == nil || !item.HasLocation || item.Duration < 15 || item.Duration > 480 {
			return nil, false
		}
		if item.Source == "crew" && item.Status == "in_progress" && item.Started == nil {
			return nil, false
		}
		start := *item.Start
		finish := start.Add(time.Duration(item.Duration) * time.Minute)
		if !finish.After(now) || start.Before(worker.ShiftStart) {
			return nil, false
		}
		if item.Status == "in_progress" && item.Started != nil {
			if item.Started.After(start) {
				start = *item.Started
			}
		} else if start.Before(now) {
			start = now
		}
		if i > 0 && anchor.Available.Add(routeBuffer*time.Minute).After(start) {
			return nil, false
		}
		if i < len(items)-1 && start.After(*item.Start) {
			return nil, false
		}
		finish = start.Add(time.Duration(item.Duration) * time.Minute)
		if item.Status == "in_progress" && item.EstimatedFinish != nil {
			if !item.EstimatedFinish.After(now) {
				return nil, false
			}
			finish = later(finish, *item.EstimatedFinish)
		}
		if finish.After(worker.ShiftEnd) {
			return nil, false
		}
		engaged := item.Status == "on_the_way" || item.Status == "arrived" || item.Status == "in_progress"
		if engaged && i > 0 {
			return nil, false
		}
		if !engaged && !start.After(*item.Start) && start.After(anchor.Available) {
			gaps = append(gaps, routeGap{Anchor: anchor, Next: &items[i]})
		}
		anchor = routeAnchor{item.Location, finish}
	}
	return append(gaps, routeGap{Anchor: anchor}), true
}

func ceilingMinute(t time.Time) time.Time {
	rounded := t.Truncate(time.Minute)
	if rounded.Before(t) {
		return rounded.Add(time.Minute)
	}
	return rounded
}

func slotBounds(now time.Time, o dispatchOrder, w dispatchWorker, anchor routeAnchor, eta int, response time.Duration) (time.Time, time.Time, bool) {
	if !o.HasLocation || !w.Online || !supports(o, w) || !locationFresh(now, w.LocationUpdated) ||
		eta < 0 || eta > 1440 || o.Duration < 15 || o.Duration > 480 || now.Before(w.ShiftStart) || !now.Before(w.ShiftEnd) {
		return time.Time{}, time.Time{}, false
	}
	ready := now.Add(response)
	if anchor.Available.After(ready) {
		ready = anchor.Available
	}
	start := ready.Add(time.Duration(eta+routeBuffer) * time.Minute)
	if o.WindowStart.After(start) {
		start = o.WindowStart
	}
	end := o.WindowEnd
	if w.ShiftEnd.Before(end) {
		end = w.ShiftEnd
	}
	start = ceilingMinute(start)
	latest := end.Add(-time.Duration(o.Duration) * time.Minute).Truncate(time.Minute)
	return start, latest, !start.After(latest)
}

func legMinutes(ctx context.Context, from, to point) (int, bool) {
	matrix, err := routeTable(ctx, []point{from}, []point{to})
	return travelMinutes(matrix, err, 0, 0, from, to)
}

// Return only reservations preceding the offered job; later appointments are
// immutable and must not affect its acceptance. Identifiers are namespaced.
func reservationPrefix(items []reservation, source string, id int64) ([]reservation, *reservation) {
	for i := range items {
		if items[i].Source == source && items[i].ID == id {
			return items[:i], &items[i]
		}
	}
	return nil, nil
}

// A future booking is not permission to travel to it while another visit is
// unfinished. Equal planned starts are treated as conflicts as well.
func executionBlocked(ctx context.Context, tx pgx.Tx, worker int64, source string, id int64) (bool, error) {
	var blocked bool
	err := tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM worker_reservations
 WHERE worker_id=$1 AND source=$2 AND reference_id=$3)
 OR EXISTS(SELECT 1 FROM worker_reservations other JOIN worker_reservations target
 ON target.worker_id=other.worker_id
 WHERE target.worker_id=$1 AND target.source=$2 AND target.reference_id=$3
 AND (other.source,other.reference_id)<>(target.source,target.reference_id)
 AND (other.status IN ('on_the_way','arrived','in_progress') OR other.planned_start IS NULL
 OR target.planned_start IS NULL OR other.planned_start<=target.planned_start))`, worker, source, id).Scan(&blocked)
	return blocked, err
}

func reservedMinutes(items []reservation) int {
	total := 0
	for _, item := range items {
		total += max(0, item.Duration)
		if total >= 600 {
			return 600
		}
	}
	return total
}
