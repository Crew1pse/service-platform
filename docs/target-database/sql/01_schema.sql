-- Target marketplace schema, intentionally separate from V18's public tables.
-- Apply once to a new database. PostgreSQL 16+, no non-core extensions needed.
BEGIN;
CREATE SCHEMA marketplace;
SET LOCAL search_path = marketplace, public;

-- Identity: an individual can be both a client and a master.
CREATE TABLE accounts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email text NOT NULL UNIQUE CHECK (email = lower(btrim(email)) AND length(email) BETWEEN 3 AND 254),
    display_name text NOT NULL CHECK (length(btrim(display_name)) BETWEEN 2 AND 120),
    phone text CHECK (length(phone) <= 32),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','suspended','closed')),
    email_verified_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE account_credentials (
    account_id bigint PRIMARY KEY REFERENCES accounts(id),
    password_hash text NOT NULL CHECK (length(password_hash) >= 20),
    changed_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE platform_roles (
    account_id bigint NOT NULL REFERENCES accounts(id),
    role text NOT NULL CHECK (role IN ('admin','support','auditor')),
    granted_by bigint REFERENCES accounts(id),
    granted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, role)
);

CREATE TABLE sessions (
    token_digest bytea PRIMARY KEY CHECK (octet_length(token_digest) = 32),
    account_id bigint NOT NULL REFERENCES accounts(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    CHECK (expires_at > created_at)
);
CREATE INDEX sessions_account_idx ON sessions(account_id);
CREATE INDEX sessions_expiry_idx ON sessions(expires_at);

CREATE TABLE account_tokens (
    digest bytea PRIMARY KEY CHECK (octet_length(digest)=32),
    account_id bigint NOT NULL REFERENCES accounts(id),
    purpose text NOT NULL CHECK (purpose IN ('verify_email','reset_password')),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    CHECK (expires_at > created_at)
);
CREATE INDEX account_tokens_expiry_idx ON account_tokens(expires_at);
CREATE INDEX account_tokens_owner_idx ON account_tokens(account_id,purpose);

CREATE TABLE auth_rate_windows (
    key_digest bytea PRIMARY KEY CHECK (octet_length(key_digest)=32),
    hits integer NOT NULL CHECK (hits>0),
    expires_at timestamptz NOT NULL
);
CREATE INDEX auth_rate_windows_expiry_idx ON auth_rate_windows(expires_at);

CREATE TABLE client_profiles (
    account_id bigint PRIMARY KEY REFERENCES accounts(id),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE master_profiles (
    account_id bigint PRIMARY KEY REFERENCES accounts(id),
    bio text NOT NULL DEFAULT '' CHECK (length(bio) <= 4000),
    verification_status text NOT NULL DEFAULT 'pending'
        CHECK (verification_status IN ('pending','approved','rejected','suspended')),
    verified_at timestamptz,
    verified_by bigint REFERENCES accounts(id),
    CHECK (verification_status <> 'approved' OR verified_at IS NOT NULL),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Geography. Store coordinates once; 02_postgis.sql adds generated spatial points.
CREATE TABLE regions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code text NOT NULL UNIQUE CHECK (length(code) BETWEEN 2 AND 40),
    country_code char(2) NOT NULL CHECK (country_code ~ '^[A-Z]{2}$'),
    name text NOT NULL,
    timezone text NOT NULL,
    active boolean NOT NULL DEFAULT true
);

CREATE TABLE client_addresses (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    client_id bigint NOT NULL REFERENCES client_profiles(account_id),
    region_id bigint NOT NULL REFERENCES regions(id),
    label text NOT NULL DEFAULT '',
    address text NOT NULL CHECK (length(btrim(address)) BETWEEN 1 AND 500),
    latitude double precision CHECK (latitude BETWEEN -90 AND 90),
    longitude double precision CHECK (longitude BETWEEN -180 AND 180),
    CHECK ((latitude IS NULL) = (longitude IS NULL)),
    archived_at timestamptz,
    UNIQUE (id,client_id)
);
CREATE INDEX client_addresses_owner_idx ON client_addresses(client_id) WHERE archived_at IS NULL;

CREATE TABLE master_locations (
    master_id bigint PRIMARY KEY REFERENCES master_profiles(account_id),
    region_id bigint NOT NULL REFERENCES regions(id),
    latitude double precision NOT NULL CHECK (latitude BETWEEN -90 AND 90),
    longitude double precision NOT NULL CHECK (longitude BETWEEN -180 AND 180),
    recorded_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    CHECK (recorded_at <= received_at+interval '1 minute')
);
CREATE INDEX master_locations_region_fresh_idx ON master_locations(region_id,recorded_at DESC);

CREATE TABLE master_availability (
    master_id bigint PRIMARY KEY REFERENCES master_profiles(account_id),
    online boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Organizations and teams: membership is separate from authentication.
CREATE TABLE organizations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('independent_team','company')),
    name text NOT NULL CHECK (length(btrim(name)) BETWEEN 2 AND 160),
    legal_name text,
    registration_country char(2) CHECK (registration_country ~ '^[A-Z]{2}$'),
    registration_number text,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','suspended','archived')),
    created_by bigint NOT NULL REFERENCES accounts(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id,kind),
    CHECK ((registration_country IS NULL) = (registration_number IS NULL))
);
CREATE UNIQUE INDEX organizations_registration_idx ON organizations(registration_country,registration_number)
    WHERE registration_number IS NOT NULL;

CREATE TABLE organization_members (
    organization_id bigint NOT NULL REFERENCES organizations(id),
    account_id bigint NOT NULL REFERENCES accounts(id),
    role text NOT NULL CHECK (role IN ('owner','manager','dispatcher','accountant','master')),
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended','left')),
    joined_at timestamptz NOT NULL DEFAULT now(),
    changed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id,account_id)
);
CREATE INDEX organization_members_account_idx ON organization_members(account_id,organization_id) WHERE status='active';

CREATE TABLE organization_invites (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id bigint NOT NULL REFERENCES organizations(id),
    invited_account_id bigint NOT NULL REFERENCES accounts(id),
    invited_by bigint NOT NULL REFERENCES accounts(id),
    role text NOT NULL CHECK (role IN ('manager','dispatcher','accountant','master')),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','accepted','declined','expired','revoked')),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    CHECK (expires_at > created_at),
    FOREIGN KEY (organization_id,invited_by) REFERENCES organization_members(organization_id,account_id)
);
CREATE UNIQUE INDEX organization_invites_pending_idx ON organization_invites(organization_id,invited_account_id)
    WHERE status='pending';
