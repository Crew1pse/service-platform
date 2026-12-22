package main

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func independentOrganization(ctx context.Context, tx pgx.Tx, a account, write bool) (orgView, error) {
	if a.Role != "executor" {
		return orgView{}, orgDenied()
	}
	var id int64
	if e := tx.QueryRow(ctx, `SELECT organization_id FROM organization_members WHERE account_id=$1 AND organization_kind='independent_team' AND status='active'`, a.ID).Scan(&id); e != nil {
		return orgView{}, e
	}
	return orgAccess(ctx, tx, id, a.ID, write)
}

// Historical API delegates to the same organization records as the new workspace.
func teamsRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/team", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		if a.Role != "executor" {
			return 0, nil, orgDenied()
		}
		o, e := independentOrganization(ctx, tx, a, false)
		var team any
		members := []orgMember{}
		if e == nil {
			var owner int64
			if e = tx.QueryRow(ctx, `SELECT account_id FROM organization_members WHERE organization_id=$1 AND role='owner' AND status='active'`, o.ID).Scan(&owner); e != nil {
				return 0, nil, e
			}
			team = gin.H{"id": o.ID, "owner_id": owner, "name": o.Name}
			rows, e := tx.Query(ctx, `SELECT a.id,a.name,'' AS email,m.role,a.skill,a.role FROM organization_members m JOIN accounts a ON a.id=m.account_id WHERE m.organization_id=$1 AND m.status='active' ORDER BY a.id LIMIT 1000`, o.ID)
			if e != nil {
				return 0, nil, e
			}
			defer rows.Close()
			for rows.Next() {
				m, e := scanMember(rows)
				if e != nil {
					return 0, nil, e
				}
				members = append(members, m)
			}
			if e = rows.Err(); e != nil {
				return 0, nil, e
			}
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return 0, nil, e
		}
		p, e := listOrgInvites(ctx, tx, a.ID, 0, 0, true)
		if e != nil {
			return 0, nil, e
		}
		invites := []gin.H{}
		for _, i := range p.Items {
			invites = append(invites, gin.H{"id": i.ID, "team_id": i.OrganizationID, "name": i.Name})
		}
		return 200, gin.H{"team": team, "members": members, "invites": invites}, nil
	}))
	api.POST("/team", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		var in struct {
			Name string `json:"name"`
		}
		if c.ShouldBindJSON(&in) != nil {
			return 0, nil, orgBad("Укажите название")
		}
		return orgCreated(createOrganization(ctx, tx, a, "independent_team", in.Name))
	}))
	api.POST("/team/invite", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		o, e := independentOrganization(ctx, tx, a, true)
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Email string `json:"email"`
		}
		if c.ShouldBindJSON(&in) != nil {
			return 0, nil, orgBad("Укажите email")
		}
		return orgCreated(inviteOrganization(ctx, tx, a, o, in.Email, "master"))
	}))
	api.POST("/team/leave", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		o, e := independentOrganization(ctx, tx, a, true)
		if e != nil {
			return 0, nil, e
		}
		if o.Role == "owner" {
			return orgOK(archiveOrganization(ctx, tx, o, a.ID))
		}
		return orgOK(removeOrgMember(ctx, tx, o, a.ID, a.ID))
	}))
}
