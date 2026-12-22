package main

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
)

func createOrganization(ctx context.Context, tx pgx.Tx, a account, kind, raw string) (int64, error) {
	if a.Role == "admin" || (kind == "independent_team" && a.Role != "executor") {
		return 0, orgDenied()
	}
	if kind != "company" && kind != "independent_team" {
		return 0, orgBad("Неизвестный тип организации")
	}
	name, e := orgName(raw)
	if e != nil {
		return 0, e
	}
	var id, team int64
	if e = tx.QueryRow(ctx, `INSERT INTO organizations(kind,name,created_by) VALUES($1,$2,$3) RETURNING id`, kind, name, a.ID).Scan(&id); e != nil {
		return 0, e
	}
	if _, e = tx.Exec(ctx, `INSERT INTO organization_members(organization_id,organization_kind,account_id,role) VALUES($1,$2,$3,'owner')`, id, kind, a.ID); e != nil {
		return 0, e
	}
	if kind == "company" {
		_, e = tx.Exec(ctx, `INSERT INTO providers(kind,organization_id,public_name) VALUES('company',$1,$2)`, id, name)
	} else {
		e = tx.QueryRow(ctx, `INSERT INTO teams(organization_id,organization_kind,name) VALUES($1,$2,$3) RETURNING id`, id, kind, name).Scan(&team)
		if e == nil {
			_, e = tx.Exec(ctx, `INSERT INTO team_members(organization_id,team_id,master_id,role) VALUES($1,$2,$3,'leader')`, id, team, a.ID)
		}
		if e == nil {
			_, e = tx.Exec(ctx, `INSERT INTO providers(kind,organization_id,team_id,public_name) VALUES('team',$1,$2,$3)`, id, team, name)
		}
	}
	if e != nil {
		return 0, e
	}
	return id, orgAudit(ctx, tx, id, a.ID, "created", id)
}
func scanOrg(r pgx.Rows) (orgView, error) {
	var o orgView
	e := r.Scan(&o.ID, &o.Kind, &o.Name, &o.Role, &o.Status)
	return o, e
}
func scanMember(r pgx.Rows) (orgMember, error) {
	var m orgMember
	e := r.Scan(&m.ID, &m.Name, &m.Email, &m.Role, &m.Skill, &m.AccountRole)
	return m, e
}
func scanInvite(r pgx.Rows) (orgInvite, error) {
	var i orgInvite
	e := r.Scan(&i.ID, &i.OrganizationID, &i.Name, &i.Role, &i.Email)
	return i, e
}
func scanOrgTeam(r pgx.Rows) (orgTeam, error) {
	var t orgTeam
	e := r.Scan(&t.ID, &t.Name, &t.MemberCount)
	return t, e
}