CREATE INDEX organization_invites_recipient_idx ON organization_invites(invited_account_id,status,expires_at);

CREATE TABLE teams (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id bigint NOT NULL REFERENCES organizations(id),
    name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 120),
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','archived')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id,id),
    UNIQUE (organization_id,name)
);

CREATE TABLE team_members (
    organization_id bigint NOT NULL,
    team_id bigint NOT NULL,
    master_id bigint NOT NULL REFERENCES master_profiles(account_id),
    role text NOT NULL DEFAULT 'member' CHECK (role IN ('leader','member')),
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','left')),
    joined_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id,master_id),
    FOREIGN KEY (organization_id,team_id) REFERENCES teams(organization_id,id),
    FOREIGN KEY (organization_id,master_id) REFERENCES organization_members(organization_id,account_id)
);
CREATE UNIQUE INDEX team_one_active_leader_idx ON team_members(team_id) WHERE role='leader' AND status='active';
CREATE INDEX team_members_master_idx ON team_members(master_id,team_id) WHERE status='active';

-- A typed, referentially safe target for all offers and assignments.
-- organization_id is the tenant context for companies and their teams.
CREATE TABLE providers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('solo','team','company')),
    solo_master_id bigint UNIQUE REFERENCES master_profiles(account_id),
    organization_id bigint REFERENCES organizations(id),
    team_id bigint UNIQUE,
    company_kind text GENERATED ALWAYS AS
        (CASE WHEN kind='company' THEN 'company'::text ELSE NULL::text END) STORED,
    public_name text NOT NULL CHECK (length(btrim(public_name)) BETWEEN 1 AND 160),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','suspended','archived')),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (kind='solo' AND solo_master_id IS NOT NULL AND organization_id IS NULL AND team_id IS NULL)
        OR (kind='team' AND solo_master_id IS NULL AND organization_id IS NOT NULL AND team_id IS NOT NULL)
        OR (kind='company' AND solo_master_id IS NULL AND organization_id IS NOT NULL AND team_id IS NULL)
    ),
    FOREIGN KEY (organization_id,team_id) REFERENCES teams(organization_id,id),
    FOREIGN KEY (organization_id,company_kind) REFERENCES organizations(id,kind)
);
CREATE UNIQUE INDEX providers_one_company_idx ON providers(organization_id) WHERE kind='company';
CREATE INDEX providers_org_idx ON providers(organization_id) WHERE organization_id IS NOT NULL;

CREATE TABLE provider_regions (
    provider_id bigint NOT NULL REFERENCES providers(id),
    region_id bigint NOT NULL REFERENCES regions(id),
    active boolean NOT NULL DEFAULT true,
    PRIMARY KEY (provider_id,region_id)
);
CREATE INDEX provider_regions_region_idx ON provider_regions(region_id,provider_id) WHERE active;

-- Catalog: no CHECK-based fixed list of trades.
CREATE TABLE service_categories (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code text NOT NULL UNIQUE,
    name text NOT NULL UNIQUE,
    active boolean NOT NULL DEFAULT true
);

CREATE TABLE services (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    category_id bigint NOT NULL REFERENCES service_categories(id),
    code text NOT NULL UNIQUE,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    default_duration_minutes integer NOT NULL CHECK (default_duration_minutes BETWEEN 15 AND 1440),
    active boolean NOT NULL DEFAULT true
);
CREATE INDEX services_category_idx ON services(category_id,id) WHERE active;

CREATE TABLE competencies (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code text NOT NULL UNIQUE,
    name text NOT NULL,
    category_id bigint NOT NULL REFERENCES service_categories(id),
    active boolean NOT NULL DEFAULT true
);

CREATE TABLE service_competencies (
    service_id bigint NOT NULL REFERENCES services(id),
    competency_id bigint NOT NULL REFERENCES competencies(id),
    min_people integer NOT NULL DEFAULT 1 CHECK (min_people BETWEEN 1 AND 50),
    PRIMARY KEY (service_id,competency_id)
);

CREATE TABLE master_competencies (
    master_id bigint NOT NULL REFERENCES master_profiles(account_id),
    competency_id bigint NOT NULL REFERENCES competencies(id),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','verified','revoked')),
    verified_at timestamptz,
    verified_by bigint REFERENCES accounts(id),
    CHECK (status <> 'verified' OR verified_at IS NOT NULL),
    PRIMARY KEY (master_id,competency_id)
);
CREATE INDEX master_competencies_lookup_idx ON master_competencies(competency_id,master_id) WHERE status='verified';

CREATE TABLE provider_services (
    provider_id bigint NOT NULL REFERENCES providers(id),
    service_id bigint NOT NULL REFERENCES services(id),
    active boolean NOT NULL DEFAULT true,
    PRIMARY KEY (provider_id,service_id)
);
CREATE INDEX provider_services_lookup_idx ON provider_services(service_id,provider_id) WHERE active;

CREATE TABLE provider_tariffs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider_id bigint NOT NULL,
    service_id bigint NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    base_minor bigint NOT NULL CHECK (base_minor >= 0),
    hourly_minor bigint NOT NULL CHECK (hourly_minor >= 0),
    effective_from timestamptz NOT NULL,
    effective_until timestamptz,
    CHECK (effective_until IS NULL OR effective_until > effective_from),
    CHECK (base_minor > 0 OR hourly_minor > 0),
    FOREIGN KEY (provider_id,service_id) REFERENCES provider_services(provider_id,service_id),
    UNIQUE (provider_id,service_id,version),
    EXCLUDE USING gist (int8range(provider_id,provider_id,'[]') WITH &&,
                       int8range(service_id,service_id,'[]') WITH &&,
                       tstzrange(effective_from,effective_until,'[)') WITH &&)
);
CREATE INDEX provider_tariffs_lookup_idx ON provider_tariffs(provider_id,service_id,effective_from DESC);

-- Scheduling: all providers share one calendar for a physical master.
CREATE TABLE work_shifts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    master_id bigint NOT NULL REFERENCES master_profiles(account_id),
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','cancelled')),
    CHECK (ends_at > starts_at AND ends_at <= starts_at+interval '24 hours'),
    UNIQUE (id,master_id),
    -- A singleton integer range intersects another only for the same master.
    -- This uses built-in range GiST operators without btree_gist.
    EXCLUDE USING gist (int8range(master_id,master_id,'[]') WITH &&,
                       tstzrange(starts_at,ends_at,'[)') WITH &&)
    WHERE (status='active')
);
CREATE INDEX work_shifts_master_time_idx ON work_shifts(master_id,starts_at) WHERE status='active';

