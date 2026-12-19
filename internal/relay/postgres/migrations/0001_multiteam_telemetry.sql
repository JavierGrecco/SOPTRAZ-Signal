-- Initial shared Relay schema: tenancy, transactional ingest and telemetry history.
-- This migration is applied atomically by internal/relay/postgres_migrate.go.
-- The application role must be distinct from the migration/owner role.
-- signal-migration-statement
CREATE SCHEMA IF NOT EXISTS signal;
-- signal-migration-statement
CREATE TABLE signal.tenants (
    tenant_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'closed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- signal-migration-statement
CREATE TABLE signal.teams (
    tenant_id UUID NOT NULL REFERENCES signal.tenants (tenant_id) ON DELETE RESTRICT,
    team_id UUID NOT NULL DEFAULT gen_random_uuid(),
    slug TEXT NOT NULL,
    display_name TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'closed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, team_id),
    UNIQUE (tenant_id, slug)
);
-- signal-migration-statement
CREATE TABLE signal.tenant_data_policies (
    tenant_id UUID PRIMARY KEY REFERENCES signal.tenants (tenant_id) ON DELETE RESTRICT,
    history_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    history_retention_days INTEGER NOT NULL CHECK (history_retention_days BETWEEN 1 AND 3650),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- signal-migration-statement
CREATE TABLE signal.devices (
    tenant_id UUID NOT NULL,
    device_id VARCHAR(128) NOT NULL,
    team_id UUID NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    platform VARCHAR(64) NOT NULL DEFAULT '',
    architecture VARCHAR(32) NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'retired')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, device_id),
    UNIQUE (tenant_id, team_id, device_id),
    FOREIGN KEY (tenant_id, team_id) REFERENCES signal.teams (tenant_id, team_id) ON DELETE RESTRICT
);
-- signal-migration-statement
CREATE TABLE signal.node_credentials (
    tenant_id UUID NOT NULL,
    device_id VARCHAR(128) NOT NULL,
    token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    generation BIGINT NOT NULL CHECK (generation > 0),
    issued_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, device_id),
    FOREIGN KEY (tenant_id, device_id) REFERENCES signal.devices (tenant_id, device_id) ON DELETE RESTRICT,
    CHECK (revoked_at IS NULL OR revoked_at >= issued_at)
);
-- signal-migration-statement
CREATE TABLE signal.node_replay_state (
    tenant_id UUID NOT NULL,
    device_id VARCHAR(128) NOT NULL,
    session_id VARCHAR(64) NOT NULL,
    sequence_no BIGINT NOT NULL CHECK (sequence_no > 0),
    sent_at TIMESTAMPTZ NOT NULL,
    received_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, device_id),
    FOREIGN KEY (tenant_id, device_id) REFERENCES signal.devices (tenant_id, device_id) ON DELETE RESTRICT
);
-- signal-migration-statement
CREATE TABLE signal.node_ingest_batches (
    batch_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    team_id UUID NOT NULL,
    device_id VARCHAR(128) NOT NULL,
    session_id VARCHAR(64) NOT NULL,
    sequence_no BIGINT NOT NULL CHECK (sequence_no > 0),
    protocol_version VARCHAR(64) NOT NULL,
    sent_at TIMESTAMPTZ NOT NULL,
    received_at TIMESTAMPTZ NOT NULL,
    observation_count INTEGER NOT NULL CHECK (observation_count BETWEEN 1 AND 256),
    UNIQUE (tenant_id, device_id, session_id, sequence_no),
    UNIQUE (tenant_id, device_id, session_id, sequence_no, batch_id),
    FOREIGN KEY (tenant_id, team_id, device_id) REFERENCES signal.devices (tenant_id, team_id, device_id) ON DELETE RESTRICT
);
-- signal-migration-statement
CREATE TABLE signal.node_observation_history (
    history_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    team_id UUID NOT NULL,
    device_id VARCHAR(128) NOT NULL,
    batch_id UUID NOT NULL,
    session_id VARCHAR(64) NOT NULL,
    sequence_no BIGINT NOT NULL,
    observation_id VARCHAR(128) NOT NULL,
    producer_product VARCHAR(32) NOT NULL CHECK (producer_product IN ('soptraz', 'phonebox', 'signal', 'other')),
    producer_component VARCHAR(128) NOT NULL,
    producer_version VARCHAR(64) NOT NULL,
    adapter_id VARCHAR(128) NOT NULL,
    adapter_version VARCHAR(64) NOT NULL,
    collector_family VARCHAR(128) NOT NULL,
    measurement_path VARCHAR(256) NOT NULL,
    independence_group VARCHAR(128) NOT NULL,
    metric_name VARCHAR(128) NOT NULL,
    metric_unit VARCHAR(32) NOT NULL,
    metric_scope VARCHAR(32) NOT NULL CHECK (metric_scope IN ('host', 'process', 'device', 'volume', 'interface', 'service', 'application')),
    scope_id VARCHAR(128) NOT NULL DEFAULT '',
    availability VARCHAR(32) NOT NULL CHECK (availability IN ('available', 'partial', 'unknown', 'unavailable', 'unsupported', 'blocked', 'error')),
    value_json JSONB NOT NULL CHECK (jsonb_typeof(value_json) IN ('number', 'string', 'boolean', 'null')),
    observed_at TIMESTAMPTZ NOT NULL,
    collected_at TIMESTAMPTZ NOT NULL,
    received_at TIMESTAMPTZ NOT NULL,
    window_start TIMESTAMPTZ,
    window_end TIMESTAMPTZ,
    sample_count INTEGER NOT NULL CHECK (sample_count > 0),
    coverage VARCHAR(16) NOT NULL CHECK (coverage IN ('complete', 'partial', 'unknown')),
    limitations JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(limitations) = 'array'),
    observation_json JSONB NOT NULL CHECK (jsonb_typeof(observation_json) = 'object'),
    UNIQUE (tenant_id, device_id, session_id, sequence_no, observation_id),
    FOREIGN KEY (tenant_id, team_id, device_id) REFERENCES signal.devices (tenant_id, team_id, device_id) ON DELETE RESTRICT,
    FOREIGN KEY (tenant_id, device_id, session_id, sequence_no) REFERENCES signal.node_ingest_batches (tenant_id, device_id, session_id, sequence_no) ON DELETE CASCADE,
    FOREIGN KEY (batch_id) REFERENCES signal.node_ingest_batches (batch_id) ON DELETE CASCADE,
    CHECK (window_end IS NULL OR window_start IS NOT NULL),
    CHECK (window_start IS NULL OR window_end >= window_start)
);
-- signal-migration-statement
CREATE TABLE signal.node_latest_observations (
    tenant_id UUID NOT NULL,
    team_id UUID NOT NULL,
    device_id VARCHAR(128) NOT NULL,
    producer_product VARCHAR(32) NOT NULL CHECK (producer_product IN ('soptraz', 'phonebox', 'signal', 'other')),
    adapter_id VARCHAR(128) NOT NULL,
    measurement_path VARCHAR(256) NOT NULL,
    metric_name VARCHAR(128) NOT NULL,
    metric_scope VARCHAR(32) NOT NULL CHECK (metric_scope IN ('host', 'process', 'device', 'volume', 'interface', 'service', 'application')),
    scope_id VARCHAR(128) NOT NULL DEFAULT '',
    availability VARCHAR(32) NOT NULL CHECK (availability IN ('available', 'partial', 'unknown', 'unavailable', 'unsupported', 'blocked', 'error')),
    value_json JSONB NOT NULL CHECK (jsonb_typeof(value_json) IN ('number', 'string', 'boolean', 'null')),
    metric_unit VARCHAR(32) NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    collected_at TIMESTAMPTZ NOT NULL,
    received_at TIMESTAMPTZ NOT NULL,
    observation_json JSONB NOT NULL CHECK (jsonb_typeof(observation_json) = 'object'),
    CHECK (metric_scope = 'host' OR scope_id <> ''),
    PRIMARY KEY (tenant_id, device_id, producer_product, adapter_id, measurement_path, metric_name, metric_scope, scope_id),
    FOREIGN KEY (tenant_id, team_id, device_id) REFERENCES signal.devices (tenant_id, team_id, device_id) ON DELETE RESTRICT
);
-- signal-migration-statement
CREATE TABLE signal.principals (
    tenant_id UUID NOT NULL,
    principal_id UUID NOT NULL DEFAULT gen_random_uuid(),
    issuer TEXT NOT NULL,
    external_subject TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, principal_id),
    UNIQUE (tenant_id, issuer, external_subject),
    FOREIGN KEY (tenant_id) REFERENCES signal.tenants (tenant_id) ON DELETE RESTRICT
);
-- signal-migration-statement
CREATE TABLE signal.role_assignments (
    assignment_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    principal_id UUID NOT NULL,
    team_id UUID,
    role TEXT NOT NULL CHECK (role IN ('tenant_admin', 'team_admin', 'operator', 'viewer')),
    granted_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    granted_by UUID,
    FOREIGN KEY (tenant_id, principal_id) REFERENCES signal.principals (tenant_id, principal_id) ON DELETE RESTRICT,
    FOREIGN KEY (tenant_id, team_id) REFERENCES signal.teams (tenant_id, team_id) ON DELETE RESTRICT,
    FOREIGN KEY (tenant_id, granted_by) REFERENCES signal.principals (tenant_id, principal_id) ON DELETE RESTRICT,
    CHECK ((role = 'tenant_admin' AND team_id IS NULL) OR (role <> 'tenant_admin' AND team_id IS NOT NULL))
);
-- signal-migration-statement
CREATE UNIQUE INDEX role_assignment_tenant_unique
    ON signal.role_assignments (tenant_id, principal_id, role)
    WHERE team_id IS NULL;
