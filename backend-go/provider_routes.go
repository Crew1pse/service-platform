package main

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type organizationProvider struct {
	ID              int64  `json:"id"`
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	CanConsent      bool   `json:"can_consent"`
	Consented       bool   `json:"consented"`
	EligibleWorkers int64  `json:"eligible_workers"`
}

type organizationJob struct {
	ID           int64      `json:"id"`
	Title        string     `json:"title"`
	Status       string     `json:"status"`
	ProviderName string     `json:"provider_name"`
	ProviderKind string     `json:"provider_kind"`
	Executor     string     `json:"executor"`
	PlannedStart *time.Time `json:"planned_start"`
}

// Only the organization members designated by V20 RBAC see the minimal
// operational register. Client contact details and order access remain private.
func orgProviderRoutes(g *gin.RouterGroup, db *pgxpool.Pool) {
	g.GET("/:orgId/providers", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		rows, e := tx.Query(ctx, `SELECT p.id,p.kind,p.public_name,p.status,
  $3 AND (p.kind='company' OR EXISTS(SELECT 1 FROM team_members tm WHERE tm.team_id=p.team_id AND tm.master_id=$2 AND tm.status='active')),
  EXISTS(SELECT 1 FROM provider_consents pc WHERE pc.provider_id=p.id AND pc.executor_id=$2 AND pc.enabled),
  (SELECT count(*) FROM eligible_provider_members em WHERE em.provider_id=p.id)
  FROM providers p WHERE p.organization_id=$1 AND p.status<>'archived' AND p.id>$4 ORDER BY p.id LIMIT 31`, o.ID, a.ID, a.Role == "executor", after)
		page, e := orgRows(rows, e, func(r pgx.Rows) (organizationProvider, error) {
			var p organizationProvider
			e := r.Scan(&p.ID, &p.Kind, &p.Name, &p.Status, &p.CanConsent, &p.Consented, &p.EligibleWorkers)
			return p, e
		}, func(p organizationProvider) int64 { return p.ID })
		return 200, page, e
	}))
	g.PUT("/:orgId/providers/:providerId/status", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !orgCanManage(o.Role) {
			return 0, nil, orgDenied()
		}
		id, e := orgID(c, "providerId")
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Enabled == nil {
			return 0, nil, orgBad("Выберите статус приёма заказов")
		}
		status := "pending"
		var found int64
		if e = tx.QueryRow(ctx, `SELECT id FROM providers WHERE id=$1 AND organization_id=$2 AND status<>'archived'`, id, o.ID).Scan(&found); e != nil {
			return 0, nil, e
		}
		if *in.Enabled {
			var ready bool
			if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eligible_provider_members WHERE provider_id=$1)`, id).Scan(&ready); e != nil {
				return 0, nil, e
			}
			if !ready {
				return 0, nil, orgConflict("Для активации нужен хотя бы один мастер, давший согласие")
			}
			status = "active"
		}
		if _, e = tx.Exec(ctx, `UPDATE providers SET status=$2 WHERE id=$1`, id, status); e != nil {
			return 0, nil, e
		}
		return orgOK(orgAudit(ctx, tx, o.ID, a.ID, "provider_"+status, id))
	}))
	g.PUT("/:orgId/providers/:providerId/consent", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if a.Role != "executor" {
			return 0, nil, orgDenied()
		}
		id, e := orgID(c, "providerId")
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Enabled == nil {
			return 0, nil, orgBad("Выберите согласие")
		}
		var kind string
		var eligible bool
		if e = tx.QueryRow(ctx, `SELECT p.kind,
   (p.kind='company' OR EXISTS(SELECT 1 FROM teams t JOIN team_members tm ON tm.team_id=t.id AND tm.organization_id=t.organization_id
   WHERE t.id=p.team_id AND t.status='active' AND tm.master_id=$3 AND tm.status='active'))
   FROM providers p WHERE p.id=$1 AND p.organization_id=$2 AND p.status<>'archived'`, id, o.ID, a.ID).Scan(&kind, &eligible); e != nil {
			return 0, nil, e
		}
		if !eligible {
			return 0, nil, orgDenied()
		}
		if !*in.Enabled {
			if e = ensureNoProviderJobs(ctx, tx, o.ID, 0, a.ID, id); e != nil {
				return 0, nil, e
			}
		}
		if _, e = tx.Exec(ctx, `INSERT INTO provider_consents(provider_id,organization_id,executor_id,enabled) VALUES($1,$2,$3,$4)
   ON CONFLICT(provider_id,executor_id) DO UPDATE SET enabled=EXCLUDED.enabled,updated_at=now()`, id, o.ID, a.ID, *in.Enabled); e != nil {
			return 0, nil, e
		}
		action := "provider_consent_revoked"
		if *in.Enabled {
			action = "provider_consent_granted"
		}
		return orgOK(orgAudit(ctx, tx, o.ID, a.ID, action, id))
	}))
	g.GET("/:orgId/jobs", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !orgCanManage(o.Role) && o.Role != "dispatcher" {
			return 0, nil, orgDenied()
		}
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		// Current assignments only; declined and returned orders are no longer
		// exposed through this register. Immutable offer history remains in DB.
		rows, e := tx.Query(ctx, `SELECT r.id,r.title,r.status,r.provider_name,r.provider_kind,r.executor,r.planned_start
  FROM orders r JOIN providers p ON p.id=r.provider_id WHERE p.organization_id=$1 AND r.id>$2 ORDER BY r.id LIMIT 31`, o.ID, after)
		page, e := orgRows(rows, e, func(r pgx.Rows) (organizationJob, error) {
			var j organizationJob
			e := r.Scan(&j.ID, &j.Title, &j.Status, &j.ProviderName, &j.ProviderKind, &j.Executor, &j.PlannedStart)
			return j, e
		}, func(j organizationJob) int64 { return j.ID })
		return 200, page, e
	}))
	g.GET("/:orgId/crew-jobs", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !orgCanManage(o.Role) && o.Role != "dispatcher" {
			return 0, nil, orgDenied()
		}
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		// Organization register intentionally omits client identity and address.
		type groupJob struct {
			ID             int64      `json:"id"`
			RequestID      int64      `json:"request_id"`
			ProviderName   string     `json:"provider_name"`
			Status         string     `json:"status"`
			PlannedStart   time.Time  `json:"planned_start"`
			CrewSize       int        `json:"crew_size"`
			Members        []string   `json:"members"`
			RequiredSkills []string   `json:"required_skills"`
			LateAt         *time.Time `json:"late_at"`
		}
		rows, e := tx.Query(ctx, `SELECT ca.id,r.id,ca.provider_name,ca.status,ca.planned_start,r.crew_size,r.required_skills,ca.late_at,
 ARRAY(SELECT cs.worker_name FROM crew_slots cs WHERE cs.attempt_id=ca.id ORDER BY cs.position)
 FROM crew_attempts ca JOIN providers p ON p.id=ca.provider_id JOIN crew_requests r ON r.id=ca.request_id
 WHERE p.organization_id=$1 AND ca.id>$2 AND ca.status NOT IN ('released','cancelled') ORDER BY ca.id LIMIT 31`, o.ID, after)
		page, e := orgRows(rows, e, func(row pgx.Rows) (groupJob, error) {
			var j groupJob
			e := row.Scan(&j.ID, &j.RequestID, &j.ProviderName, &j.Status, &j.PlannedStart, &j.CrewSize, &j.RequiredSkills, &j.LateAt, &j.Members)
			return j, e
		}, func(j groupJob) int64 { return j.ID })
		return 200, page, e
	}))

}
