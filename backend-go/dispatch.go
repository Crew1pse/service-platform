package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

type assignment struct {
	providerChoice
	OrderID        int64          `json:"order_id"`
	ExecutorID     int64          `json:"executor_id"`
	Penalty        int            `json:"penalty"`
	ExecutorName   string         `json:"executor_name"`
	ETA            int            `json:"eta_minutes"`
	Duration       int            `json:"duration_minutes"`
	Sequence       int            `json:"sequence"`
	StartMinute    int64          `json:"start_minute,omitempty"`
	PlannedStart   time.Time      `json:"planned_start"`
	WorkerLocation point          `json:"worker_location"`
	OrderLocation  point          `json:"order_location"`
	Score          *int           `json:"score"`
	Factors        map[string]int `json:"factors,omitempty"`
	Features       *matchFeatures `json:"features,omitempty"`
	Policy         string         `json:"policy_version,omitempty"`
}
type candidateSummary struct {
	providerChoice
	ExecutorID   int64          `json:"executor_id"`
	ExecutorName string         `json:"executor_name"`
	ETA          int            `json:"eta_minutes"`
	Score        int            `json:"score"`
	Rank         int            `json:"rank"`
	Factors      map[string]int `json:"factors"`
}
type dispatchResult struct {
	PlanID        int64                        `json:"plan_id"`
	RoutingSource string                       `json:"routing_source"`
	Status        string                       `json:"status"`
	Assignments   []assignment                 `json:"assignments"`
	Unassigned    []int64                      `json:"unassigned"`
	Explanations  map[int64]string             `json:"explanations"`
	ExpiresAt     *time.Time                   `json:"expires_at"`
	Candidates    map[int64][]candidateSummary `json:"candidates"`
	Policy        string                       `json:"policy_version"`
}

const orderSelect = `SELECT id,skill,ST_Y(location::geometry),ST_X(location::geometry),window_start,window_end,duration_minutes,competency,provider_preference
 FROM orders WHERE status='created'`
const workerSelect = `SELECT a.id,a.name,a.email,a.skill,a.online,
 (SELECT round((COALESCE(sum(r.rating*20),0)+a.rating*3)::numeric/(count(*)+3))::integer FROM order_reviews r WHERE r.executor_id=a.id),
 ST_Y(a.location::geometry),ST_X(a.location::geometry),s.starts_at,s.ends_at,a.location_updated_at,
 ARRAY(SELECT code FROM worker_competencies WHERE executor_id=a.id ORDER BY code),
 COALESCE((SELECT jsonb_object_agg(skill,n) FROM (SELECT skill,count(*)::integer n FROM orders
 WHERE executor_id=a.id AND status='completed' AND completed_at>now()-interval '90 days' GROUP BY skill) ex),'{}'::jsonb),
 (SELECT count(*)::integer FROM orders WHERE executor_id=a.id AND status='completed' AND completed_at>now()-interval '7 days'),
 h.successful,h.decided,h.on_time,h.arrivals
 FROM accounts a JOIN work_shifts s ON s.executor_id=a.id AND s.starts_at<=$1 AND s.ends_at>$1
 CROSS JOIN LATERAL (SELECT count(*) FILTER(WHERE status='completed')::integer successful,
 count(*) FILTER(WHERE status IN ('completed','declined','expired'))::integer decided,
 count(*) FILTER(WHERE status='completed' AND arrival_at IS NOT NULL AND arrival_at<=planned_start+interval '10 minutes')::integer on_time,
 count(*) FILTER(WHERE status='completed' AND arrival_at IS NOT NULL AND planned_start IS NOT NULL)::integer arrivals
 FROM dispatch_offers WHERE executor_id=a.id AND created_at>now()-interval '90 days') h
 WHERE a.role='executor' AND a.email_verified AND a.approved AND a.online AND a.location IS NOT NULL
 AND a.location_updated_at>=$1-interval '60 minutes'`

type scanner interface{ Scan(...any) error }