-- signal-migration-statement
CREATE UNIQUE INDEX role_assignment_team_unique
    ON signal.role_assignments (tenant_id, principal_id, role, team_id)
    WHERE team_id IS NOT NULL;
-- signal-migration-statement
CREATE TABLE signal.audit_events (
    event_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    actor_principal_id UUID,
    action VARCHAR(128) NOT NULL,
    target_type VARCHAR(64) NOT NULL,
    target_id VARCHAR(256) NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
    FOREIGN KEY (tenant_id) REFERENCES signal.tenants (tenant_id) ON DELETE RESTRICT,
    FOREIGN KEY (tenant_id, actor_principal_id) REFERENCES signal.principals (tenant_id, principal_id) ON DELETE RESTRICT
);
-- signal-migration-statement
CREATE INDEX node_ingest_batches_device_received_idx
    ON signal.node_ingest_batches (tenant_id, device_id, received_at DESC);
-- signal-migration-statement
CREATE INDEX node_ingest_batches_team_received_idx
    ON signal.node_ingest_batches (tenant_id, team_id, received_at DESC);
-- signal-migration-statement
CREATE INDEX node_observation_history_device_time_idx
    ON signal.node_observation_history (tenant_id, device_id, observed_at DESC, history_id DESC);
-- signal-migration-statement
CREATE INDEX node_observation_history_team_time_idx
    ON signal.node_observation_history (tenant_id, team_id, observed_at DESC, history_id DESC);
