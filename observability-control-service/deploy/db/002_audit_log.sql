-- Migration: add audit_log table
-- Run after init.sql

CREATE TABLE IF NOT EXISTS audit_log (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    tenant_id   UUID REFERENCES tenants(id) ON DELETE SET NULL,
    actor       TEXT NOT NULL DEFAULT 'system',
    actor_ip    TEXT NOT NULL DEFAULT '',
    action      TEXT NOT NULL,
    resource    TEXT NOT NULL DEFAULT '',
    outcome     TEXT NOT NULL DEFAULT 'success' CHECK (outcome IN ('success','failure','denied')),
    details     JSONB NOT NULL DEFAULT '{}',
    trace_id    TEXT,
    request_id  TEXT,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_audit_log_tenant     ON audit_log(tenant_id);
CREATE INDEX idx_audit_log_actor      ON audit_log(actor);
CREATE INDEX idx_audit_log_action     ON audit_log(action);
CREATE INDEX idx_audit_log_occurred   ON audit_log(occurred_at DESC);
CREATE INDEX idx_audit_log_trace      ON audit_log(trace_id) WHERE trace_id IS NOT NULL;

-- Partition hint for Postgres 16+ (optional, for very high volume)
-- Consider pg_partman for time-based partitioning on occurred_at