-- Order addresses are snapshots, even if a saved address later changes.
CREATE TABLE orders (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    client_id bigint NOT NULL REFERENCES client_profiles(account_id),
    service_id bigint NOT NULL REFERENCES services(id),
    region_id bigint NOT NULL REFERENCES regions(id),
    saved_address_id bigint,
    address_snapshot text NOT NULL CHECK (length(btrim(address_snapshot)) BETWEEN 1 AND 500),
    latitude double precision CHECK (latitude BETWEEN -90 AND 90),
    longitude double precision CHECK (longitude BETWEEN -180 AND 180),
    description text NOT NULL DEFAULT '' CHECK (length(description) <= 5000),
    window_start timestamptz NOT NULL,
    window_end timestamptz NOT NULL,
    duration_minutes integer NOT NULL CHECK (duration_minutes BETWEEN 15 AND 1440),
    min_workers integer NOT NULL DEFAULT 1 CHECK (min_workers BETWEEN 1 AND 50),
    auto_match boolean NOT NULL DEFAULT true,
    status text NOT NULL DEFAULT 'created' CHECK (status IN
        ('created','offered','accepted','on_the_way','arrived','in_progress','awaiting_confirmation','completed','cancelled')),
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((latitude IS NULL) = (longitude IS NULL)),
    CHECK (window_end >= window_start+duration_minutes*interval '1 minute'),
    FOREIGN KEY (saved_address_id,client_id) REFERENCES client_addresses(id,client_id),
    UNIQUE (id,client_id),
    UNIQUE (id,region_id)
);
CREATE INDEX orders_client_idx ON orders(client_id,id DESC);
CREATE INDEX orders_region_status_idx ON orders(region_id,status,window_start,id);
CREATE INDEX orders_matching_queue_idx ON orders(region_id,window_end,id) WHERE status='created' AND auto_match;

CREATE TABLE order_requirements (
    order_id bigint NOT NULL REFERENCES orders(id),
    competency_id bigint NOT NULL REFERENCES competencies(id),
    min_people integer NOT NULL CHECK (min_people BETWEEN 1 AND 50),
    PRIMARY KEY (order_id,competency_id)
);

CREATE TABLE order_creation_requests (
    client_id bigint NOT NULL REFERENCES client_profiles(account_id),
    request_key text NOT NULL CHECK (length(request_key) BETWEEN 16 AND 128),
    payload_digest bytea NOT NULL CHECK (octet_length(payload_digest)=32),
    order_id bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (client_id,request_key),
    FOREIGN KEY (order_id,client_id) REFERENCES orders(id,client_id)
);

CREATE TABLE order_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id bigint NOT NULL REFERENCES orders(id),
    actor_id bigint REFERENCES accounts(id),
    old_status text,
    new_status text NOT NULL CHECK (new_status IN
        ('created','offered','accepted','on_the_way','arrived','in_progress','awaiting_confirmation','completed','cancelled')),
    details jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(details)='object'),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX order_events_order_idx ON order_events(order_id,id DESC);

-- Versioned commission policy; scope is determined by the two nullable
-- foreign keys. A quote keeps its own monetary snapshot regardless of policy.
CREATE TABLE commission_rules (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider_id bigint REFERENCES providers(id),
    service_id bigint REFERENCES services(id),
    commission_bps integer NOT NULL CHECK (commission_bps BETWEEN 0 AND 5000),
    effective_from timestamptz NOT NULL,
    effective_until timestamptz,
    created_by bigint NOT NULL REFERENCES accounts(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (effective_until IS NULL OR effective_until>effective_from),
    EXCLUDE USING gist (
        int8range(COALESCE(provider_id,0),COALESCE(provider_id,0),'[]') WITH &&,
        int8range(COALESCE(service_id,0),COALESCE(service_id,0),'[]') WITH &&,
        tstzrange(effective_from,effective_until,'[)') WITH &&)
);
CREATE INDEX commission_rules_scope_idx ON commission_rules(provider_id,service_id,effective_from DESC);

-- Monetary snapshots; a quote accepted by the client is immutable.
CREATE TABLE order_quotes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id bigint NOT NULL REFERENCES orders(id),
    provider_id bigint REFERENCES providers(id),
    commission_rule_id bigint REFERENCES commission_rules(id),
    version integer NOT NULL CHECK (version > 0),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    gross_minor bigint NOT NULL CHECK (gross_minor > 0),
    commission_minor bigint NOT NULL CHECK (commission_minor BETWEEN 0 AND gross_minor),
    net_minor bigint GENERATED ALWAYS AS (gross_minor-commission_minor) STORED,
    status text NOT NULL DEFAULT 'proposed' CHECK (status IN ('proposed','accepted','expired','rejected')),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    CHECK (expires_at > created_at),
    UNIQUE (order_id,version),
    UNIQUE (id,order_id,currency)
);
CREATE UNIQUE INDEX order_quotes_one_accepted_idx ON order_quotes(order_id) WHERE status='accepted';

CREATE FUNCTION protect_accepted_quote() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    IF OLD.status='accepted' AND (TG_OP='DELETE' OR NEW IS DISTINCT FROM OLD) THEN
        RAISE EXCEPTION 'accepted quote is immutable' USING ERRCODE='23514';
    END IF;
    IF TG_OP='DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER order_quotes_immutable BEFORE UPDATE OR DELETE ON order_quotes
    FOR EACH ROW EXECUTE FUNCTION protect_accepted_quote();

-- Versioned decisions, durable jobs and bounded candidate sets.
CREATE TABLE matching_models (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    version text NOT NULL UNIQUE,
    artifact_key text NOT NULL,
    artifact_sha256 bytea NOT NULL CHECK (octet_length(artifact_sha256)=32),
    features_schema_version integer NOT NULL CHECK (features_schema_version>0),
    training_sample_count bigint NOT NULL CHECK (training_sample_count>0),
    validation_metrics jsonb NOT NULL CHECK (jsonb_typeof(validation_metrics)='object'),
    status text NOT NULL DEFAULT 'candidate' CHECK (status IN ('candidate','validated','active','retired','rejected')),
    trained_at timestamptz NOT NULL,
    activated_by bigint REFERENCES accounts(id),
    activated_at timestamptz,
    CHECK (status<>'active' OR (activated_by IS NOT NULL AND activated_at IS NOT NULL))
);
CREATE UNIQUE INDEX matching_models_active_idx ON matching_models((true)) WHERE status='active';