-- signal-migration-statement
CREATE INDEX node_observation_history_metric_time_idx
    ON signal.node_observation_history (
        tenant_id, device_id, producer_product, adapter_id, measurement_path,
        metric_name, metric_scope, scope_id, observed_at DESC, history_id DESC
    );
-- signal-migration-statement
CREATE INDEX node_latest_observations_device_idx
    ON signal.node_latest_observations (tenant_id, device_id);
-- signal-migration-statement
CREATE INDEX audit_events_tenant_time_idx
    ON signal.audit_events (tenant_id, occurred_at DESC, event_id DESC);
-- signal-migration-statement
ALTER TABLE signal.tenants ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.tenants FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.tenants
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.teams ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.teams FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.teams
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.tenant_data_policies ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.tenant_data_policies FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.tenant_data_policies
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.devices ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.devices FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.devices
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.node_credentials ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.node_credentials FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.node_credentials
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
CREATE POLICY credential_hash_lookup ON signal.node_credentials
    FOR SELECT
    USING (token_hash = decode(NULLIF(current_setting('signal.credential_hash', TRUE), ''), 'hex'));
-- signal-migration-statement
ALTER TABLE signal.node_replay_state ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.node_replay_state FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.node_replay_state
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.node_ingest_batches ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.node_ingest_batches FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.node_ingest_batches
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.node_observation_history ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.node_observation_history FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.node_observation_history
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.node_latest_observations ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.node_latest_observations FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.node_latest_observations
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.principals ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.principals FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.principals
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.role_assignments ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.role_assignments FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.role_assignments
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
-- signal-migration-statement
ALTER TABLE signal.audit_events ENABLE ROW LEVEL SECURITY;
-- signal-migration-statement
ALTER TABLE signal.audit_events FORCE ROW LEVEL SECURITY;
-- signal-migration-statement
CREATE POLICY tenant_scope ON signal.audit_events
    USING (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid);
