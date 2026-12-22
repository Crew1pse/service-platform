-- Strict fixture for a new disposable demo database, not for user data.
\set ON_ERROR_STOP on
BEGIN;
DO $$
BEGIN
 IF current_database()<>'platform_market_load'
 OR NOT EXISTS(SELECT 1 FROM platform_runtime WHERE mode='demo')
 OR EXISTS(SELECT 1 FROM organizations)
 OR EXISTS(SELECT 1 FROM orders) OR EXISTS(SELECT 1 FROM crew_requests)
 OR EXISTS(SELECT 1 FROM accounts WHERE email LIKE 'market-%@example.invalid') THEN
  RAISE EXCEPTION 'Use a fresh disposable demo database named platform_market_load';
 END IF;
END $$;
-- Synthetic workers have no valid password. The solo-provider trigger creates
-- their stable identities. Twelve synthetic customers use the demo login hash.
INSERT INTO accounts(email,name,role,password_hash,skill,online,rating,location,location_updated_at)
 SELECT 'market-worker-'||i||'@example.invalid','Market worker '||i,'executor','not-a-login-hash',
 'general',true,80,ST_SetSRID(ST_MakePoint(8.68+(i%40)*0.0001,50.11+(i%25)*0.0001),4326)::geography,now()
 FROM generate_series(1,1200) i;
INSERT INTO accounts(email,name,role,password_hash)
 SELECT 'market-client-'||i||'@example.invalid','Market client '||i,'client',a.password_hash
 FROM generate_series(1,12) i CROSS JOIN accounts a WHERE a.email='client@demo.local';
CREATE TEMP TABLE market_workers ON COMMIT DROP AS
 SELECT id,row_number() OVER(ORDER BY id)::int AS n,name,location FROM accounts
 WHERE email LIKE 'market-worker-%@example.invalid';
CREATE TEMP TABLE market_orgs ON COMMIT DROP AS
 WITH inserted AS (
  INSERT INTO organizations(kind,name,created_by)
   SELECT CASE WHEN g<=40 THEN 'company' ELSE 'independent_team' END,'Market organization '||g,w.id
   FROM generate_series(1,80) g JOIN market_workers w ON w.n=(g-1)*10+1
   RETURNING id,kind,name,created_by
 ) SELECT *,substring(name FROM '[0-9]+$')::int AS n FROM inserted;
INSERT INTO organization_members(organization_id,organization_kind,account_id,role)
 SELECT o.id,o.kind,w.id,CASE WHEN w.id=o.created_by THEN 'owner' ELSE 'master' END
 FROM market_orgs o JOIN market_workers w ON w.n BETWEEN (o.n-1)*10+1 AND o.n*10;
INSERT INTO teams(organization_id,organization_kind,name)
 SELECT id,kind,'Market brigade '||n FROM market_orgs WHERE kind='independent_team';
INSERT INTO team_members(organization_id,team_id,master_id,role)
 SELECT t.organization_id,t.id,m.account_id,CASE WHEN m.role='owner' THEN 'leader' ELSE 'member' END
 FROM teams t JOIN organization_members m ON m.organization_id=t.organization_id;
INSERT INTO providers(kind,organization_id,public_name,status)
 SELECT 'company',id,name,'active' FROM market_orgs WHERE kind='company';
INSERT INTO providers(kind,organization_id,team_id,public_name,status)
 SELECT 'team',organization_id,id,name,'active' FROM teams;
INSERT INTO provider_consents(provider_id,organization_id,executor_id,enabled)
 SELECT p.id,p.organization_id,m.account_id,true FROM providers p
 JOIN organization_members m ON m.organization_id=p.organization_id;
INSERT INTO work_shifts(executor_id,starts_at,ends_at)
 SELECT id,now()-interval '15 minutes',now()+interval '8 hours' FROM market_workers;
-- Realistic historical records exercise feature aggregation and indexes.
INSERT INTO orders(title,address,status,client_id,executor_id,executor,location,skill,window_start,window_end,
 duration_minutes,planned_start,provider_preference,provider_id,provider_kind,provider_name,created_at,completed_at)
 SELECT 'Market history','Synthetic address','completed',c.id,w.id,w.name,w.location,'general',
 now()-interval '30 days'+j*interval '1 day',now()-interval '30 days'+j*interval '1 day'+interval '1 hour',
 30,now()-interval '30 days'+j*interval '1 day','solo',p.id,'solo',p.public_name,
 now()-interval '30 days'+j*interval '1 day',now()-interval '30 days'+j*interval '1 day'+interval '30 minutes'
 FROM market_workers w JOIN providers p ON p.solo_master_id=w.id
 CROSS JOIN accounts c CROSS JOIN generate_series(1,5) j WHERE c.email='client@demo.local';
COMMIT;
ANALYZE;
SELECT 1200 AS masters,40 AS companies,40 AS independent_teams,12 AS clients,6000 AS historical_orders;
