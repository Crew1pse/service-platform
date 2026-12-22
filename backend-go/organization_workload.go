package main

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type organizationWorkload struct {
	CalculatedAt    time.Time `json:"calculated_at"`
	EligibleWorkers int64     `json:"eligible_workers"`
	ReadyWorkers    int64     `json:"ready_workers"`
	BookedWorkers   int64     `json:"booked_workers"`
	EngagedWorkers  int64     `json:"engaged_workers"`
	SingleJobs      int64     `json:"single_jobs"`
	CrewJobs        int64     `json:"crew_jobs"`
	ReservedMinutes int64     `json:"reserved_person_minutes"`
}

// Aggregate reservations once per physical worker instead of probing the
// mixed reservation view twice for every member. Own jobs remain separate
// because a booked member can be working for a different provider.
const organizationWorkloadSQL = `
 WITH members AS (
  SELECT DISTINCT executor_id FROM eligible_provider_members
  WHERE organization_id=$1 AND status='active'
 ), reserved AS (
  SELECT v.worker_id,bool_or(v.status IN ('on_the_way','arrived','in_progress')) AS engaged
  FROM worker_reservations v JOIN members m ON m.executor_id=v.worker_id
  GROUP BY v.worker_id
 ), availability AS (
  SELECT m.executor_id,a.online AND a.location IS NOT NULL AND
   COALESCE(a.location_updated_at BETWEEN $2::timestamptz-interval '60 minutes' AND $2::timestamptz+interval '1 minute',false)
   AND EXISTS(SELECT 1 FROM work_shifts s WHERE s.executor_id=m.executor_id AND s.starts_at<=$2 AND s.ends_at>$2) AS ready,
   r.worker_id IS NOT NULL AS booked,
   COALESCE(r.engaged,false) AS engaged
  FROM members m JOIN accounts a ON a.id=m.executor_id
  LEFT JOIN reserved r ON r.worker_id=m.executor_id
 ), own_jobs AS (
  SELECT v.source,v.job_id,v.planned_start,v.duration_minutes FROM worker_reservations v
  JOIN orders o ON v.source='order' AND o.id=v.reference_id
  JOIN providers p ON p.id=o.provider_id WHERE p.organization_id=$1
  UNION ALL
  SELECT v.source,v.job_id,v.planned_start,v.duration_minutes FROM worker_reservations v
  JOIN crew_attempts ca ON v.source='crew' AND ca.id=v.reference_id
  JOIN providers p ON p.id=ca.provider_id WHERE p.organization_id=$1
 ), load AS (
  SELECT count(DISTINCT job_id) FILTER(WHERE source='order') AS single_jobs,
   count(DISTINCT job_id) FILTER(WHERE source='crew') AS crew_jobs,
   COALESCE(sum(GREATEST(0,EXTRACT(epoch FROM LEAST(planned_start+duration_minutes*interval '1 minute',$2::timestamptz+interval '24 hours')-
    GREATEST(planned_start,$2::timestamptz))/60)) FILTER(WHERE planned_start IS NOT NULL),0)::bigint AS minutes
  FROM own_jobs
 )
 SELECT count(*),count(*) FILTER(WHERE ready),count(*) FILTER(WHERE booked),count(*) FILTER(WHERE engaged),
 (SELECT single_jobs FROM load),(SELECT crew_jobs FROM load),(SELECT minutes FROM load)
 FROM availability`

// The organization sees aggregate physical availability, not another
// provider's appointments. Multiple consents never multiply people.
func organizationWorkloadRoute(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/organizations/:orgId/workload", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !orgCanManage(o.Role) && o.Role != "dispatcher" {
			return 0, nil, orgDenied()
		}
		now := time.Now().UTC()
		out := organizationWorkload{CalculatedAt: now}
		err := tx.QueryRow(ctx, organizationWorkloadSQL, o.ID, now).Scan(&out.EligibleWorkers, &out.ReadyWorkers, &out.BookedWorkers, &out.EngagedWorkers, &out.SingleJobs, &out.CrewJobs, &out.ReservedMinutes)
		return 200, out, err
	}))
}