CREATE TABLE dispatch_runs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    region_id bigint NOT NULL REFERENCES regions(id),
    requested_by bigint REFERENCES accounts(id),
    mode text NOT NULL CHECK (mode IN ('auto','manual')),
    algorithm_version text NOT NULL,
    model_id bigint REFERENCES matching_models(id),
    status text NOT NULL CHECK (status IN ('queued','running','optimal','feasible','failed','cancelled')),
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    metrics jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(metrics)='object')
);
CREATE INDEX dispatch_runs_region_idx ON dispatch_runs(region_id,id DESC);

CREATE TABLE dispatch_candidates (
    run_id bigint NOT NULL REFERENCES dispatch_runs(id),
    order_id bigint NOT NULL REFERENCES orders(id),
    provider_id bigint NOT NULL REFERENCES providers(id),
    eligible boolean NOT NULL,
    score_basis_points integer CHECK (score_basis_points BETWEEN 0 AND 10000),
    eta_minutes integer CHECK (eta_minutes >= 0),
    features jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(features)='object'),
    exclusion_reason text,
    PRIMARY KEY (run_id,order_id,provider_id),
    CHECK ((eligible AND score_basis_points IS NOT NULL) OR
           (NOT eligible AND exclusion_reason IS NOT NULL))
);
CREATE INDEX dispatch_candidates_order_idx ON dispatch_candidates(order_id,run_id DESC);

CREATE TABLE dispatch_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id bigint NOT NULL REFERENCES orders(id),
    region_id bigint NOT NULL REFERENCES regions(id),
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','failed','cancelled')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    lease_token text,
    lease_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((status='running') = (lease_token IS NOT NULL AND lease_until IS NOT NULL)),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL)),
    FOREIGN KEY (order_id,region_id) REFERENCES orders(id,region_id)
);
CREATE UNIQUE INDEX dispatch_jobs_one_open_idx ON dispatch_jobs(order_id) WHERE status IN ('queued','running');
CREATE INDEX dispatch_jobs_claim_idx ON dispatch_jobs(region_id,next_attempt_at,id) WHERE status='queued';
CREATE INDEX dispatch_jobs_lease_idx ON dispatch_jobs(lease_until) WHERE status='running';

CREATE TABLE dispatch_offers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id bigint NOT NULL REFERENCES orders(id),
    provider_id bigint NOT NULL REFERENCES providers(id),
    run_id bigint,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','accepted','declined','expired','cancelled')),
    offered_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    responded_at timestamptz,
    CHECK (expires_at > offered_at),
    CHECK ((status='pending') = (responded_at IS NULL)),
    CHECK (status<>'accepted' OR responded_at<=expires_at),
    FOREIGN KEY (run_id,order_id,provider_id) REFERENCES dispatch_candidates(run_id,order_id,provider_id),
    UNIQUE (id,order_id,provider_id)
);
CREATE UNIQUE INDEX dispatch_offers_pending_order_idx ON dispatch_offers(order_id) WHERE status='pending';
CREATE INDEX dispatch_offers_provider_idx ON dispatch_offers(provider_id,status,id DESC);
CREATE INDEX dispatch_offers_expiry_idx ON dispatch_offers(expires_at) WHERE status='pending';

-- One commercial provider per order, possibly many individual workers.
CREATE TABLE assignments (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id bigint NOT NULL REFERENCES orders(id),
    provider_id bigint NOT NULL REFERENCES providers(id),
    offer_id bigint UNIQUE,
    planned_start timestamptz NOT NULL,
    planned_end timestamptz NOT NULL,
    status text NOT NULL DEFAULT 'planned' CHECK (status IN ('planned','accepted','in_progress','completed','cancelled')),
    assigned_by bigint REFERENCES accounts(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (planned_end > planned_start),
    FOREIGN KEY (offer_id,order_id,provider_id) REFERENCES dispatch_offers(id,order_id,provider_id),
    UNIQUE (id,order_id,provider_id),
    UNIQUE (id,order_id)
);
CREATE UNIQUE INDEX assignments_one_non_cancelled_idx ON assignments(order_id) WHERE status <> 'cancelled';
CREATE INDEX assignments_provider_idx ON assignments(provider_id,status,planned_start,id);

CREATE TABLE assignment_workers (
    assignment_id bigint NOT NULL REFERENCES assignments(id),
    master_id bigint NOT NULL REFERENCES master_profiles(account_id),
    role text NOT NULL DEFAULT 'member' CHECK (role IN ('leader','member')),
    added_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (assignment_id,master_id)
);
CREATE UNIQUE INDEX assignment_workers_leader_idx ON assignment_workers(assignment_id) WHERE role='leader';
CREATE INDEX assignment_workers_master_idx ON assignment_workers(master_id,assignment_id);

CREATE TABLE resource_bookings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    assignment_id bigint NOT NULL,
    master_id bigint NOT NULL,
    shift_id bigint NOT NULL,
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL,
    status text NOT NULL DEFAULT 'held' CHECK (status IN ('held','confirmed','in_progress','released','completed')),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at),
    FOREIGN KEY (assignment_id,master_id) REFERENCES assignment_workers(assignment_id,master_id),
    FOREIGN KEY (shift_id,master_id) REFERENCES work_shifts(id,master_id),
    UNIQUE (assignment_id,master_id),
    EXCLUDE USING gist (int8range(master_id,master_id,'[]') WITH &&,
                       tstzrange(starts_at,ends_at,'[)') WITH &&)
    WHERE (status IN ('held','confirmed','in_progress'))
);
CREATE INDEX resource_bookings_master_time_idx ON resource_bookings(master_id,starts_at)
    WHERE status IN ('held','confirmed','in_progress');
CREATE INDEX resource_bookings_shift_idx ON resource_bookings(shift_id);

