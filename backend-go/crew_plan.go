package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type crewCandidate struct {
	ProviderID int64         `json:"provider_id"`
	WorkerID   int64         `json:"worker_id"`
	Earliest   int64         `json:"earliest"`
	Latest     int64         `json:"latest"`
	Rating     int           `json:"rating"`
	ETA        int           `json:"eta_minutes"`
	Load       int           `json:"reserved_minutes"`
	Name       string        `json:"-"`
	Skills     []string      `json:"skills"`
	Windows    []startWindow `json:"windows,omitempty"`
}

type crewPlan struct {
	ProviderID int64   `json:"provider_id"`
	WorkerIDs  []int64 `json:"worker_ids"`
	Start      int64   `json:"start"`
	Score      int     `json:"score"`
}

type crewReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// Candidates must be physically free, consent to the same active provider,
// have an active shift and the requested qualification. Shortlist before
// optimization to bound work independently of the size of the marketplace.
func crewCandidates(ctx context.Context, db crewReader, r crewRequest, now time.Time, provider int64, ids []int64) ([]crewCandidate, error) {
	// Limit each distinct specialty independently instead of letting the
	// nearest 500 generalists hide a scarce electrician or plumber.
	categories := []string{}
	for _, skill := range r.RequiredSkills {
		if !slices.Contains(categories, skill) {
			categories = append(categories, skill)
		}
	}
	if len(categories) == 0 {
		return nil, fmt.Errorf("crew request has no position requirements")
	}
	limit := 500 / len(categories)
	type candidateKey struct{ provider, worker int64 }
	unique := map[candidateKey]crewCandidate{}
	for _, skill := range categories {
		rows, err := crewCandidatesForSkill(ctx, db, r, now, provider, ids, skill, limit)
		if err != nil {
			return nil, err
		}
		for _, c := range rows {
			unique[candidateKey{c.ProviderID, c.WorkerID}] = c
		}
	}
	out := make([]crewCandidate, 0, len(unique))
	for _, c := range unique {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProviderID != out[j].ProviderID {
			return out[i].ProviderID < out[j].ProviderID
		}
		return out[i].WorkerID < out[j].WorkerID
	})
	return out, nil
}