func scanDispatchOrder(row scanner) (dispatchOrder, error) {
	var o dispatchOrder
	var lat, lon *float64
	var start, end *time.Time
	err := row.Scan(&o.ID, &o.Skill, &lat, &lon, &start, &end, &o.Duration, &o.Competency, &o.ProviderPreference)
	if lat != nil && lon != nil {
		o.Location = point{*lat, *lon}
		o.HasLocation = o.Location.valid()
	}
	if start != nil {
		o.WindowStart = *start
	}
	if end != nil {
		o.WindowEnd = *end
	}
	return o, err
}
func scanDispatchWorker(row scanner) (dispatchWorker, error) {
	var w dispatchWorker
	err := row.Scan(&w.ID, &w.Name, &w.Email, &w.Skill, &w.Online, &w.Rating, &w.Location.Lat, &w.Location.Lon, &w.ShiftStart, &w.ShiftEnd,
		&w.LocationUpdated, &w.Competencies, &w.Experience, &w.RecentJobs, &w.Successful, &w.Decided, &w.OnTime, &w.Arrivals)
	return w, err
}

// Keep unreachable OSRM pairs excluded; fallback is only for service failure.
func travelMinutes(matrix [][]*float64, err error, i, j int, a, b point) (int, bool) {
	if err != nil {
		return estimateMinutes(a, b), true
	}
	seconds := matrix[i][j]
	if seconds == nil || math.IsNaN(*seconds) || math.IsInf(*seconds, 0) || *seconds < 0 || *seconds > 86400 {
		return 0, false
	}
	return int(math.Ceil(*seconds / 60)), true
}
func routeEdge(now time.Time, o dispatchOrder, w dispatchWorker, anchor routeAnchor, eta int, response time.Duration) (assignment, time.Time, bool) {
	start, latest, ok := slotBounds(now, o, w, anchor, eta, response)
	if !ok {
		return assignment{}, time.Time{}, false
	}
	features := featureSnapshot(o, w, eta)
	return assignment{OrderID: o.ID, ExecutorID: w.ID, ExecutorName: w.Name, ETA: eta, PlannedStart: start, Duration: o.Duration, WorkerLocation: w.Location, OrderLocation: o.Location, Features: &features}, latest, true
}

type matchingCandidate struct {
	ProviderID int64         `json:"provider_id"`
	OrderID    int64         `json:"order_id"`
	ExecutorID int64         `json:"executor_id"`
	Features   matchFeatures `json:"features"`
	Earliest   int64         `json:"earliest"`
	Latest     int64         `json:"latest"`
	Duration   int           `json:"duration"`
	Windows    []startWindow `json:"windows,omitempty"`
}
type scoredPair struct {
	ProviderID int64          `json:"provider_id"`
	OrderID    int64          `json:"order_id"`
	ExecutorID int64          `json:"executor_id"`
	Score      int            `json:"score"`
	Factors    map[string]int `json:"factors"`
}
type solverResult struct {
	Status      string       `json:"status"`
	Policy      string       `json:"policy_version"`
	Assignments []assignment `json:"assignments"`
	Scores      []scoredPair `json:"scores"`
}

func askMatcher(ctx context.Context, ids []int64, candidates []matchingCandidate, travel [][]*int) (solverResult, error) {
	var result solverResult
	body, err := json.Marshal(gin.H{"order_ids": ids, "candidates": candidates, "travel_minutes": travel})
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(os.Getenv("OPTIMIZER_URL"), "/")+"/internal/route-plan", bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		return result, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return result, fmt.Errorf("matcher returned HTTP %d", res.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&result)
	return result, err
}

