package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Transitional schema: organization identities use the current V18 accounts.
// Order/offer/settlement tables remain unchanged until the dispatch cutover.
func migrateOrganizations(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
CREATE TABLE IF NOT EXISTS organizations (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 kind text NOT NULL CHECK(kind IN ('independent_team','company')),
 name text NOT NULL CHECK(length(trim(name)) BETWEEN 1 AND 120),
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','archived')),
 created_by bigint NOT NULL REFERENCES accounts(id),
 created_at timestamptz NOT NULL DEFAULT now(),
 archived_at timestamptz,
 legacy_team_id bigint UNIQUE,
 UNIQUE(id,kind),
 CHECK((status='archived')=(archived_at IS NOT NULL))
);
CREATE TABLE IF NOT EXISTS organization_members (
 organization_id bigint NOT NULL,
 organization_kind text NOT NULL,
 account_id bigint NOT NULL REFERENCES accounts(id),
 role text NOT NULL CHECK(role IN ('owner','manager','dispatcher','accountant','master')),
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','left')),
 joined_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(organization_id,account_id),
 FOREIGN KEY(organization_id,organization_kind) REFERENCES organizations(id,kind),
 CHECK(organization_kind<>'independent_team' OR role IN ('owner','master'))
);
CREATE UNIQUE INDEX IF NOT EXISTS organization_one_owner_idx ON organization_members(organization_id) WHERE role='owner' AND status='active';
-- Compatibility with the V18 independent-brigade contract; companies are not limited.
CREATE UNIQUE INDEX IF NOT EXISTS organization_one_independent_idx ON organization_members(account_id) WHERE organization_kind='independent_team' AND status='active';
CREATE INDEX IF NOT EXISTS organization_members_account_idx ON organization_members(account_id,organization_id) WHERE status='active';
CREATE INDEX IF NOT EXISTS organization_members_active_idx ON organization_members(organization_id,account_id) WHERE status='active';

CREATE TABLE IF NOT EXISTS organization_invites (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 organization_id bigint NOT NULL,
 organization_kind text NOT NULL,
 invited_account_id bigint NOT NULL REFERENCES accounts(id),
 invited_by bigint NOT NULL,
 role text NOT NULL CHECK(role IN ('manager','dispatcher','accountant','master')),
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','accepted','declined','expired','revoked')),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL DEFAULT now()+interval '7 days',
 decided_at timestamptz,
 legacy_invite_id bigint UNIQUE,
 CHECK(expires_at>created_at),
 CHECK(organization_kind<>'independent_team' OR role='master'),
 FOREIGN KEY(organization_id,organization_kind) REFERENCES organizations(id,kind),
 FOREIGN KEY(organization_id,invited_by) REFERENCES organization_members(organization_id,account_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS organization_invites_pending_idx ON organization_invites(organization_id,invited_account_id) WHERE status='pending';
CREATE INDEX IF NOT EXISTS organization_invites_inbox_idx ON organization_invites(invited_account_id,id) WHERE status='pending';
CREATE INDEX IF NOT EXISTS organization_invites_org_idx ON organization_invites(organization_id,id) WHERE status='pending';

CREATE TABLE IF NOT EXISTS teams (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 organization_id bigint NOT NULL,
 organization_kind text NOT NULL,
 name text NOT NULL CHECK(length(trim(name)) BETWEEN 1 AND 120),
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','archived')),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(organization_id,id),
 FOREIGN KEY(organization_id,organization_kind) REFERENCES organizations(id,kind)
);
CREATE UNIQUE INDEX IF NOT EXISTS teams_active_name_idx ON teams(organization_id,lower(name)) WHERE status='active';
CREATE UNIQUE INDEX IF NOT EXISTS teams_one_independent_idx ON teams(organization_id) WHERE organization_kind='independent_team' AND status='active';
CREATE INDEX IF NOT EXISTS teams_org_active_idx ON teams(organization_id,id) WHERE status='active';
CREATE TABLE IF NOT EXISTS team_members (
 organization_id bigint NOT NULL,
 team_id bigint NOT NULL,
 master_id bigint NOT NULL REFERENCES accounts(id),
 role text NOT NULL DEFAULT 'member' CHECK(role IN ('leader','member')),
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','left')),
 joined_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(team_id,master_id),
 FOREIGN KEY(organization_id,team_id) REFERENCES teams(organization_id,id),
 FOREIGN KEY(organization_id,master_id) REFERENCES organization_members(organization_id,account_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS teams_one_leader_idx ON team_members(team_id) WHERE role='leader' AND status='active';
CREATE INDEX IF NOT EXISTS team_members_active_idx ON team_members(team_id,master_id) WHERE status='active';
CREATE INDEX IF NOT EXISTS team_members_org_master_idx ON team_members(organization_id,master_id) WHERE status='active';

CREATE TABLE IF NOT EXISTS providers (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 kind text NOT NULL CHECK(kind IN ('solo','team','company')),
 solo_master_id bigint UNIQUE REFERENCES accounts(id),
 organization_id bigint REFERENCES organizations(id),
 team_id bigint UNIQUE,
 company_kind text GENERATED ALWAYS AS (CASE WHEN kind='company' THEN 'company'::text ELSE NULL::text END) STORED,
 public_name text NOT NULL CHECK(length(trim(public_name)) BETWEEN 1 AND 120),
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','active','archived')),
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK((kind='solo' AND solo_master_id IS NOT NULL AND organization_id IS NULL AND team_id IS NULL)
 OR (kind='team' AND solo_master_id IS NULL AND organization_id IS NOT NULL AND team_id IS NOT NULL)
 OR (kind='company' AND solo_master_id IS NULL AND organization_id IS NOT NULL AND team_id IS NULL)),
 FOREIGN KEY(organization_id,team_id) REFERENCES teams(organization_id,id),
 FOREIGN KEY(organization_id,company_kind) REFERENCES organizations(id,kind)
);
CREATE UNIQUE INDEX IF NOT EXISTS providers_one_company_idx ON providers(organization_id) WHERE kind='company';
CREATE INDEX IF NOT EXISTS providers_org_idx ON providers(organization_id,id) WHERE organization_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS organization_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 organization_id bigint NOT NULL REFERENCES organizations(id),
 actor_id bigint NOT NULL REFERENCES accounts(id),
 action text NOT NULL,
 entity_id bigint,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS organization_audit_org_idx ON organization_audit(organization_id,id DESC);

-- Import old independent teams once. Old work_* tables are retained for audit;
-- from now on both APIs operate on the new tables, never on a second roster.
INSERT INTO organizations(kind,name,created_by,created_at,legacy_team_id)
 SELECT 'independent_team',name,owner_id,created_at,id FROM work_teams
 ON CONFLICT(legacy_team_id) DO NOTHING;
INSERT INTO organization_members(organization_id,organization_kind,account_id,role,joined_at)
 SELECT o.id,o.kind,t.owner_id,'owner',t.created_at
 FROM work_teams t JOIN organizations o ON o.legacy_team_id=t.id ON CONFLICT DO NOTHING;
INSERT INTO organization_members(organization_id,organization_kind,account_id,role,joined_at)
 SELECT o.id,o.kind,m.executor_id,'master',t.created_at
 FROM work_team_members m JOIN work_teams t ON t.id=m.team_id JOIN organizations o ON o.legacy_team_id=t.id
 WHERE m.executor_id<>t.owner_id ON CONFLICT DO NOTHING;
INSERT INTO teams(organization_id,organization_kind,name,created_at)
 SELECT id,kind,name,created_at FROM organizations WHERE legacy_team_id IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM teams t WHERE t.organization_id=organizations.id) ON CONFLICT DO NOTHING;
INSERT INTO team_members(organization_id,team_id,master_id,role,joined_at)
 SELECT m.organization_id,t.id,m.account_id,CASE WHEN m.role='owner' THEN 'leader' ELSE 'member' END,m.joined_at
 FROM organization_members m JOIN organizations o ON o.id=m.organization_id JOIN teams t ON t.organization_id=o.id
 WHERE o.legacy_team_id IS NOT NULL ON CONFLICT DO NOTHING;
INSERT INTO organization_invites(organization_id,organization_kind,invited_account_id,invited_by,role,status,created_at,expires_at,legacy_invite_id)
 SELECT o.id,o.kind,i.executor_id,t.owner_id,'master',
 CASE WHEN i.status='accepted' THEN 'accepted' WHEN i.status='rejected' THEN 'declined'
 WHEN i.created_at+interval '7 days'<=now() THEN 'expired' ELSE 'pending' END,
 i.created_at,i.created_at+interval '7 days',i.id
 FROM work_team_invites i JOIN work_teams t ON t.id=i.team_id JOIN organizations o ON o.legacy_team_id=t.id
 ON CONFLICT(legacy_invite_id) DO NOTHING;
INSERT INTO providers(kind,organization_id,team_id,public_name)
 SELECT 'team',organization_id,id,name FROM teams WHERE organization_kind='independent_team' ON CONFLICT(team_id) DO NOTHING;

-- Register stable solo identities as existing or future approved accounts appear.
-- The old matcher still reads accounts, so this is not a dispatch switch.
CREATE OR REPLACE FUNCTION sync_solo_provider() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.role='executor' THEN
  INSERT INTO providers(kind,solo_master_id,public_name,status)
   VALUES('solo',NEW.id,NEW.name,CASE WHEN NEW.email_verified AND NEW.approved THEN 'active' ELSE 'pending' END)
   ON CONFLICT(solo_master_id) DO UPDATE SET public_name=EXCLUDED.public_name,status=EXCLUDED.status;
 ELSE
  UPDATE providers SET status='archived' WHERE solo_master_id=NEW.id;
 END IF;
 RETURN NEW;
END $$;
INSERT INTO providers(kind,solo_master_id,public_name,status)
 SELECT 'solo',id,name,CASE WHEN email_verified AND approved THEN 'active' ELSE 'pending' END
 FROM accounts WHERE role='executor' ON CONFLICT(solo_master_id) DO NOTHING;
DROP TRIGGER IF EXISTS platform_sync_solo_provider ON accounts;
CREATE TRIGGER platform_sync_solo_provider AFTER INSERT OR UPDATE OF name,role,email_verified,approved ON accounts
 FOR EACH ROW EXECUTE FUNCTION sync_solo_provider();
`)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
