package main

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func orgTeamID(ctx context.Context, tx pgx.Tx, c *gin.Context, o orgView) (int64, error) {
	id, e := orgID(c, "teamId")
	if e != nil {
		return 0, e
	}
	e = tx.QueryRow(ctx, `SELECT id FROM teams WHERE organization_id=$1 AND id=$2 AND status='active'`, o.ID, id).Scan(&id)
	return id, e
}
func organizationTeamRoutes(g *gin.RouterGroup, db *pgxpool.Pool) {
	g.GET("/:orgId/teams", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		rows, e := tx.Query(ctx, `SELECT t.id,t.name,(SELECT count(*) FROM team_members m WHERE m.team_id=t.id AND m.status='active') FROM teams t WHERE t.organization_id=$1 AND t.status='active' AND t.id>$2 ORDER BY t.id LIMIT 31`, o.ID, after)
		p, e := orgRows(rows, e, scanOrgTeam, func(t orgTeam) int64 { return t.ID })
		return 200, p, e
	}))
	canEdit := func(o orgView) bool { return o.Kind == "company" && orgCanManage(o.Role) }
	g.POST("/:orgId/teams", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !canEdit(o) {
			return 0, nil, orgDenied()
		}
		var in struct {
			Name string `json:"name"`
		}
		if c.ShouldBindJSON(&in) != nil {
			return 0, nil, orgBad("Укажите название")
		}
		name, e := orgName(in.Name)
		if e != nil {
			return 0, nil, e
		}
		var id int64
		if e = tx.QueryRow(ctx, `INSERT INTO teams(organization_id,organization_kind,name) VALUES($1,$2,$3) RETURNING id`, o.ID, o.Kind, name).Scan(&id); e != nil {
			return 0, nil, e
		}
		if _, e = tx.Exec(ctx, `INSERT INTO providers(kind,organization_id,team_id,public_name) VALUES('team',$1,$2,$3)`, o.ID, id, name); e != nil {
			return 0, nil, e
		}
		return orgCreated(id, orgAudit(ctx, tx, o.ID, a.ID, "team_created", id))
	}))
	g.DELETE("/:orgId/teams/:teamId", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !canEdit(o) {
			return 0, nil, orgDenied()
		}
		id, e := orgTeamID(ctx, tx, c, o)
		if e != nil {
			return 0, nil, e
		}
		if e = ensureNoProviderJobs(ctx, tx, o.ID, id, 0, 0); e != nil {
			return 0, nil, e
		}
		for _, q := range []string{`UPDATE provider_consents SET enabled=false,updated_at=now() WHERE provider_id IN (SELECT id FROM providers WHERE team_id=$1)`, `UPDATE team_members SET status='left' WHERE team_id=$1 AND status='active'`, `UPDATE providers SET status='archived' WHERE team_id=$1`, `UPDATE teams SET status='archived' WHERE id=$1`} {
			if _, e = tx.Exec(ctx, q, id); e != nil {
				return 0, nil, e
			}
		}
		return orgOK(orgAudit(ctx, tx, o.ID, a.ID, "team_archived", id))
	}))
	g.GET("/:orgId/teams/:teamId/members", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		id, e := orgTeamID(ctx, tx, c, o)
		if e != nil {
			return 0, nil, e
		}
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		rows, e := tx.Query(ctx, `SELECT a.id,a.name,CASE WHEN $4 THEN a.email ELSE '' END,m.role,a.skill,a.role FROM team_members m JOIN accounts a ON a.id=m.master_id JOIN organization_members om ON om.organization_id=m.organization_id AND om.account_id=a.id WHERE m.team_id=$1 AND m.organization_id=$2 AND m.status='active' AND om.status='active' AND a.id>$3 ORDER BY a.id LIMIT 31`, id, o.ID, after, orgCanManage(o.Role))
		p, e := orgRows(rows, e, scanMember, func(m orgMember) int64 { return m.ID })
		return 200, p, e
	}))
	g.POST("/:orgId/teams/:teamId/members", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !canEdit(o) {
			return 0, nil, orgDenied()
		}
		id, e := orgTeamID(ctx, tx, c, o)
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Email string `json:"email"`
			Role  string `json:"role"`
		}
		if c.ShouldBindJSON(&in) != nil || (in.Role != "leader" && in.Role != "member") {
			return 0, nil, orgBad("Некорректная роль в бригаде")
		}
		email, ok := normalizedEmail(in.Email)
		if !ok {
			return 0, nil, orgBad("Укажите корректный email")
		}
		var master int64
		e = tx.QueryRow(ctx, `SELECT a.id FROM accounts a JOIN organization_members m ON m.account_id=a.id WHERE a.email=$1 AND m.organization_id=$2 AND m.status='active' AND a.role='executor' AND a.email_verified AND a.approved`, email, o.ID).Scan(&master)
		if errors.Is(e, pgx.ErrNoRows) {
			return 0, nil, orgBad("Сначала добавьте подтверждённого мастера в организацию")
		}
		if e != nil {
			return 0, nil, e
		}
		if _, e = tx.Exec(ctx, `INSERT INTO team_members(organization_id,team_id,master_id,role) VALUES($1,$2,$3,$4)
  ON CONFLICT(team_id,master_id) DO UPDATE SET status='active',role=EXCLUDED.role,joined_at=now()`, o.ID, id, master, in.Role); e != nil {
			return 0, nil, e
		}
		return orgOK(orgAudit(ctx, tx, o.ID, a.ID, "team_member_saved", master))
	}))
	g.DELETE("/:orgId/teams/:teamId/members/:memberId", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !canEdit(o) {
			return 0, nil, orgDenied()
		}
		id, e := orgTeamID(ctx, tx, c, o)
		if e != nil {
			return 0, nil, e
		}
		master, e := orgID(c, "memberId")
		if e != nil {
			return 0, nil, e
		}
		if e = ensureNoProviderJobs(ctx, tx, o.ID, id, master, 0); e != nil {
			return 0, nil, e
		}
		tag, e := tx.Exec(ctx, `UPDATE team_members SET status='left' WHERE team_id=$1 AND master_id=$2 AND status='active'`, id, master)
		if e != nil {
			return 0, nil, e
		}
		if tag.RowsAffected() != 1 {
			return 0, nil, orgMissing()
		}
		if _, e = tx.Exec(ctx, `UPDATE provider_consents SET enabled=false,updated_at=now() WHERE executor_id=$2 AND provider_id IN (SELECT id FROM providers WHERE team_id=$1)`, id, master); e != nil {
			return 0, nil, e
		}
		return orgOK(orgAudit(ctx, tx, o.ID, a.ID, "team_member_removed", master))
	}))
}