func listOrganizations(ctx context.Context, tx pgx.Tx, a account, after int64, admin bool) (orgPage[orgView], error) {
	var rows pgx.Rows
	var e error
	if admin {
		rows, e = tx.Query(ctx, `SELECT id,kind,name,'' AS role,status FROM organizations WHERE id>$1 ORDER BY id LIMIT 31`, after)
	} else {
		rows, e = tx.Query(ctx, `SELECT o.id,o.kind,o.name,m.role,o.status FROM organization_members m JOIN organizations o ON o.id=m.organization_id WHERE m.account_id=$1 AND m.status='active' AND o.status='active' AND o.id>$2 ORDER BY o.id LIMIT 31`, a.ID, after)
	}
	return orgRows(rows, e, scanOrg, func(o orgView) int64 { return o.ID })
}
func organizationDetails(ctx context.Context, tx pgx.Tx, o orgView) (orgView, error) {
	e := tx.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM organization_members WHERE organization_id=$1 AND status='active'),
 (SELECT count(*) FROM teams WHERE organization_id=$1 AND status='active'),
 COALESCE((SELECT status FROM providers WHERE organization_id=$1 ORDER BY id LIMIT 1),'pending')`, o.ID).Scan(&o.MemberCount, &o.TeamCount, &o.ProviderStatus)
	return o, e
}
func listOrgMembers(ctx context.Context, tx pgx.Tx, o orgView, after int64) (orgPage[orgMember], error) {
	rows, e := tx.Query(ctx, `SELECT a.id,a.name,CASE WHEN $3 THEN a.email ELSE '' END,m.role,a.skill,a.role
 FROM organization_members m JOIN accounts a ON a.id=m.account_id WHERE m.organization_id=$1 AND m.status='active' AND a.id>$2 ORDER BY a.id LIMIT 31`, o.ID, after, orgCanManage(o.Role))
	return orgRows(rows, e, scanMember, func(m orgMember) int64 { return m.ID })
}
func listOrgInvites(ctx context.Context, tx pgx.Tx, actor, organization, after int64, independent bool) (orgPage[orgInvite], error) {
	rows, e := tx.Query(ctx, `SELECT i.id,o.id,CASE WHEN $2=0 THEN o.name ELSE a.name END,i.role,CASE WHEN $2=0 THEN '' ELSE a.email END
 FROM organization_invites i JOIN organizations o ON o.id=i.organization_id JOIN accounts a ON a.id=i.invited_account_id
 WHERE i.status='pending' AND i.expires_at>now() AND o.status='active' AND i.id>$3
 AND (($2=0 AND i.invited_account_id=$1) OR ($2<>0 AND i.organization_id=$2))
 AND (NOT $4 OR o.kind='independent_team') ORDER BY i.id LIMIT 31`, actor, organization, after, independent)
	return orgRows(rows, e, scanInvite, func(i orgInvite) int64 { return i.ID })
}
func inviteOrganization(ctx context.Context, tx pgx.Tx, a account, o orgView, raw, role string) (int64, error) {
	if !orgCanManage(o.Role) || (o.Role == "manager" && role != "master") {
		return 0, orgDenied()
	}
	if !orgMemberRole(role, o.Kind) {
		return 0, orgBad("Некорректная роль")
	}
	email, ok := normalizedEmail(raw)
	if !ok {
		return 0, orgBad("Укажите корректный email")
	}
	var target int64
	e := tx.QueryRow(ctx, `SELECT id FROM accounts WHERE email=$1 AND email_verified AND approved AND role<>'admin' AND ($2<>'master' OR role='executor')`, email, role).Scan(&target)
	if errors.Is(e, pgx.ErrNoRows) {
		return 0, orgBad("Нет подходящего подтверждённого аккаунта")
	}
	if e != nil {
		return 0, e
	}
	var member bool
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM organization_members WHERE organization_id=$1 AND account_id=$2 AND status='active')`, o.ID, target).Scan(&member); e != nil {
		return 0, e
	}
	if member {
		return 0, orgConflict("Пользователь уже состоит в организации")
	}
	if _, e = tx.Exec(ctx, `UPDATE organization_invites SET status='expired',decided_at=now() WHERE organization_id=$1 AND invited_account_id=$2 AND status='pending' AND expires_at<=now()`, o.ID, target); e != nil {
		return 0, e
	}
	var id int64
	if e = tx.QueryRow(ctx, `INSERT INTO organization_invites(organization_id,organization_kind,invited_account_id,invited_by,role) VALUES($1,$2,$3,$4,$5) RETURNING id`, o.ID, o.Kind, target, a.ID, role).Scan(&id); e != nil {
		return 0, e
	}
	if _, e = tx.Exec(ctx, `INSERT INTO notifications(account_id,kind,entity_id,message) VALUES($1,'organization',$2,$3)`, target, id, "Приглашение в организацию: "+o.Name); e != nil {
		return 0, e
	}
	return id, orgAudit(ctx, tx, o.ID, a.ID, "invited", id)
}
func decideOrganizationInvite(ctx context.Context, tx pgx.Tx, a account, invite int64, accept, independent bool) error {
	var id int64
	if e := tx.QueryRow(ctx, `SELECT organization_id FROM organization_invites WHERE id=$1 AND invited_account_id=$2 AND status='pending' AND expires_at>now()`, invite, a.ID).Scan(&id); e != nil {
		return e
	}
	o, e := orgLock(ctx, tx, id, true)
	if e != nil {
		return e
	}
	if independent && o.Kind != "independent_team" {
		return orgMissing()
	}
	var role string
	if e = tx.QueryRow(ctx, `SELECT role FROM organization_invites WHERE id=$1 AND invited_account_id=$2 AND organization_id=$3 AND status='pending' AND expires_at>now() FOR UPDATE`, invite, a.ID, id).Scan(&role); e != nil {
		return e
	}
	status := "declined"
	if accept {
		if a.Role == "admin" || (role == "master" && a.Role != "executor") {
			return orgDenied()
		}
		tag, e := tx.Exec(ctx, `INSERT INTO organization_members(organization_id,organization_kind,account_id,role) VALUES($1,$2,$3,$4)
  ON CONFLICT(organization_id,account_id) DO UPDATE SET status='active',role=EXCLUDED.role,joined_at=now(),updated_at=now() WHERE organization_members.status='left'`, id, o.Kind, a.ID, role)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return orgConflict("Вы уже участник организации")
		}
		if o.Kind == "independent_team" {
			if _, e = tx.Exec(ctx, `INSERT INTO team_members(organization_id,team_id,master_id,role) SELECT organization_id,id,$2,'member' FROM teams WHERE organization_id=$1 AND status='active'
   ON CONFLICT(team_id,master_id) DO UPDATE SET status='active',role='member',joined_at=now()`, id, a.ID); e != nil {
				return e
			}
		}
		status = "accepted"
	}
	if _, e = tx.Exec(ctx, `UPDATE organization_invites SET status=$2,decided_at=now() WHERE id=$1`, invite, status); e != nil {
		return e
	}
	return orgAudit(ctx, tx, id, a.ID, status, invite)
}
func removeOrgMember(ctx context.Context, tx pgx.Tx, o orgView, actor, target int64) error {
	if e := ensureNoProviderJobs(ctx, tx, o.ID, 0, target, 0); e != nil {
		return e
	}

	tag, e := tx.Exec(ctx, `UPDATE organization_members SET status='left',updated_at=now() WHERE organization_id=$1 AND account_id=$2 AND status='active' AND role<>'owner'`, o.ID, target)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return orgMissing()
	}
	if _, e = tx.Exec(ctx, `UPDATE team_members SET status='left' WHERE organization_id=$1 AND master_id=$2 AND status='active'`, o.ID, target); e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `UPDATE organization_invites SET status='revoked',decided_at=now() WHERE organization_id=$1 AND invited_by=$2 AND status='pending'`, o.ID, target); e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `UPDATE provider_consents SET enabled=false,updated_at=now() WHERE organization_id=$1 AND executor_id=$2`, o.ID, target); e != nil {
		return e
	}
	return orgAudit(ctx, tx, o.ID, actor, "member_left", target)
}
func archiveOrganization(ctx context.Context, tx pgx.Tx, o orgView, actor int64) error {
	if o.Role != "owner" {
		return orgDenied()
	}
	if e := ensureNoProviderJobs(ctx, tx, o.ID, 0, 0, 0); e != nil {
		return e
	}
	var others bool
	if e := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM organization_members WHERE organization_id=$1 AND status='active' AND role<>'owner')`, o.ID).Scan(&others); e != nil {
		return e
	}
	if others {
		return orgConflict("Сначала исключите остальных участников")
	}
	for _, q := range []string{
		`UPDATE organization_invites SET status='revoked',decided_at=now() WHERE organization_id=$1 AND status='pending'`,
		`UPDATE team_members SET status='left' WHERE organization_id=$1 AND status='active'`,
		`UPDATE organization_members SET status='left',updated_at=now() WHERE organization_id=$1 AND status='active'`,
		`UPDATE teams SET status='archived' WHERE organization_id=$1`,
		`UPDATE providers SET status='archived' WHERE organization_id=$1`,
		`UPDATE organizations SET status='archived',archived_at=now() WHERE id=$1`,
	} {
		if _, e := tx.Exec(ctx, q, o.ID); e != nil {
			return e
		}
	}
	return orgAudit(ctx, tx, o.ID, actor, "archived", o.ID)
}
