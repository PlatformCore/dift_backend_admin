-- migrations/001_initial_schema.sql
-- Full schema for ride-admin-service
-- Run with: golang-migrate or goose

-- ─── Extensions ───────────────────────────────────────────────────────────────
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";
CREATE EXTENSION IF NOT EXISTS "pg_trgm";     -- trigram full-text search
CREATE EXTENSION IF NOT EXISTS "btree_gist";  -- range overlaps

-- ─── Admins ───────────────────────────────────────────────────────────────────
CREATE TABLE admins (
    id                  UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    email               VARCHAR(255) NOT NULL UNIQUE,
    username            VARCHAR(100) NOT NULL UNIQUE,
    password_hash       TEXT NOT NULL,
    full_name           VARCHAR(255) NOT NULL,
    roles               TEXT[] NOT NULL DEFAULT '{}',
    extra_permissions   TEXT[] NOT NULL DEFAULT '{}',
    revoked_permissions TEXT[] NOT NULL DEFAULT '{}',
    status              VARCHAR(20) NOT NULL DEFAULT 'active'
                            CHECK (status IN ('active','inactive','suspended')),
    mfa_enabled         BOOLEAN NOT NULL DEFAULT FALSE,
    mfa_secret          TEXT,
    last_login_at       TIMESTAMPTZ,
    created_by          UUID,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_admins_email  ON admins (email);
CREATE INDEX idx_admins_status ON admins (status);

-- ─── Coupons ──────────────────────────────────────────────────────────────────
CREATE TABLE coupons (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    code            VARCHAR(32) NOT NULL UNIQUE,
    name            VARCHAR(255) NOT NULL,
    description     TEXT,
    campaign_id     UUID,

    -- Discount
    discount_type   VARCHAR(20) NOT NULL
                        CHECK (discount_type IN ('flat','percentage','free_ride','delivery','cashback')),
    discount_amount NUMERIC(12,4) NOT NULL CHECK (discount_amount > 0),
    max_discount    NUMERIC(12,4),

    -- Usage limits
    total_quota     INTEGER NOT NULL DEFAULT -1,   -- -1 = unlimited
    per_user_quota  INTEGER NOT NULL DEFAULT 1,
    total_used      INTEGER NOT NULL DEFAULT 0,

    -- Eligibility rules (stored as JSONB for flexibility)
    rules           JSONB NOT NULL DEFAULT '{}',

    -- Targeting
    targeting_scope VARCHAR(20) NOT NULL DEFAULT 'all'
                        CHECK (targeting_scope IN ('all','targeted','segment')),
    targeting_users UUID[],
    targeting_segment JSONB,

    status          VARCHAR(20) NOT NULL DEFAULT 'draft'
                        CHECK (status IN ('draft','active','paused','expired','deleted')),
    start_at        TIMESTAMPTZ NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL,

    created_by      UUID NOT NULL REFERENCES admins(id),
    updated_by      UUID NOT NULL REFERENCES admins(id),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_coupons_code       ON coupons (code);
CREATE INDEX idx_coupons_status     ON coupons (status);
CREATE INDEX idx_coupons_expires_at ON coupons (expires_at);
CREATE INDEX idx_coupons_campaign   ON coupons (campaign_id);
CREATE INDEX idx_coupons_search     ON coupons USING gin (name gin_trgm_ops);

-- ─── Promotions ───────────────────────────────────────────────────────────────
CREATE TABLE promotions (
    id             UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    type           VARCHAR(30) NOT NULL
                       CHECK (type IN ('banner','cashback','discount','free_ride','referral','event')),
    status         VARCHAR(20) NOT NULL DEFAULT 'draft'
                       CHECK (status IN ('draft','scheduled','active','ended','deleted')),
    title          VARCHAR(500) NOT NULL,
    description    TEXT,
    terms_url      TEXT,
    action_url     TEXT,
    action_label   VARCHAR(100),
    coupon_id      UUID REFERENCES coupons(id),
    targeting      JSONB,
    display_order  INTEGER NOT NULL DEFAULT 0,
    is_highlighted BOOLEAN NOT NULL DEFAULT FALSE,
    tags           TEXT[] NOT NULL DEFAULT '{}',
    start_at       TIMESTAMPTZ NOT NULL,
    end_at         TIMESTAMPTZ NOT NULL,
    created_by     UUID NOT NULL REFERENCES admins(id),
    updated_by     UUID NOT NULL REFERENCES admins(id),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_promotions_status  ON promotions (status);
CREATE INDEX idx_promotions_dates   ON promotions USING gist (tstzrange(start_at, end_at));
CREATE INDEX idx_promotions_search  ON promotions USING gin (title gin_trgm_ops);

-- ─── Promotion Banners ────────────────────────────────────────────────────────
CREATE TABLE promotion_banners (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    promotion_id UUID NOT NULL REFERENCES promotions(id) ON DELETE CASCADE,
    media_type   VARCHAR(20) NOT NULL
                     CHECK (media_type IN ('banner','thumbnail','square','deep_link')),
    s3_key       TEXT NOT NULL,
    public_url   TEXT NOT NULL,
    width        INTEGER,
    height       INTEGER,
    size_bytes   BIGINT,
    mime_type    VARCHAR(50),
    alt_text     TEXT,
    deep_link    TEXT,
    sort_order   INTEGER NOT NULL DEFAULT 0,
    is_active    BOOLEAN NOT NULL DEFAULT TRUE,
    uploaded_by  UUID NOT NULL REFERENCES admins(id),
    uploaded_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_banners_promotion ON promotion_banners (promotion_id, is_active);

-- ─── Members (shadow table — source of truth is member-service) ──────────────
-- This is a projection/cache for admin filtering and privilege management.
CREATE TABLE member_users (
    id                UUID PRIMARY KEY,   -- mirrors member-service user ID
    status            VARCHAR(20) NOT NULL DEFAULT 'active',
    email             VARCHAR(255),
    phone             VARCHAR(30),
    full_name         VARCHAR(255),
    country_code      CHAR(2),
    total_trips       INTEGER NOT NULL DEFAULT 0,
    privileged_coupons UUID[] NOT NULL DEFAULT '{}',
    blocked_at        TIMESTAMPTZ,
    blocked_by        UUID,
    blocked_reason    TEXT,
    deleted_at        TIMESTAMPTZ,
    last_active_at    TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_users_status   ON member_users (status);
CREATE INDEX idx_users_email    ON member_users (email);
CREATE INDEX idx_users_phone    ON member_users (phone);
CREATE INDEX idx_users_search   ON member_users USING gin (full_name gin_trgm_ops);
CREATE INDEX idx_users_created  ON member_users (created_at);

CREATE TABLE member_drivers (
    id                  UUID PRIMARY KEY,
    status              VARCHAR(20) NOT NULL DEFAULT 'pending',
    email               VARCHAR(255),
    phone               VARCHAR(30),
    full_name           VARCHAR(255),
    license_number      VARCHAR(50),
    license_expiry      DATE,
    national_id         VARCHAR(50),
    vehicle_type        VARCHAR(30),
    vehicle_plate       VARCHAR(20),
    primary_zone_id     UUID,
    verification_status VARCHAR(20) NOT NULL DEFAULT 'pending'
                            CHECK (verification_status IN ('pending','reviewing','approved','rejected')),
    verification_note   TEXT,
    verified_at         TIMESTAMPTZ,
    verified_by         UUID,
    total_trips         INTEGER NOT NULL DEFAULT 0,
    rating              NUMERIC(3,2),
    acceptance_rate     NUMERIC(5,2),
    cancellation_rate   NUMERIC(5,2),
    privileged_coupons  UUID[] NOT NULL DEFAULT '{}',
    documents           JSONB NOT NULL DEFAULT '{}',
    blocked_at          TIMESTAMPTZ,
    blocked_reason      TEXT,
    deleted_at          TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_drivers_status      ON member_drivers (status);
CREATE INDEX idx_drivers_verification ON member_drivers (verification_status);
CREATE INDEX idx_drivers_zone        ON member_drivers (primary_zone_id);
CREATE INDEX idx_drivers_search      ON member_drivers USING gin (full_name gin_trgm_ops);

-- ─── Zones (Geofence) ─────────────────────────────────────────────────────────
CREATE TABLE pricing_zones (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    name        VARCHAR(255) NOT NULL,
    code        VARCHAR(20) NOT NULL UNIQUE,
    description TEXT,
    boundary    JSONB NOT NULL,   -- array of {lat, lng} points
    parent_id   UUID REFERENCES pricing_zones(id),
    is_active   BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_zones_code   ON pricing_zones (code);
CREATE INDEX idx_zones_active ON pricing_zones (is_active);

-- ─── Pricing Configs ──────────────────────────────────────────────────────────
CREATE TABLE pricing_configs (
    id                    UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    zone_id               UUID REFERENCES pricing_zones(id),  -- NULL = global
    base_fare             NUMERIC(12,4) NOT NULL DEFAULT 0,
    price_per_km          NUMERIC(12,4) NOT NULL DEFAULT 0,
    price_per_min         NUMERIC(12,4) NOT NULL DEFAULT 0,
    min_fare              NUMERIC(12,4) NOT NULL DEFAULT 0,
    cancel_fee            NUMERIC(12,4) NOT NULL DEFAULT 0,
    platform_fee_pct      NUMERIC(6,4) NOT NULL DEFAULT 20,
    driver_share_pct      NUMERIC(6,4) NOT NULL DEFAULT 80,
    fuel_surcharge        NUMERIC(12,4) NOT NULL DEFAULT 0,
    fuel_multiplier       NUMERIC(8,4) NOT NULL DEFAULT 1,
    promotion_discount_pct NUMERIC(6,4) NOT NULL DEFAULT 0,
    weather_rules         JSONB NOT NULL DEFAULT '[]',
    traffic_rules         JSONB NOT NULL DEFAULT '[]',
    time_of_day_rules     JSONB NOT NULL DEFAULT '[]',
    demand_supply         JSONB NOT NULL DEFAULT '{}',
    version               INTEGER NOT NULL DEFAULT 1,
    effective_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at            TIMESTAMPTZ,
    cache_key             TEXT NOT NULL,
    created_by            UUID NOT NULL REFERENCES admins(id),
    updated_by            UUID NOT NULL REFERENCES admins(id),
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (zone_id)  -- one config per zone (NULL = global)
);

CREATE INDEX idx_pricing_zone     ON pricing_configs (zone_id);
CREATE INDEX idx_pricing_effective ON pricing_configs (effective_at);

-- ─── Reports ──────────────────────────────────────────────────────────────────
CREATE TABLE report_requests (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    type         VARCHAR(50) NOT NULL,
    format       VARCHAR(10) NOT NULL CHECK (format IN ('pdf','xlsx','csv','json')),
    title        VARCHAR(500) NOT NULL,
    description  TEXT,
    from_date    TIMESTAMPTZ NOT NULL,
    to_date      TIMESTAMPTZ NOT NULL,
    granularity  VARCHAR(10) NOT NULL,
    filters      JSONB NOT NULL DEFAULT '{}',
    group_by     TEXT[] NOT NULL DEFAULT '{}',
    status       VARCHAR(20) NOT NULL DEFAULT 'pending'
                     CHECK (status IN ('pending','processing','ready','failed')),
    output_url   TEXT,
    error_msg    TEXT,
    file_size    BIGINT,
    is_scheduled BOOLEAN NOT NULL DEFAULT FALSE,
    cron_expr    TEXT,
    next_run_at  TIMESTAMPTZ,
    requested_by UUID NOT NULL REFERENCES admins(id),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ
);

CREATE INDEX idx_reports_status       ON report_requests (status);
CREATE INDEX idx_reports_requested_by ON report_requests (requested_by);
CREATE INDEX idx_reports_type         ON report_requests (type);

-- ─── Audit Log ────────────────────────────────────────────────────────────────
CREATE TABLE audit_logs (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    actor_id     UUID NOT NULL,
    trace_id     TEXT,
    action       VARCHAR(50) NOT NULL,
    resource     VARCHAR(100) NOT NULL,
    resource_id  TEXT,
    before_state JSONB,
    after_state  JSONB,
    ip_address   INET,
    user_agent   TEXT,
    occurred_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
) PARTITION BY RANGE (occurred_at);

-- Monthly partitions (create manually or via cron)
CREATE TABLE audit_logs_2025_01 PARTITION OF audit_logs
    FOR VALUES FROM ('2025-01-01') TO ('2025-02-01');
CREATE TABLE audit_logs_2025_02 PARTITION OF audit_logs
    FOR VALUES FROM ('2025-02-01') TO ('2025-03-01');
-- ... add more as needed

CREATE INDEX idx_audit_actor    ON audit_logs (actor_id, occurred_at);
CREATE INDEX idx_audit_resource ON audit_logs (resource, resource_id);
CREATE INDEX idx_audit_action   ON audit_logs (action, occurred_at);

-- ─── Auto-update updated_at trigger ──────────────────────────────────────────
CREATE OR REPLACE FUNCTION update_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_admins_updated_at    BEFORE UPDATE ON admins    FOR EACH ROW EXECUTE FUNCTION update_updated_at();
CREATE TRIGGER trg_coupons_updated_at   BEFORE UPDATE ON coupons   FOR EACH ROW EXECUTE FUNCTION update_updated_at();
CREATE TRIGGER trg_promotions_updated_at BEFORE UPDATE ON promotions FOR EACH ROW EXECUTE FUNCTION update_updated_at();
CREATE TRIGGER trg_pricing_updated_at   BEFORE UPDATE ON pricing_configs FOR EACH ROW EXECUTE FUNCTION update_updated_at();