-- Ensure that an assignment belongs to the correct order/offer and fits
-- its promised service window. Prevent silent mutation of historical parties.
CREATE FUNCTION check_assignment() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
DECLARE o orders%ROWTYPE; p providers%ROWTYPE; offer_state text;
BEGIN
    IF TG_OP='UPDATE' AND (NEW.order_id,NEW.provider_id,NEW.offer_id) IS DISTINCT FROM
        (OLD.order_id,OLD.provider_id,OLD.offer_id) THEN
        RAISE EXCEPTION 'assignment parties are immutable' USING ERRCODE='23514';
    END IF;
    IF TG_OP='UPDATE' AND (NEW.planned_start,NEW.planned_end) IS DISTINCT FROM
        (OLD.planned_start,OLD.planned_end) AND EXISTS (
            SELECT 1 FROM resource_bookings WHERE assignment_id=OLD.id
        ) THEN
        RAISE EXCEPTION 'replan by cancelling and creating a new assignment' USING ERRCODE='23514';
    END IF;
    SELECT * INTO o FROM orders WHERE id=NEW.order_id FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'unknown order' USING ERRCODE='23503'; END IF;
    IF NEW.planned_start < o.window_start OR NEW.planned_end > o.window_end OR
        NEW.planned_end-NEW.planned_start < o.duration_minutes*interval '1 minute' THEN
        RAISE EXCEPTION 'assignment does not fit the order window' USING ERRCODE='23514';
    END IF;
    IF TG_OP='INSERT' THEN
        IF NEW.status<>'planned' OR o.status NOT IN ('created','offered') THEN
            RAISE EXCEPTION 'new assignment requires an open order and planned state' USING ERRCODE='23514';
        END IF;
        SELECT * INTO p FROM providers WHERE id=NEW.provider_id FOR SHARE;
        IF NOT FOUND OR p.status<>'active' THEN
            RAISE EXCEPTION 'inactive provider' USING ERRCODE='23514';
        END IF;
        IF p.kind<>'solo' AND NOT EXISTS (SELECT 1 FROM organizations WHERE id=p.organization_id AND status='active') THEN
            RAISE EXCEPTION 'inactive organization' USING ERRCODE='23514';
        END IF;
        IF p.kind='team' AND NOT EXISTS (SELECT 1 FROM teams WHERE id=p.team_id AND status='active') THEN
            RAISE EXCEPTION 'inactive team' USING ERRCODE='23514';
        END IF;
        IF NOT EXISTS (SELECT 1 FROM provider_regions WHERE provider_id=p.id AND region_id=o.region_id AND active)
           OR NOT EXISTS (SELECT 1 FROM provider_services WHERE provider_id=p.id AND service_id=o.service_id AND active) THEN
            RAISE EXCEPTION 'provider does not serve this region or service' USING ERRCODE='23514';
        END IF;
        IF NEW.offer_id IS NOT NULL THEN
            SELECT status INTO offer_state FROM dispatch_offers WHERE id=NEW.offer_id
                AND order_id=NEW.order_id AND provider_id=NEW.provider_id FOR SHARE;
            IF offer_state IS DISTINCT FROM 'accepted' THEN
                RAISE EXCEPTION 'assignment requires an accepted matching offer' USING ERRCODE='23514';
            END IF;
        END IF;
    END IF;
    IF TG_OP='UPDATE' AND NEW.status<>OLD.status THEN
        IF NOT ((OLD.status='planned' AND NEW.status IN ('accepted','cancelled'))
            OR (OLD.status='accepted' AND NEW.status IN ('in_progress','cancelled'))
            OR (OLD.status='in_progress' AND NEW.status IN ('completed','cancelled'))) THEN
            RAISE EXCEPTION 'invalid assignment status transition' USING ERRCODE='23514';
        END IF;
        IF NEW.status IN ('accepted','in_progress') THEN
            SELECT * INTO p FROM providers WHERE id=NEW.provider_id FOR SHARE;
            IF p.status<>'active' OR (p.kind<>'solo' AND NOT EXISTS (
                    SELECT 1 FROM organizations WHERE id=p.organization_id AND status='active'
                )) OR (p.kind='team' AND NOT EXISTS (
                    SELECT 1 FROM teams WHERE id=p.team_id AND status='active'
                )) OR EXISTS (
                    SELECT 1 FROM assignment_workers w
                    JOIN master_profiles m ON m.account_id=w.master_id JOIN accounts u ON u.id=w.master_id
                    WHERE w.assignment_id=NEW.id AND
                        (m.verification_status<>'approved' OR u.status<>'active' OR u.email_verified_at IS NULL
                         OR (p.kind<>'solo' AND NOT EXISTS (
                            SELECT 1 FROM organization_members om WHERE om.organization_id=p.organization_id
                            AND om.account_id=w.master_id AND om.status='active'))
                         OR (p.kind='team' AND NOT EXISTS (
                            SELECT 1 FROM team_members tm WHERE tm.team_id=p.team_id AND tm.master_id=w.master_id
                            AND tm.status='active')))
                ) THEN
                RAISE EXCEPTION 'provider or roster is no longer active' USING ERRCODE='23514';
            END IF;
            IF (SELECT count(*) FROM resource_bookings b WHERE b.assignment_id=NEW.id
                AND b.status IN ('confirmed','in_progress')) < o.min_workers
                OR EXISTS (
                    SELECT 1 FROM assignment_workers w WHERE w.assignment_id=NEW.id
                    AND NOT EXISTS (SELECT 1 FROM resource_bookings b WHERE b.assignment_id=w.assignment_id
                        AND b.master_id=w.master_id AND b.status IN ('confirmed','in_progress'))
                )
                OR EXISTS (
                    SELECT 1 FROM order_requirements r WHERE r.order_id=NEW.order_id
                    AND (SELECT count(*) FROM assignment_workers w
                         JOIN master_competencies m ON m.master_id=w.master_id
                         WHERE w.assignment_id=NEW.id AND m.competency_id=r.competency_id AND m.status='verified') < r.min_people
                ) THEN
                RAISE EXCEPTION 'assignment has insufficient qualified and booked workers' USING ERRCODE='23514';
            END IF;
        END IF;
        IF NEW.status IN ('completed','cancelled') AND EXISTS (
            SELECT 1 FROM resource_bookings WHERE assignment_id=NEW.id
            AND status IN ('held','confirmed','in_progress')
        ) THEN
            RAISE EXCEPTION 'finish or release bookings before closing assignment' USING ERRCODE='23514';
        END IF;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER assignments_guard BEFORE INSERT OR UPDATE ON assignments
    FOR EACH ROW EXECUTE FUNCTION check_assignment();

