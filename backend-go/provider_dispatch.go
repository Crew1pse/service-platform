package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type providerChoice struct {
	ID   int64  `json:"provider_id"`
	Kind string `json:"provider_kind"`
	Name string `json:"provider_name"`
}

func validProviderPreference(s string) bool {
	switch s {
	case "solo", "team", "company", "any":
		return true
	}
	return false
}

func allowsProvider(preference, kind string) bool {
	return kind != "any" && validProviderPreference(kind) && (preference == "any" || preference == kind)
}

// All offers for the same order/physical worker share rejection history,
// regardless of which organization could supply that worker.
const providerRanking = `ORDER BY CASE WHEN kind='solo' THEN 1 ELSE 0 END,provider_id LIMIT 1`

func chooseProvider(ctx context.Context, tx pgx.Tx, o dispatchOrder, worker int64) (providerChoice, error) {
	var p providerChoice
	e := tx.QueryRow(ctx, `SELECT provider_id,kind,public_name FROM eligible_provider_members
 WHERE executor_id=$1 AND status='active' AND ($2='any' OR kind=$2) `+providerRanking, worker, o.ProviderPreference).Scan(&p.ID, &p.Kind, &p.Name)
	return p, e
}

// The dispatch lock is already held by the caller. Organization writes lock
// their own row; taking a shared lock before rechecking membership synchronizes
// both paths without introducing an opposite lock acquisition order.
func lockProvider(ctx context.Context, tx pgx.Tx, id, worker int64, preference string, allowPaused bool) (providerChoice, error) {
	var p providerChoice
	var org *int64
	if id <= 0 {
		return p, errors.New("Не выбран поставщик")
	}
	if e := tx.QueryRow(ctx, `SELECT organization_id FROM providers WHERE id=$1`, id).Scan(&org); e != nil {
		return p, e
	}
	if org != nil {
		var active int64
		if e := tx.QueryRow(ctx, `SELECT id FROM organizations WHERE id=$1 AND status='active' FOR SHARE`, *org).Scan(&active); e != nil {
			return p, e
		}
	}
	if e := tx.QueryRow(ctx, `SELECT provider_id,kind,public_name FROM eligible_provider_members
 WHERE provider_id=$1 AND executor_id=$2 AND (status='active' OR ($3 AND status='pending'))`, id, worker, allowPaused).Scan(&p.ID, &p.Kind, &p.Name); e != nil {
		return p, e
	}
	if !allowsProvider(preference, p.Kind) {
		return p, errors.New("Тип поставщика не соответствует заказу")
	}
	return p, nil
}

type nearbyMember struct {
	WorkerID int64
	Provider providerChoice
}