func validFactors(f map[string]int) bool {
	keys := []string{"qualification", "travel", "rating", "experience", "load", "availability", "reliability", "punctuality"}
	if len(f) != len(keys) {
		return false
	}
	for _, k := range keys {
		v, ok := f[k]
		if !ok || v < 0 || v > 100 {
			return false
		}
	}
	return true
}
func buildDispatchPlan(ctx context.Context, db *pgxpool.Pool, claim *dispatchClaim) (dispatchResult, error) {
	result := dispatchResult{Status: "EMPTY", Assignments: []assignment{}, Unassigned: []int64{}, Explanations: map[int64]string{}, Candidates: map[int64][]candidateSummary{}}
	now := time.Now().UTC()
	query := orderSelect + " ORDER BY id LIMIT 25"
	args := []any{}
	if claim != nil {
		query = orderSelect + " AND auto_match AND id=ANY($1::bigint[]) AND match_lease_token=$2 AND match_lease_until>now() ORDER BY id"
		args = append(args, claim.IDs, claim.Token)
	}
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return result, err
	}
	orders := []dispatchOrder{}
	ids := []int64{}
	validOrders := []dispatchOrder{}
	op := []point{}
	for rows.Next() {
		o, e := scanDispatchOrder(rows)
		if e != nil {
			rows.Close()
			return result, e
		}
		orders = append(orders, o)
		ids = append(ids, o.ID)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	if len(ids) == 0 {
		return result, nil
	}

	for _, o := range orders {
		if !o.HasLocation || o.WindowStart.IsZero() || o.WindowEnd.IsZero() {
			result.Explanations[o.ID] = "Нет координат или временного окна"
			continue
		}
		if !o.WindowEnd.After(now) {
			result.Explanations[o.ID] = "Временное окно истекло"
			continue
		}
		validOrders = append(validOrders, o)
		op = append(op, o.Location)
	}
	orderIndex := map[int64]int{}
	for i, id := range ids {
		orderIndex[id] = i
	}
	travel := make([][]*int, len(ids))
	for i := range travel {
		travel[i] = make([]*int, len(ids))
	}
	edges := map[[2]int64]assignment{}
	slotOptions := map[[2]int64][]feasibleSlot{}
	candidates := []matchingCandidate{}
	result.RoutingSource = "none"
	if len(validOrders) > 0 {
		pairMatrix, pairErr := routeTable(ctx, op, op)
		result.RoutingSource = "osrm"
		if pairErr != nil {
			result.RoutingSource = "estimated"
		}
		for i, from := range validOrders {
			for j, to := range validOrders {
				if eta, ok := travelMinutes(pairMatrix, pairErr, i, j, from.Location, to.Location); ok && eta <= 1440 {
					travel[orderIndex[from.ID]][orderIndex[to.ID]] = &eta
				}
			}
		}
		shortlists := map[int64][]nearbyMember{}
		workerIDs := []int64{}
		seenWorkers := map[int64]bool{}
		for _, o := range validOrders {
			shortlist, e := nearbyMembers(ctx, db, o, now)
			if e != nil {
				return result, e
			}
			shortlists[o.ID] = shortlist
			for _, m := range shortlist {
				if !seenWorkers[m.WorkerID] {
					seenWorkers[m.WorkerID] = true
					workerIDs = append(workerIDs, m.WorkerID)
				}
			}
		}
		cache, e := loadWorkerRoutes(ctx, db, workerIDs, now)
		if e != nil {
			return result, e
		}
		// If OSRM is unavailable, do not repeat expensive failed requests for
		// every order in a batch. Unreachable pairs in a valid response stay excluded.
		routeFailure := pairErr
		for _, o := range validOrders {
			routes := []workerRoute{}
			providers := []providerChoice{}
			gaps := []routeGap{}
			for _, m := range shortlists[o.ID] {
				route := cache[m.WorkerID]
				if route.Available {
					routes = append(routes, route)
					providers = append(providers, m.Provider)
					gaps = append(gaps, route.Gaps...)
				}
			}
			if len(routes) == 0 {
				continue
			}
			lookup, estimated := gapTravel(ctx, o.Location, gaps, routeFailure != nil)
			if estimated {
				result.RoutingSource = "estimated"
				routeFailure = errors.New("routing fallback")
			}
			for i, route := range routes {
				w := route.Worker
				slots := ordinarySlots(now, o, w, route.Gaps, offerTimeout()+2*time.Minute, lookup)
				if len(slots) == 0 {
					continue
				}
				first := slots[0]
				features := featureSnapshot(o, w, first.ETA).withReservedMinutes(route.ReservedMinutes)
				edge := assignment{providerChoice: providers[i], OrderID: o.ID, ExecutorID: w.ID, ExecutorName: w.Name, ETA: first.ETA, PlannedStart: first.Start, Duration: o.Duration, WorkerLocation: w.Location, OrderLocation: o.Location, Features: &features}
				windows := make([]startWindow, 0, len(slots))
				for _, slot := range slots {
					windows = append(windows, startWindow{slot.Start.Unix() / 60, slot.Latest.Unix() / 60})
				}
				edges[[2]int64{o.ID, w.ID}] = edge
				candidates = append(candidates, matchingCandidate{ProviderID: edge.ID, OrderID: o.ID, ExecutorID: w.ID, Features: features, Earliest: windows[0].Earliest, Latest: windows[len(windows)-1].Latest, Duration: o.Duration, Windows: windows})
				slotOptions[[2]int64{o.ID, w.ID}] = slots
			}
		}
	}
	if len(candidates) == 0 {
		result.Status = "NO_ELIGIBLE"
		result.Unassigned = ids
		for _, id := range ids {
			if result.Explanations[id] == "" {
				result.Explanations[id] = "Нет доступного исполнителя нужного типа с требуемой компетенцией, свежими координатами и подходящей сменой"
			}
		}
		return result, nil
	}
	solved, err := askMatcher(ctx, ids, candidates, travel)
	if err != nil {
		return result, err
	}
	result.Status = solved.Status
	result.Policy = solved.Policy
	if len(solved.Policy) == 0 || len(solved.Policy) > 100 || len(solved.Scores) != len(edges) {
		return result, errors.New("invalid matcher response")
	}
	scored := map[[2]int64]bool{}
	for _, s := range solved.Scores {
		key := [2]int64{s.OrderID, s.ExecutorID}
		edge, ok := edges[key]
		if !ok || s.ProviderID != edge.ID || scored[key] || s.Score < 0 || s.Score > 10000 || !validFactors(s.Factors) {
			return result, errors.New("invalid scored candidate")
		}
		scored[key] = true
		score := s.Score
		edge.Score = &score
		edge.Factors = s.Factors
		edge.Policy = solved.Policy
		edge.Penalty = 10000 - score
		edges[key] = edge
		result.Candidates[s.OrderID] = append(result.Candidates[s.OrderID], candidateSummary{providerChoice: edge.providerChoice, ExecutorID: s.ExecutorID, ExecutorName: edge.ExecutorName, ETA: edge.ETA, Score: score, Factors: s.Factors})
	}
	for id, items := range result.Candidates {
		sort.Slice(items, func(i, j int) bool {
			if items[i].Score == items[j].Score {
				return items[i].ExecutorID < items[j].ExecutorID
			}
			return items[i].Score > items[j].Score
		})
		for i := range items {
			items[i].Rank = i + 1
		}
		result.Candidates[id] = items
	}
	if solved.Status != "OPTIMAL" && solved.Status != "FEASIBLE" {
		limitCandidateSummaries(&result)
		result.Unassigned = ids
		return result, nil
	}
	usedOrders := map[int64]bool{}
	last := map[int64]assignment{}
	bounds := map[[2]int64]matchingCandidate{}
	for _, c := range candidates {
		bounds[[2]int64{c.OrderID, c.ExecutorID}] = c
	}
	sortAssignments(solved.Assignments)
	for _, a := range solved.Assignments {
		edge, ok := edges[[2]int64{a.OrderID, a.ExecutorID}]
		if !ok || a.ID != edge.ID || edge.Score == nil || usedOrders[a.OrderID] || a.Penalty != edge.Penalty {
			return result, errors.New("invalid assignment")
		}
		bound := bounds[[2]int64{a.OrderID, a.ExecutorID}]
		planned := time.Unix(a.StartMinute*60, 0).UTC()
		slot, fits := slotAt(slotOptions[[2]int64{a.OrderID, a.ExecutorID}], planned)
		if a.StartMinute < bound.Earliest || a.StartMinute > bound.Latest || !fits {
			return result, errors.New("invalid scheduled time")
		}
		edge.PlannedStart = planned
		edge.ETA = slot.ETA
		edge.Sequence = 1
		if prev, exists := last[a.ExecutorID]; exists {
			eta := travel[orderIndex[prev.OrderID]][orderIndex[a.OrderID]]
			if eta == nil || edge.PlannedStart.Before(prev.PlannedStart.Add(time.Duration(prev.Duration+*eta+routeBuffer)*time.Minute)) {
				return result, errors.New("invalid route sequence")
			}
			// A fixed reservation may separate these two newly scheduled visits.
			// Keep the incoming ETA from the selected gap in that case.
			if previousSlot, ok := slotAt(slotOptions[[2]int64{prev.OrderID, prev.ExecutorID}], prev.PlannedStart); ok && previousSlot.GapIndex == slot.GapIndex {
				edge.ETA = *eta
			}
			edge.Sequence = prev.Sequence + 1
		}
		usedOrders[a.OrderID] = true
		last[a.ExecutorID] = edge
		result.Assignments = append(result.Assignments, edge)
	}
	for _, id := range ids {
		if !usedOrders[id] {
			result.Unassigned = append(result.Unassigned, id)
			if result.Explanations[id] == "" {
				result.Explanations[id] = "В общей задаче не удалось выбрать свободное назначение"
			}
		}
	}
	limitCandidateSummaries(&result)
	return result, nil
}