-- Validate provider membership when assigning the actual worker. Historical
-- assignments remain visible if the worker later leaves the organization.
CREATE FUNCTION check_assignment_worker() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
DECLARE p providers%ROWTYPE; a assignments%ROWTYPE; member_status text; team_status text; org_status text;
BEGIN
    IF TG_OP='UPDATE' THEN
        IF (NEW.assignment_id,NEW.master_id) IS DISTINCT FROM (OLD.assignment_id,OLD.master_id) THEN
            RAISE EXCEPTION 'assignment worker identity is immutable' USING ERRCODE='23514';
        END IF;
        RETURN NEW;
    END IF;
    SELECT * INTO a FROM assignments WHERE id=NEW.assignment_id FOR SHARE;
    IF NOT FOUND OR a.status <> 'planned' THEN
        RAISE EXCEPTION 'workers can only be added to a live plan' USING ERRCODE='23514';
    END IF;
    SELECT * INTO p FROM providers WHERE id=a.provider_id FOR SHARE;
    IF p.status<>'active' OR NOT EXISTS (
        SELECT 1 FROM master_profiles m JOIN accounts u ON u.id=m.account_id
        WHERE m.account_id=NEW.master_id AND m.verification_status='approved'
          AND u.status='active' AND u.email_verified_at IS NOT NULL
    ) THEN
        RAISE EXCEPTION 'worker or provider not active' USING ERRCODE='23514';
    END IF;
    IF p.kind='solo' THEN
        IF p.solo_master_id <> NEW.master_id THEN
            RAISE EXCEPTION 'wrong worker for solo provider' USING ERRCODE='23514';
        END IF;
    ELSE
        SELECT status INTO org_status FROM organizations WHERE id=p.organization_id FOR SHARE;
        SELECT status INTO member_status FROM organization_members
            WHERE organization_id=p.organization_id AND account_id=NEW.master_id FOR SHARE;
        IF org_status IS DISTINCT FROM 'active' OR member_status IS DISTINCT FROM 'active' THEN
            RAISE EXCEPTION 'worker is not an active organization member' USING ERRCODE='23514';
        END IF;
        IF p.kind='team' THEN
            SELECT status INTO team_status FROM teams WHERE id=p.team_id FOR SHARE;
            SELECT status INTO member_status FROM team_members
                WHERE team_id=p.team_id AND master_id=NEW.master_id AND organization_id=p.organization_id FOR SHARE;
            IF team_status IS DISTINCT FROM 'active' OR member_status IS DISTINCT FROM 'active' THEN
                RAISE EXCEPTION 'worker is not an active team member' USING ERRCODE='23514';
            END IF;
        END IF;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER assignment_workers_guard BEFORE INSERT OR UPDATE ON assignment_workers
    FOR EACH ROW EXECUTE FUNCTION check_assignment_worker();

CREATE FUNCTION check_booking() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
DECLARE a assignments%ROWTYPE; s work_shifts%ROWTYPE;
BEGIN
    IF TG_OP='UPDATE' AND (NEW.assignment_id,NEW.master_id,NEW.shift_id) IS DISTINCT FROM
       (OLD.assignment_id,OLD.master_id,OLD.shift_id) THEN
        RAISE EXCEPTION 'booking identities are immutable' USING ERRCODE='23514';
    END IF;
    IF NEW.status NOT IN ('held','confirmed','in_progress') THEN RETURN NEW; END IF;
    SELECT * INTO a FROM assignments WHERE id=NEW.assignment_id FOR SHARE;
    SELECT * INTO s FROM work_shifts WHERE id=NEW.shift_id AND master_id=NEW.master_id FOR SHARE;
    IF NOT FOUND OR s.status<>'active' OR a.status NOT IN ('planned','accepted','in_progress')
        OR NEW.starts_at < s.starts_at OR NEW.ends_at > s.ends_at
        OR NEW.starts_at > a.planned_start OR NEW.ends_at < a.planned_end THEN
        RAISE EXCEPTION 'booking outside shift or assignment' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER resource_bookings_guard BEFORE INSERT OR UPDATE ON resource_bookings
    FOR EACH ROW EXECUTE FUNCTION check_booking();

CREATE FUNCTION protect_shift() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM resource_bookings b WHERE b.shift_id=OLD.id
          AND b.status IN ('held','confirmed','in_progress')
          AND (NEW.status<>'active' OR NEW.master_id<>OLD.master_id
               OR b.starts_at<NEW.starts_at OR b.ends_at>NEW.ends_at)
    ) THEN
        RAISE EXCEPTION 'shift has live bookings' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER work_shifts_guard BEFORE UPDATE ON work_shifts
    FOR EACH ROW EXECUTE FUNCTION protect_shift();

-- A provider has a stable identity; a change of legal entity or team creates a
-- new provider. Never allow a historical assignment to change tenant by UPDATE.
CREATE FUNCTION protect_provider_identity() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    IF (NEW.kind,NEW.solo_master_id,NEW.organization_id,NEW.team_id) IS DISTINCT FROM
       (OLD.kind,OLD.solo_master_id,OLD.organization_id,OLD.team_id) THEN
        RAISE EXCEPTION 'provider identity is immutable' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER providers_identity_guard BEFORE UPDATE ON providers
    FOR EACH ROW EXECUTE FUNCTION protect_provider_identity();

CREATE FUNCTION protect_order_schedule() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    IF NEW.client_id<>OLD.client_id THEN
        RAISE EXCEPTION 'order client is immutable' USING ERRCODE='23514';
    END IF;
    IF (NEW.service_id,NEW.region_id,NEW.address_snapshot,NEW.latitude,NEW.longitude,
        NEW.window_start,NEW.window_end,NEW.duration_minutes,NEW.min_workers) IS DISTINCT FROM
       (OLD.service_id,OLD.region_id,OLD.address_snapshot,OLD.latitude,OLD.longitude,
        OLD.window_start,OLD.window_end,OLD.duration_minutes,OLD.min_workers)
        AND EXISTS (SELECT 1 FROM assignments WHERE order_id=OLD.id AND status<>'cancelled') THEN
        RAISE EXCEPTION 'cancel the live assignment before changing the service window' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER orders_schedule_guard BEFORE UPDATE ON orders
    FOR EACH ROW EXECUTE FUNCTION protect_order_schedule();

CREATE FUNCTION protect_order_requirements() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
DECLARE target bigint;
BEGIN
    IF TG_OP='UPDATE' AND NEW.order_id<>OLD.order_id THEN
        RAISE EXCEPTION 'requirement order is immutable' USING ERRCODE='23514';
    END IF;
    IF TG_OP='DELETE' THEN target:=OLD.order_id; ELSE target:=NEW.order_id; END IF;
    PERFORM id FROM orders WHERE id=target FOR UPDATE;
    IF EXISTS (SELECT 1 FROM assignments WHERE order_id=target AND status<>'cancelled') THEN
        RAISE EXCEPTION 'cancel the live assignment before changing requirements' USING ERRCODE='23514';
    END IF;
    IF TG_OP='DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER order_requirements_guard BEFORE INSERT OR UPDATE OR DELETE ON order_requirements
    FOR EACH ROW EXECUTE FUNCTION protect_order_requirements();

-- Work reports preserve actual crew, progress and forecasts.
CREATE TABLE work_progress_reports (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    assignment_id bigint NOT NULL,
    master_id bigint NOT NULL,
    progress_percent integer CHECK (progress_percent BETWEEN 0 AND 100),
    estimated_finish_at timestamptz,
    note text NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (assignment_id,master_id) REFERENCES assignment_workers(assignment_id,master_id)
);
CREATE INDEX work_progress_assignment_idx ON work_progress_reports(assignment_id,id DESC);

