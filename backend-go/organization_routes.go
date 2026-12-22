package main

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func organizationRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	g := api.Group("/organizations")
	g.GET("", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		p, e := listOrganizations(ctx, tx, a, after, false)
		return 200, p, e
	}))
	g.POST("", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		var in struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		}
		if c.ShouldBindJSON(&in) != nil {
			return 0, nil, orgBad("Проверьте данные")
		}
		return orgCreated(createOrganization(ctx, tx, a, in.Kind, in.Name))
	}))
	g.GET("/invitations", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		p, e := listOrgInvites(ctx, tx, a.ID, 0, after, false)
		return 200, p, e
	}))
	decision := func(legacy bool) gin.HandlerFunc {
		return orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
			if legacy && a.Role != "executor" {
				return 0, nil, orgDenied()
			}
			id, e := orgID(c, "inviteId")
			if e != nil {
				return 0, nil, e
			}
			var in struct {
				Accept *bool `json:"accept"`
			}
			if c.ShouldBindJSON(&in) != nil || in.Accept == nil {
				return 0, nil, orgBad("Выберите решение")
			}
			return orgOK(decideOrganizationInvite(ctx, tx, a, id, *in.Accept, legacy))
		})
	}
	g.POST("/invitations/:inviteId/decision", decision(false))
	g.GET("/:orgId", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		o, e := organizationDetails(ctx, tx, o)
		return 200, o, e
	}))
	g.PATCH("/:orgId", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if o.Role != "owner" {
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
		if _, e = tx.Exec(ctx, `UPDATE organizations SET name=$2 WHERE id=$1`, o.ID, name); e != nil {
			return 0, nil, e
		}
		if o.Kind == "independent_team" {
			if _, e = tx.Exec(ctx, `UPDATE teams SET name=$2 WHERE organization_id=$1 AND status='active'`, o.ID, name); e != nil {
				return 0, nil, e
			}
		}
		if _, e = tx.Exec(ctx, `UPDATE providers SET public_name=$2 WHERE organization_id=$1 AND ($3='independent_team' OR kind='company') AND status<>'archived'`, o.ID, name, o.Kind); e != nil {
			return 0, nil, e
		}
		return orgOK(orgAudit(ctx, tx, o.ID, a.ID, "renamed", o.ID))
	}))
	g.GET("/:orgId/members", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		p, e := listOrgMembers(ctx, tx, o, after)
		return 200, p, e
	}))
	g.GET("/:orgId/invitations", orgScoped(db, false, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !orgCanManage(o.Role) {
			return 0, nil, orgDenied()
		}
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		p, e := listOrgInvites(ctx, tx, a.ID, o.ID, after, false)
		return 200, p, e
	}))
	g.POST("/:orgId/invitations", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		var in struct {
			Email string `json:"email"`
			Role  string `json:"role"`
		}
		if c.ShouldBindJSON(&in) != nil {
			return 0, nil, orgBad("Проверьте данные")
		}
		return orgCreated(inviteOrganization(ctx, tx, a, o, in.Email, in.Role))
	}))
	g.DELETE("/:orgId/invitations/:inviteId", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if !orgCanManage(o.Role) {
			return 0, nil, orgDenied()
		}
		id, e := orgID(c, "inviteId")
		if e != nil {
			return 0, nil, e
		}
		tag, e := tx.Exec(ctx, `UPDATE organization_invites SET status='revoked',decided_at=now() WHERE id=$1 AND organization_id=$2 AND status='pending' AND ($3='owner' OR role='master')`, id, o.ID, o.Role)
		if e != nil {
			return 0, nil, e
		}
		if tag.RowsAffected() != 1 {
			return 0, nil, orgMissing()
		}
		return orgOK(orgAudit(ctx, tx, o.ID, a.ID, "invite_revoked", id))
	}))
	g.PATCH("/:orgId/members/:memberId", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if o.Role != "owner" {
			return 0, nil, orgDenied()
		}
		id, e := orgID(c, "memberId")
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Role string `json:"role"`
		}
		if c.ShouldBindJSON(&in) != nil || !orgMemberRole(in.Role, o.Kind) {
			return 0, nil, orgBad("Некорректная роль")
		}
		tag, e := tx.Exec(ctx, `UPDATE organization_members m SET role=$3,updated_at=now() FROM accounts a WHERE m.organization_id=$1 AND m.account_id=$2 AND m.account_id=a.id AND m.status='active' AND m.role<>'owner' AND ($3<>'master' OR a.role='executor')`, o.ID, id, in.Role)
		if e != nil {
			return 0, nil, e
		}
		if tag.RowsAffected() != 1 {
			return 0, nil, orgMissing()
		}
		return orgOK(orgAudit(ctx, tx, o.ID, a.ID, "role_changed", id))
	}))
	g.DELETE("/:orgId/members/:memberId", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if o.Role != "owner" {
			return 0, nil, orgDenied()
		}
		id, e := orgID(c, "memberId")
		if e != nil {
			return 0, nil, e
		}
		return orgOK(removeOrgMember(ctx, tx, o, a.ID, id))
	}))
	g.POST("/:orgId/leave", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		if o.Role == "owner" {
			return 0, nil, orgConflict("Владелец может архивировать организацию")
		}
		return orgOK(removeOrgMember(ctx, tx, o, a.ID, a.ID))
	}))
	g.POST("/:orgId/archive", orgScoped(db, true, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account, o orgView) (int, any, error) {
		return orgOK(archiveOrganization(ctx, tx, o, a.ID))
	}))
	organizationTeamRoutes(g, db)
	orgProviderRoutes(g, db)
	api.GET("/admin/organizations", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		if a.Role != "admin" {
			return 0, nil, orgDenied()
		}
		after, e := orgCursor(c)
		if e != nil {
			return 0, nil, e
		}
		p, e := listOrganizations(ctx, tx, a, after, true)
		return 200, p, e
	}))
	api.POST("/team/invites/:inviteId/decision", decision(true))
}