func crewCandidatesForSkill(ctx context.Context, db crewReader, r crewRequest, now time.Time, provider int64, ids []int64, skill string, limit int) ([]crewCandidate, error) {
	codes := []string{}
	for code, category := range competencySkills {
		if category == skill {
			codes = append(codes, code)
		}
	}
	rows, err := db.Query(ctx, `
SELECT p.provider_id,a.id,a.name,
 (SELECT round((COALESCE(sum(r.rating*20),0)+a.rating*3)::numeric/(count(*)+3))::integer FROM order_reviews r WHERE r.executor_id=a.id),
 ST_Y(a.location::geometry),ST_X(a.location::geometry),s.starts_at,s.ends_at,a.skill,
 ARRAY(SELECT wc.code FROM worker_competencies wc WHERE wc.executor_id=a.id)
FROM eligible_provider_members p
JOIN accounts a ON a.id=p.executor_id
JOIN LATERAL (
 SELECT starts_at,ends_at FROM work_shifts WHERE executor_id=a.id AND starts_at<=$1 AND ends_at>$1
 ORDER BY ends_at DESC,id LIMIT 1
) s ON true
WHERE p.status='active' AND p.kind=$2 AND ($3::bigint=0 OR p.provider_id=$3)
 AND (cardinality($4::bigint[])=0 OR a.id=ANY($4::bigint[]))
 AND a.online AND a.location IS NOT NULL AND a.location_updated_at BETWEEN $1::timestamptz-interval '60 minutes' AND $1::timestamptz+interval '1 minute'
 AND (a.skill=$5 OR EXISTS(SELECT 1 FROM worker_competencies wc WHERE wc.executor_id=a.id AND wc.code=ANY($6::text[])))
 AND NOT EXISTS(SELECT 1 FROM worker_reservations v WHERE v.worker_id=a.id AND v.planned_start IS NULL)
 AND NOT EXISTS(SELECT 1 FROM crew_slots cs JOIN crew_attempts ca ON ca.id=cs.attempt_id
   WHERE ca.request_id=$7 AND cs.worker_id=a.id AND (cs.status='declined' OR (ca.release_cause='timeout' AND cs.status='pending')))
 AND ST_DWithin(a.location,ST_SetSRID(ST_MakePoint($8,$9),4326)::geography,$11)
 ORDER BY a.location <-> ST_SetSRID(ST_MakePoint($8,$9),4326)::geography,p.provider_id,a.id LIMIT $10
`, now, r.ProviderKind, provider, ids, skill, codes, r.ID, r.Longitude, r.Latitude, limit, matchRadiusMeters())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type seed struct {
		candidate crewCandidate
		worker    dispatchWorker
	}
	seeds := []seed{}
	idsForCalendar := []int64{}
	seen := map[int64]bool{}
	for rows.Next() {
		var c crewCandidate
		var w dispatchWorker
		var competencies []string
		if err = rows.Scan(&c.ProviderID, &c.WorkerID, &c.Name, &c.Rating, &w.Location.Lat, &w.Location.Lon, &w.ShiftStart, &w.ShiftEnd, &w.Skill, &competencies); err != nil {
			return nil, err
		}
		c.Skills = []string{}
		if validSkill(w.Skill) {
			c.Skills = append(c.Skills, w.Skill)
		}
		for _, code := range competencies {
			if category, ok := competencySkills[code]; ok && !slices.Contains(c.Skills, category) {
				c.Skills = append(c.Skills, category)
			}
		}
		sort.Strings(c.Skills)
		seeds = append(seeds, seed{c, w})
		if !seen[c.WorkerID] {
			idsForCalendar = append(idsForCalendar, c.WorkerID)
			seen[c.WorkerID] = true
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	calendars, err := reservationsForWorkers(ctx, db, idsForCalendar)
	if err != nil {
		return nil, err
	}
	out := []crewCandidate{}
	for _, s := range seeds {
		c, w := s.candidate, s.worker
		items := calendars[c.WorkerID]
		gaps, ok := routeGaps(now, w, items)
		if !ok {
			continue
		}
		slots := gapSlots(now, r.WindowStart, earlier(w.ShiftEnd, r.WindowEnd), r.Duration, gaps, point{r.Latitude, r.Longitude}, offerTimeout()+2*time.Minute, estimatedTravel)
		if len(slots) == 0 {
			continue
		}
		c.Load = reservedMinutes(items)
		c.ETA = slots[0].ETA
		c.Windows = make([]startWindow, 0, len(slots))
		for _, slot := range slots {
			c.Windows = append(c.Windows, startWindow{slot.Start.Unix(), slot.Latest.Unix()})
		}
		c.Earliest = c.Windows[0].Earliest
		c.Latest = c.Windows[len(c.Windows)-1].Latest
		out = append(out, c)
	}
	return out, nil
}

// Penalize already reserved time without making a busy master ineligible.
// This keeps the score in an integer range and identical to Python.
func crewCandidateScore(c crewCandidate) int {
	return 2*c.Rating - c.ETA - min(600, max(0, c.Load))/10
}

func crewWindowContains(c crewCandidate, start int64) bool {
	if len(c.Windows) == 0 {
		return c.Earliest <= start && start <= c.Latest
	}
	for _, window := range c.Windows {
		if window.Earliest <= start && start <= window.Latest {
			return true
		}
	}
	return false
}

// A refreshed shortlist may shift the earliest feasible common appointment.
// Only a time inside every member's actual windows is acceptable.
func commonCrewStart(candidates []crewCandidate, notBefore int64) (int64, bool) {
	points := []int64{notBefore}
	for _, c := range candidates {
		if len(c.Windows) == 0 {
			points = append(points, c.Earliest)
		}
		for _, w := range c.Windows {
			points = append(points, w.Earliest)
		}
	}
	sort.Slice(points, func(i, j int) bool { return points[i] < points[j] })
	for _, start := range points {
		if start < notBefore {
			continue
		}
		fits := true
		for _, c := range candidates {
			if !crewWindowContains(c, start) {
				fits = false
				break
			}
		}
		if fits {
			return start, true
		}
	}
	return 0, false
}

func validCrewPlan(p crewPlan, requirements []string, candidates []crewCandidate) bool {
	size := len(requirements)
	if p.ProviderID <= 0 || p.Start <= 0 || len(p.WorkerIDs) != size || size < 2 || size > 4 {
		return false
	}
	matched := make(map[int64]bool, size)
	score := 0
	for pos, id := range p.WorkerIDs {
		if matched[id] {
			return false
		}
		found := false
		for _, c := range candidates {
			if c.ProviderID == p.ProviderID && c.WorkerID == id && crewWindowContains(c, p.Start) && slices.Contains(c.Skills, requirements[pos]) {
				score += crewCandidateScore(c)
				found = true
				break
			}
		}
		if !found {
			return false
		}
		matched[id] = true
	}
	return score == p.Score
}

func askCrewPlanner(ctx context.Context, requirements []string, candidates []crewCandidate) (*crewPlan, error) {
	size := len(requirements)
	if len(candidates) < size {
		return nil, nil
	}
	body, err := json.Marshal(struct {
		Size         int             `json:"size"`
		Candidates   []crewCandidate `json:"candidates"`
		Requirements []string        `json:"requirements"`
	}{size, candidates, requirements})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(os.Getenv("OPTIMIZER_URL"), "/")+"/internal/crew-plan", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var plan *crewPlan
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("crew optimizer returned HTTP %d", resp.StatusCode)
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&plan); err != nil {
		return nil, err
	}
	if plan != nil && !validCrewPlan(*plan, requirements, candidates) {
		return nil, fmt.Errorf("invalid crew optimizer response")
	}
	return plan, nil
}
