-- Explicit authorization helpers for a trusted API. These are NOT complete RLS.
-- The API must pass the authenticated account id (never one supplied by the UI).
BEGIN;
SET LOCAL search_path=marketplace,public;

CREATE FUNCTION can_manage_provider(actor bigint,target_provider bigint) RETURNS boolean
LANGUAGE sql STABLE SET search_path=marketplace,pg_catalog AS $$
    SELECT EXISTS (
        SELECT 1 FROM accounts u JOIN providers p ON p.id=target_provider
        WHERE u.id=actor AND u.status='active' AND u.email_verified_at IS NOT NULL
          AND (p.solo_master_id=u.id OR EXISTS (
              SELECT 1 FROM organization_members m JOIN organizations o ON o.id=m.organization_id
              WHERE m.account_id=u.id AND m.organization_id=p.organization_id
                AND m.status='active' AND o.status='active'
                AND m.role IN ('owner','manager','dispatcher')
          ))
    )
$$;

CREATE FUNCTION can_manage_provider_finance(actor bigint,target_provider bigint) RETURNS boolean
LANGUAGE sql STABLE SET search_path=marketplace,pg_catalog AS $$
    SELECT EXISTS (
        SELECT 1 FROM accounts u JOIN providers p ON p.id=target_provider
        WHERE u.id=actor AND u.status='active' AND u.email_verified_at IS NOT NULL
          AND (p.solo_master_id=u.id OR EXISTS (
              SELECT 1 FROM organization_members m JOIN organizations o ON o.id=m.organization_id
              WHERE m.account_id=u.id AND m.organization_id=p.organization_id
                AND m.status='active' AND o.status='active' AND m.role IN ('owner','accountant')
          ))
    )
$$;

CREATE FUNCTION can_view_order(actor bigint,target_order bigint) RETURNS boolean
LANGUAGE sql STABLE SET search_path=marketplace,pg_catalog AS $$
    SELECT EXISTS (
        SELECT 1 FROM accounts u JOIN orders o ON o.id=target_order
        WHERE u.id=actor AND u.status='active' AND u.email_verified_at IS NOT NULL
          AND (
            o.client_id=u.id
            OR EXISTS (SELECT 1 FROM platform_roles r WHERE r.account_id=u.id AND r.role='admin')
            OR EXISTS (
                SELECT 1 FROM assignments a
                WHERE a.order_id=o.id AND a.status IN ('accepted','in_progress','completed')
                  AND (can_manage_provider(u.id,a.provider_id)
                    OR EXISTS (SELECT 1 FROM assignment_workers w WHERE w.assignment_id=a.id AND w.master_id=u.id))
            )
          )
    )
$$;

CREATE FUNCTION can_read_thread(actor bigint,target_thread bigint) RETURNS boolean
LANGUAGE sql STABLE SET search_path=marketplace,pg_catalog AS $$
    SELECT EXISTS (
        SELECT 1 FROM accounts u JOIN thread_participants p ON p.account_id=u.id
        JOIN order_threads t ON t.id=p.thread_id
        JOIN assignments a ON a.id=t.assignment_id JOIN orders o ON o.id=a.order_id
        WHERE u.id=actor AND u.status='active' AND u.email_verified_at IS NOT NULL
          AND p.thread_id=target_thread AND p.revoked_at IS NULL
          AND (o.client_id=u.id OR can_manage_provider(u.id,a.provider_id)
            OR EXISTS (SELECT 1 FROM assignment_workers w WHERE w.assignment_id=a.id AND w.master_id=u.id))
    )
$$;

-- A participant cannot be created for an unrelated account. The same
-- relationship is checked again for reads and new messages.
CREATE FUNCTION check_thread_participant() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    IF TG_OP='UPDATE' AND (NEW.thread_id,NEW.account_id) IS DISTINCT FROM
        (OLD.thread_id,OLD.account_id) THEN
        RAISE EXCEPTION 'conversation participant identity is immutable' USING ERRCODE='23514';
    END IF;
    IF NEW.revoked_at IS NOT NULL THEN RETURN NEW; END IF;
    IF NOT EXISTS (
        SELECT 1 FROM order_threads t JOIN assignments a ON a.id=t.assignment_id
        JOIN orders o ON o.id=a.order_id JOIN accounts u ON u.id=NEW.account_id
        WHERE t.id=NEW.thread_id AND t.closed_at IS NULL AND a.status IN ('accepted','in_progress')
          AND u.status='active' AND u.email_verified_at IS NOT NULL
          AND (o.client_id=u.id OR can_manage_provider(u.id,a.provider_id)
               OR EXISTS (SELECT 1 FROM assignment_workers w WHERE w.assignment_id=a.id AND w.master_id=u.id))
    ) THEN
        RAISE EXCEPTION 'account is not a participant of this assignment' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER thread_participants_guard BEFORE INSERT OR UPDATE ON thread_participants
    FOR EACH ROW EXECUTE FUNCTION check_thread_participant();

CREATE OR REPLACE FUNCTION check_chat_message() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    IF NOT can_read_thread(NEW.sender_id,NEW.thread_id) OR NOT EXISTS (
        SELECT 1 FROM order_threads t JOIN assignments a ON a.id=t.assignment_id
        WHERE t.id=NEW.thread_id AND t.closed_at IS NULL AND a.status IN ('accepted','in_progress')
    ) THEN
        RAISE EXCEPTION 'chat is closed or participant is not active' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;

-- An API worker uses this parameterized query under a transaction. The function
-- atomically claims one job; a random lease token is generated by the API.
CREATE FUNCTION claim_dispatch_job(target_region bigint, token text, lease_seconds integer)
RETURNS SETOF dispatch_jobs LANGUAGE sql VOLATILE
SET search_path=marketplace,pg_catalog AS $$
    WITH candidate AS (
        SELECT id FROM dispatch_jobs
        WHERE region_id=target_region AND status='queued' AND next_attempt_at<=now()
          AND lease_seconds BETWEEN 10 AND 300 AND length(token) BETWEEN 16 AND 128
        ORDER BY next_attempt_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
    )
    UPDATE dispatch_jobs j SET status='running', attempts=attempts+1,
        lease_token=token, lease_until=now()+make_interval(secs=>lease_seconds)
    FROM candidate c WHERE j.id=c.id RETURNING j.*
$$;

CREATE FUNCTION finish_dispatch_job(job_id bigint,token text)
RETURNS boolean LANGUAGE sql VOLATILE SET search_path=marketplace,pg_catalog AS $$
    WITH changed AS (
        UPDATE dispatch_jobs SET status='done',lease_token=NULL,lease_until=NULL
        WHERE id=job_id AND status='running' AND lease_token=token AND lease_until>now()
        RETURNING id
    ) SELECT EXISTS (SELECT 1 FROM changed)
$$;

COMMIT;