-- Payment tables are a provider-independent accounting contract, not a gateway.
CREATE TABLE payments (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id bigint NOT NULL,
    quote_id bigint NOT NULL,
    currency char(3) NOT NULL,
    amount_minor bigint NOT NULL CHECK (amount_minor > 0),
    processor text NOT NULL,
    external_id text,
    idempotency_key text NOT NULL UNIQUE,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','authorized','captured','failed','cancelled')),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (quote_id,order_id,currency) REFERENCES order_quotes(id,order_id,currency),
    UNIQUE (processor,external_id),
    UNIQUE (id,currency)
);
CREATE INDEX payments_order_idx ON payments(order_id,id DESC);

CREATE TABLE payment_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    payment_id bigint NOT NULL REFERENCES payments(id),
    processor text NOT NULL,
    event_key text NOT NULL,
    event_type text NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (processor,event_key)
);

CREATE TABLE refunds (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    payment_id bigint NOT NULL,
    currency char(3) NOT NULL,
    amount_minor bigint NOT NULL CHECK (amount_minor > 0),
    idempotency_key text NOT NULL UNIQUE,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','succeeded','failed')),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (payment_id,currency) REFERENCES payments(id,currency)
);
CREATE INDEX refunds_payment_idx ON refunds(payment_id);

CREATE TABLE order_settlements (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    assignment_id bigint NOT NULL,
    order_id bigint NOT NULL UNIQUE,
    provider_id bigint NOT NULL,
    quote_id bigint NOT NULL,
    currency char(3) NOT NULL,
    gross_minor bigint NOT NULL CHECK (gross_minor > 0),
    commission_minor bigint NOT NULL CHECK (commission_minor BETWEEN 0 AND gross_minor),
    net_minor bigint GENERATED ALWAYS AS (gross_minor-commission_minor) STORED,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (assignment_id,order_id,provider_id) REFERENCES assignments(id,order_id,provider_id),
    FOREIGN KEY (quote_id,order_id,currency) REFERENCES order_quotes(id,order_id,currency)
);
CREATE INDEX order_settlements_provider_idx ON order_settlements(provider_id,created_at DESC);

CREATE TABLE payout_requests (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider_id bigint NOT NULL REFERENCES providers(id),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    amount_minor bigint NOT NULL CHECK (amount_minor > 0),
    idempotency_key text NOT NULL,
    status text NOT NULL DEFAULT 'requested' CHECK (status IN ('requested','processing','paid','rejected','cancelled')),
    requested_by bigint NOT NULL REFERENCES accounts(id),
    external_id text,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider_id,idempotency_key)
);
CREATE INDEX payout_requests_provider_idx ON payout_requests(provider_id,status,id DESC);

CREATE TABLE ledger_accounts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    kind text NOT NULL CHECK (kind IN ('clearing','platform_revenue','provider_payable','provider_reserved')),
    provider_id bigint REFERENCES providers(id),
    CHECK ((kind IN ('provider_payable','provider_reserved')) = (provider_id IS NOT NULL)),
    UNIQUE (id,currency)
);
CREATE UNIQUE INDEX ledger_accounts_platform_idx ON ledger_accounts(kind,currency) WHERE provider_id IS NULL;
CREATE UNIQUE INDEX ledger_accounts_provider_idx ON ledger_accounts(provider_id,kind,currency) WHERE provider_id IS NOT NULL;

CREATE TABLE ledger_transfers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    debit_account_id bigint NOT NULL,
    credit_account_id bigint NOT NULL,
    currency char(3) NOT NULL,
    amount_minor bigint NOT NULL CHECK (amount_minor > 0),
    idempotency_key text NOT NULL UNIQUE,
    settlement_id bigint REFERENCES order_settlements(id),
    payout_id bigint REFERENCES payout_requests(id),
    description text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (debit_account_id <> credit_account_id),
    CHECK (num_nonnulls(settlement_id,payout_id) <= 1),
    FOREIGN KEY (debit_account_id,currency) REFERENCES ledger_accounts(id,currency),
    FOREIGN KEY (credit_account_id,currency) REFERENCES ledger_accounts(id,currency)
);
CREATE INDEX ledger_transfers_debit_idx ON ledger_transfers(debit_account_id,id DESC);
CREATE INDEX ledger_transfers_credit_idx ON ledger_transfers(credit_account_id,id DESC);

CREATE FUNCTION check_settlement() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
DECLARE q order_quotes%ROWTYPE; order_state text; assignment_state text;
BEGIN
    SELECT * INTO q FROM order_quotes WHERE id=NEW.quote_id AND order_id=NEW.order_id FOR SHARE;
    SELECT status INTO order_state FROM orders WHERE id=NEW.order_id FOR SHARE;
    SELECT status INTO assignment_state FROM assignments WHERE id=NEW.assignment_id AND order_id=NEW.order_id
        AND provider_id=NEW.provider_id FOR SHARE;
    IF q.status IS DISTINCT FROM 'accepted' OR q.currency IS DISTINCT FROM NEW.currency
       OR q.gross_minor IS DISTINCT FROM NEW.gross_minor OR q.commission_minor IS DISTINCT FROM NEW.commission_minor
       OR (q.provider_id IS NOT NULL AND q.provider_id<>NEW.provider_id)
       OR order_state IS DISTINCT FROM 'completed' OR assignment_state IS DISTINCT FROM 'completed' THEN
        RAISE EXCEPTION 'settlement must match completed order, assignment and accepted quote' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER order_settlements_guard BEFORE INSERT ON order_settlements
    FOR EACH ROW EXECUTE FUNCTION check_settlement();

CREATE FUNCTION check_payment_quote() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
DECLARE q order_quotes%ROWTYPE;
BEGIN
    SELECT * INTO q FROM order_quotes WHERE id=NEW.quote_id AND order_id=NEW.order_id FOR SHARE;
    IF q.status IS DISTINCT FROM 'accepted' OR q.currency IS DISTINCT FROM NEW.currency OR NEW.amount_minor>q.gross_minor THEN
        RAISE EXCEPTION 'payment must reference the accepted quote' USING ERRCODE='23514';
    END IF;
    IF TG_OP='UPDATE' AND (NEW.order_id,NEW.quote_id,NEW.currency,NEW.amount_minor,NEW.processor,NEW.idempotency_key)
        IS DISTINCT FROM (OLD.order_id,OLD.quote_id,OLD.currency,OLD.amount_minor,OLD.processor,OLD.idempotency_key) THEN
        RAISE EXCEPTION 'payment identity and amount are immutable' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER payments_guard BEFORE INSERT OR UPDATE ON payments
    FOR EACH ROW EXECUTE FUNCTION check_payment_quote();