// Filter by current shift, qualification, consent and requested supplier type
// *before* taking the nearest 30 physical workers. KNN uses the location GiST
// index; exact route and current busy intervals are evaluated by the planner.
func nearbyMembers(ctx context.Context, db *pgxpool.Pool, o dispatchOrder, now time.Time) ([]nearbyMember, error) {
	codes := []string{}
	for code, skill := range competencySkills {
		if skill == o.Skill {
			codes = append(codes, code)
		}
	}
	rows, e := db.Query(ctx, `
 SELECT a.id,p.provider_id,p.kind,p.public_name
 FROM accounts a
 JOIN LATERAL (
  SELECT provider_id,kind,public_name FROM eligible_provider_members
  WHERE executor_id=a.id AND status='active' AND ($3='any' OR kind=$3)
  `+providerRanking+`
 ) p ON true
 WHERE a.role='executor' AND a.approved AND a.email_verified AND a.online
 AND a.location IS NOT NULL AND a.location_updated_at BETWEEN $1::timestamptz-interval '60 minutes' AND $1::timestamptz+interval '1 minute'
 AND EXISTS(SELECT 1 FROM work_shifts s WHERE s.executor_id=a.id AND s.starts_at<=$1 AND s.ends_at>$1)
 AND (($5='' AND a.skill=$4) OR EXISTS(SELECT 1 FROM worker_competencies wc WHERE wc.executor_id=a.id
  AND (($5='' AND wc.code=ANY($6::text[])) OR ($5<>'' AND wc.code=$5))))
 AND NOT EXISTS(SELECT 1 FROM worker_reservations v WHERE v.worker_id=a.id AND v.planned_start IS NULL)
 AND ST_DWithin(a.location,(SELECT location FROM orders WHERE id=$2),$7)
 AND NOT EXISTS(SELECT 1 FROM dispatch_offers d WHERE d.order_id=$2 AND d.executor_id=a.id AND d.status IN ('declined','expired','cancelled'))
 ORDER BY a.location <-> (SELECT location FROM orders WHERE id=$2),a.id LIMIT 30
 `, now, o.ID, o.ProviderPreference, o.Skill, o.Competency, codes, matchRadiusMeters())
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []nearbyMember{}
	for rows.Next() {
		var m nearbyMember
		if e = rows.Scan(&m.WorkerID, &m.Provider.ID, &m.Provider.Kind, &m.Provider.Name); e != nil {
			return nil, e
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

type workerRoute struct {
	Worker          dispatchWorker
	Gaps            []routeGap
	Available       bool
	ReservedMinutes int
}

// Features and reservations are fetched once for the bounded union of IDs.
// DISTINCT ON selects one active shift deterministically if old data overlaps.
func loadWorkerRoutes(ctx context.Context, db *pgxpool.Pool, ids []int64, now time.Time) (map[int64]workerRoute, error) {
	routes := map[int64]workerRoute{}
	if len(ids) == 0 {
		return routes, nil
	}
	rows, e := db.Query(ctx, strings.Replace(workerSelect, "SELECT a.id", "SELECT DISTINCT ON (a.id) a.id", 1)+" AND a.id=ANY($2::bigint[]) ORDER BY a.id,s.ends_at DESC,s.id", now, ids)
	if e != nil {
		return nil, e
	}
	workers := []dispatchWorker{}
	for rows.Next() {
		w, e := scanDispatchWorker(rows)
		if e != nil {
			rows.Close()
			return nil, e
		}
		workers = append(workers, w)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	schedules, e := reservationsForWorkers(ctx, db, ids)
	if e != nil {
		return nil, e
	}
	for _, w := range workers {
		gaps, ok := routeGaps(now, w, schedules[w.ID])
		routes[w.ID] = workerRoute{Worker: w, Gaps: gaps, Available: ok, ReservedMinutes: reservedMinutes(schedules[w.ID])}
	}
	return routes, nil
}

// All organization membership edits run under the organization row lock.
// Do not let a roster change invalidate an outstanding engagement.
func ensureNoProviderJobs(ctx context.Context, tx pgx.Tx, org, team, worker, provider int64) error {
	var busy bool
	e := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM orders o JOIN providers p ON p.id=o.provider_id
 WHERE p.organization_id=$1 AND ($2=0 OR p.team_id=$2) AND ($3=0 OR o.executor_id=$3) AND ($4=0 OR p.id=$4)
 AND o.status IN ('offered','accepted','on_the_way','arrived','in_progress','awaiting_confirmation'))
 OR EXISTS(SELECT 1 FROM crew_attempts ca JOIN providers p ON p.id=ca.provider_id
 JOIN crew_slots cs ON cs.attempt_id=ca.id
 WHERE p.organization_id=$1 AND ($2=0 OR p.team_id=$2) AND ($3=0 OR cs.worker_id=$3) AND ($4=0 OR p.id=$4)
 AND cs.released_at IS NULL)`, org, team, worker, provider).Scan(&busy)
	if e != nil {
		return e
	}
	if busy {
		return orgConflict("Сначала завершите или снимите действующие заказы поставщика")
	}
	return nil
}