// Retain the selected candidate even when global scheduling requires using
// someone outside the highest five individual scores.
func limitCandidateSummaries(result *dispatchResult) {
	selected := make(map[int64]int64, len(result.Assignments))
	for _, a := range result.Assignments {
		selected[a.OrderID] = a.ExecutorID
	}
	for id, items := range result.Candidates {
		if len(items) <= 5 {
			continue
		}
		kept := append([]candidateSummary(nil), items[:5]...)
		for _, item := range items[5:] {
			if item.ExecutorID == selected[id] {
				kept = append(kept, item)
				break
			}
		}
		result.Candidates[id] = kept
	}
}

func sortAssignments(items []assignment) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.ExecutorID != b.ExecutorID {
			return a.ExecutorID < b.ExecutorID
		}
		if a.StartMinute != b.StartMinute {
			return a.StartMinute < b.StartMinute
		}
		if !a.PlannedStart.Equal(b.PlannedStart) {
			return a.PlannedStart.Before(b.PlannedStart)
		}
		return a.OrderID < b.OrderID
	})
}
func dispatchPreview(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		result, err := buildDispatchPlan(c.Request.Context(), db, nil)
		if err != nil {
			c.JSON(502, gin.H{"error": "Не удалось рассчитать подбор"})
			return
		}
		if len(result.Assignments) > 0 {
			raw, err := json.Marshal(result.Assignments)
			if err != nil {
				c.Status(500)
				return
			}
			if db.QueryRow(c.Request.Context(), "INSERT INTO dispatch_plans(owner_id,payload) VALUES($1,$2::jsonb) RETURNING id,expires_at", current(c).ID, string(raw)).Scan(&result.PlanID, &result.ExpiresAt) != nil {
				c.Status(500)
				return
			}
		}
		c.JSON(200, result)
	}
}
func dispatchApply(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		var in struct {
			PlanID int64 `json:"plan_id"`
		}
		if c.ShouldBindJSON(&in) != nil || in.PlanID < 1 {
			c.Status(400)
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, assignmentLock); err != nil {
			c.Status(500)
			return
		}
		var raw []byte
		if tx.QueryRow(ctx, `SELECT payload FROM dispatch_plans WHERE id=$1 AND owner_id=$2 AND expires_at>clock_timestamp() AND applied_at IS NULL FOR UPDATE`, in.PlanID, current(c).ID).Scan(&raw) != nil {
			c.JSON(409, gin.H{"error": "План устарел или уже применён. Рассчитайте заново"})
			return
		}
		var items []assignment
		if json.Unmarshal(raw, &items) != nil || len(items) == 0 || len(items) > 50 {
			c.Status(500)
			return
		}
		if err = applyAssignments(ctx, tx, items, "plan", ""); err != nil {
			c.JSON(409, gin.H{"error": "План изменился. Рассчитайте заново."})
			return
		}
		if _, err = tx.Exec(ctx, "UPDATE dispatch_plans SET applied_at=now() WHERE id=$1", in.PlanID); err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"assigned": len(items)})
	}
}