CREATE FUNCTION reject_history_mutation() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    RAISE EXCEPTION 'financial history is append-only; post a compensating transfer' USING ERRCODE='23514';
END $$;
CREATE TRIGGER ledger_transfers_immutable BEFORE UPDATE OR DELETE ON ledger_transfers
    FOR EACH ROW EXECUTE FUNCTION reject_history_mutation();
CREATE TRIGGER settlements_immutable BEFORE UPDATE OR DELETE ON order_settlements
    FOR EACH ROW EXECUTE FUNCTION reject_history_mutation();

-- Reviews are tied to the client and the provider actually assigned.
CREATE TABLE order_reviews (
    order_id bigint PRIMARY KEY,
    client_id bigint NOT NULL,
    assignment_id bigint NOT NULL,
    provider_id bigint NOT NULL,
    rating smallint NOT NULL CHECK (rating BETWEEN 1 AND 5),
    comment text NOT NULL DEFAULT '' CHECK (length(comment) <= 2000),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (order_id,client_id) REFERENCES orders(id,client_id),
    FOREIGN KEY (assignment_id,order_id,provider_id) REFERENCES assignments(id,order_id,provider_id)
);
CREATE INDEX order_reviews_provider_idx ON order_reviews(provider_id,created_at DESC);
CREATE FUNCTION check_review() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM orders o JOIN assignments a ON a.order_id=o.id
        WHERE o.id=NEW.order_id AND o.client_id=NEW.client_id AND o.status='completed'
        AND a.id=NEW.assignment_id AND a.provider_id=NEW.provider_id AND a.status='completed') THEN
        RAISE EXCEPTION 'reviews require a completed order and its actual provider' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER order_reviews_guard BEFORE INSERT OR UPDATE ON order_reviews
    FOR EACH ROW EXECUTE FUNCTION check_review();

-- Each assignment has its own conversation; reassignment must not reveal chats
-- of the previous service provider to the next provider.
CREATE TABLE order_threads (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    assignment_id bigint NOT NULL UNIQUE REFERENCES assignments(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz
);

CREATE TABLE thread_participants (
    thread_id bigint NOT NULL REFERENCES order_threads(id),
    account_id bigint NOT NULL REFERENCES accounts(id),
    joined_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    PRIMARY KEY (thread_id,account_id)
);

CREATE TABLE chat_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    thread_id bigint NOT NULL,
    sender_id bigint NOT NULL,
    request_key text NOT NULL,
    body text NOT NULL CHECK (length(btrim(body)) BETWEEN 1 AND 4000),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (thread_id,sender_id) REFERENCES thread_participants(thread_id,account_id),
    UNIQUE (thread_id,sender_id,request_key)
);
CREATE INDEX chat_messages_thread_idx ON chat_messages(thread_id,id);
CREATE FUNCTION check_chat_message() RETURNS trigger LANGUAGE plpgsql
SET search_path=marketplace,pg_catalog AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM thread_participants p JOIN order_threads t ON t.id=p.thread_id
        JOIN assignments a ON a.id=t.assignment_id
        WHERE p.thread_id=NEW.thread_id AND p.account_id=NEW.sender_id AND p.revoked_at IS NULL
        AND t.closed_at IS NULL AND a.status IN ('accepted','in_progress')) THEN
        RAISE EXCEPTION 'chat is closed or participant is not active' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER chat_messages_guard BEFORE INSERT ON chat_messages
    FOR EACH ROW EXECUTE FUNCTION check_chat_message();

CREATE TABLE order_attachments (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id bigint NOT NULL REFERENCES orders(id),
    assignment_id bigint,
    uploader_id bigint NOT NULL REFERENCES accounts(id),
    object_key text NOT NULL UNIQUE,
    media_type text NOT NULL,
    size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 1 AND 52428800),
    sha256 bytea NOT NULL CHECK (octet_length(sha256)=32),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','ready','quarantined','deleted')),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (assignment_id,order_id) REFERENCES assignments(id,order_id)
);
CREATE INDEX order_attachments_order_idx ON order_attachments(order_id,id) WHERE status='ready';

CREATE TABLE support_tickets (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    opened_by bigint NOT NULL REFERENCES accounts(id),
    order_id bigint REFERENCES orders(id),
    assigned_to bigint REFERENCES accounts(id),
    subject text NOT NULL CHECK (length(btrim(subject)) BETWEEN 1 AND 200),
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','in_progress','resolved','closed')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX support_tickets_owner_idx ON support_tickets(opened_by,updated_at DESC);
CREATE INDEX support_tickets_queue_idx ON support_tickets(status,updated_at,id);

CREATE TABLE ticket_participants (
    ticket_id bigint NOT NULL REFERENCES support_tickets(id),
    account_id bigint NOT NULL REFERENCES accounts(id),
    PRIMARY KEY (ticket_id,account_id)
);

CREATE TABLE support_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    ticket_id bigint NOT NULL,
    sender_id bigint NOT NULL,
    body text NOT NULL CHECK (length(btrim(body)) BETWEEN 1 AND 4000),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (ticket_id,sender_id) REFERENCES ticket_participants(ticket_id,account_id)
);
CREATE INDEX support_messages_ticket_idx ON support_messages(ticket_id,id);

CREATE TABLE notifications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES accounts(id),
    event_type text NOT NULL,
    order_id bigint REFERENCES orders(id),
    title text NOT NULL,
    body text NOT NULL,
    read_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notifications_account_idx ON notifications(account_id,id DESC);
CREATE INDEX notifications_unread_idx ON notifications(account_id,id DESC) WHERE read_at IS NULL;

CREATE TABLE audit_log (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id bigint REFERENCES accounts(id),
    organization_id bigint REFERENCES organizations(id),
    action text NOT NULL,
    entity_type text NOT NULL,
    entity_id bigint,
    metadata jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(metadata)='object'),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_org_idx ON audit_log(organization_id,id DESC);
CREATE INDEX audit_log_actor_idx ON audit_log(actor_id,id DESC);

CREATE TABLE outbox_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_key text NOT NULL UNIQUE,
    event_type text NOT NULL,
    aggregate_type text NOT NULL,
    aggregate_id bigint NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload)='object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX outbox_events_queue_idx ON outbox_events(next_attempt_at,id) WHERE published_at IS NULL;

COMMIT;
