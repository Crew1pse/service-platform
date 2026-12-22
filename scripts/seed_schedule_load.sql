-- Synthetic benchmark ONLY. Run in a freshly initialized demo DB named
-- platform_load, never in the installation holding user data.
\set ON_ERROR_STOP on
BEGIN;
DO $$
BEGIN
 IF current_database()<>'platform_load' OR NOT EXISTS(SELECT 1 FROM platform_runtime WHERE mode='demo')
 OR EXISTS(SELECT 1 FROM accounts WHERE email LIKE 'load-worker-%@example.invalid')
 OR EXISTS(SELECT 1 FROM orders) OR EXISTS(SELECT 1 FROM crew_requests) THEN
  RAISE EXCEPTION 'Use a fresh disposable demo database named platform_load';
 END IF;
END $$;
CREATE TEMP TABLE fixture ON COMMIT DROP AS
 SELECT now() AS t,id AS client FROM accounts WHERE email='client@demo.local';
INSERT INTO accounts(email,name,role,password_hash,skill,online,rating,location,location_updated_at)
 SELECT 'load-worker-'||i||'@example.invalid','Тестовый мастер '||i,'executor','not-a-login-hash',
 'general',true,80,ST_SetSRID(ST_MakePoint(8.68+(i%40)*0.0001,50.11+(i%25)*0.0001),4326)::geography,now()
 FROM generate_series(1,1000) i;
CREATE TEMP TABLE load_workers ON COMMIT DROP AS
 SELECT id,row_number() OVER(ORDER BY id)::int AS n,name,location FROM accounts
 WHERE email LIKE 'load-worker-%@example.invalid';
INSERT INTO organizations(kind,name,created_by)
 SELECT 'company','Synthetic load organization',client FROM fixture RETURNING id AS org_id \gset
INSERT INTO organization_members(organization_id,organization_kind,account_id,role)
 SELECT :org_id,'company',client,'owner' FROM fixture
 UNION ALL SELECT :org_id,'company',id,'master' FROM load_workers;
INSERT INTO providers(kind,organization_id,public_name,status)
 VALUES('company',:org_id,'Synthetic load organization','active') RETURNING id AS provider_id \gset
INSERT INTO provider_consents(provider_id,organization_id,executor_id,enabled)
 SELECT :provider_id,:org_id,id,true FROM load_workers;
INSERT INTO work_shifts(executor_id,starts_at,ends_at)
 SELECT id,t-interval '15 minutes',t+interval '8 hours' FROM load_workers CROSS JOIN fixture;
-- Ten thousand historical, unpriced appointments; 400 active ordinary jobs.
INSERT INTO orders(title,address,status,client_id,executor_id,executor,location,skill,window_start,window_end,
 duration_minutes,planned_start,provider_preference,provider_id,provider_kind,provider_name,created_at,completed_at)
 SELECT 'Исторический тест','Synthetic address','completed',client,w.id,w.name,w.location,'general',
 t-interval '30 days'+ j*interval '1 day',t-interval '30 days'+j*interval '1 day'+interval '1 hour',
 30,t-interval '30 days'+j*interval '1 day','company',:provider_id,'company','Synthetic load organization',
 t-interval '30 days'+j*interval '1 day',t-interval '30 days'+j*interval '1 day'+interval '30 minutes'
 FROM load_workers w CROSS JOIN fixture CROSS JOIN generate_series(1,10) j;
INSERT INTO orders(title,address,status,client_id,executor_id,executor,location,skill,window_start,window_end,
 duration_minutes,planned_start,provider_preference,provider_id,provider_kind,provider_name)
 SELECT 'Будущий тест','Synthetic address','accepted',client,w.id,w.name,w.location,'general',
 t+ j*interval '1 hour',t+ j*interval '1 hour'+interval '45 minutes',30,t+j*interval '1 hour',
 'company',:provider_id,'company','Synthetic load organization'
 FROM load_workers w CROSS JOIN fixture CROSS JOIN generate_series(1,2) j WHERE w.n<=200;
-- Fifty two-person group appointments after the ordinary appointments.
CREATE TEMP TABLE load_group_ids ON COMMIT DROP AS
 WITH inserted AS (
  INSERT INTO crew_requests(client_id,skill,description,address,location,window_start,window_end,
   duration_minutes,crew_size,provider_kind,status,required_skills)
  SELECT client,'general','Сложный тест '||i,'Synthetic address',
   ST_SetSRID(ST_MakePoint(8.68,50.11),4326)::geography,t+interval '3 hours',t+interval '4 hours',
   30,2,'company','confirmed',ARRAY['general','general'] FROM fixture CROSS JOIN generate_series(1,50) i
  RETURNING id
 ) SELECT id,row_number() OVER(ORDER BY id)::int AS n FROM inserted;
INSERT INTO crew_attempts(request_id,provider_id,provider_name,planned_start,expires_at,status)
 SELECT g.id,:provider_id,'Synthetic load organization',t+interval '3 hours',t+interval '2 minutes','confirmed'
 FROM load_group_ids g CROSS JOIN fixture;
INSERT INTO crew_slots(attempt_id,worker_id,worker_name,position,status,required_skill)
 SELECT ca.id,w.id,w.name,p,'accepted','general'
 FROM load_group_ids g JOIN crew_attempts ca ON ca.request_id=g.id
 CROSS JOIN generate_series(1,2) p JOIN load_workers w ON w.n=(g.n-1)*2+p;
COMMIT;
ANALYZE;
SELECT :org_id AS load_organization_id,1000 AS synthetic_workers,10400 AS orders,50 AS crew_requests;
