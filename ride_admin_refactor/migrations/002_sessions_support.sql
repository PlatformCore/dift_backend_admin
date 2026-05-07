-- migrations/002_sessions_support.sql
-- Admin sessions table + support tickets + partner tables

-- ─── Admin Sessions ───────────────────────────────────────────────────────────
CREATE TABLE admin_sessions (
    id             UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    admin_id       UUID NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
    token_id       TEXT NOT NULL UNIQUE,    -- JWT jti claim
    ip_address     INET,
    user_agent     TEXT,
    mfa_verified   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at     TIMESTAMPTZ NOT NULL,
    last_seen_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked        BOOLEAN NOT NULL DEFAULT FALSE,
    revoked_at     TIMESTAMPTZ,
    revoked_reason TEXT
);

CREATE INDEX idx_sessions_admin_id  ON admin_sessions (admin_id);
CREATE INDEX idx_sessions_token_id  ON admin_sessions (token_id);
CREATE INDEX idx_sessions_expires   ON admin_sessions (expires_at);
CREATE INDEX idx_sessions_active    ON admin_sessions (admin_id, revoked, expires_at)
    WHERE revoked = FALSE;

-- Auto-cleanup: delete expired sessions older than 30 days
CREATE OR REPLACE FUNCTION cleanup_expired_sessions() RETURNS VOID AS $$
BEGIN
    DELETE FROM admin_sessions WHERE expires_at < NOW() - INTERVAL '30 days';
END;
$$ LANGUAGE plpgsql;

-- ─── Support Tickets ──────────────────────────────────────────────────────────
CREATE TABLE support_tickets (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    ref_number      TEXT NOT NULL UNIQUE,
    status          VARCHAR(20) NOT NULL DEFAULT 'open'
                        CHECK (status IN ('open','in_progress','pending_user','resolved','closed','escalated')),
    priority        VARCHAR(10) NOT NULL DEFAULT 'medium'
                        CHECK (priority IN ('low','medium','high','critical')),
    category        VARCHAR(30) NOT NULL,
    subject         VARCHAR(300) NOT NULL,
    description     TEXT,
    reporter_id     UUID NOT NULL,
    reporter_type   VARCHAR(10) NOT NULL CHECK (reporter_type IN ('user','driver')),
    assigned_to     UUID REFERENCES admins(id),
    assigned_at     TIMESTAMPTZ,
    ride_id         UUID,
    order_id        UUID,
    coupon_id       UUID,
    tags            TEXT[] NOT NULL DEFAULT '{}',
    first_response_at TIMESTAMPTZ,
    resolved_at     TIMESTAMPTZ,
    sla_breached    BOOLEAN NOT NULL DEFAULT FALSE,
    due_at          TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_tickets_status      ON support_tickets (status, created_at);
CREATE INDEX idx_tickets_priority    ON support_tickets (priority, due_at);
CREATE INDEX idx_tickets_assigned    ON support_tickets (assigned_to) WHERE assigned_to IS NOT NULL;
CREATE INDEX idx_tickets_reporter    ON support_tickets (reporter_id, reporter_type);
CREATE INDEX idx_tickets_due         ON support_tickets (due_at) WHERE status NOT IN ('resolved','closed');
CREATE INDEX idx_tickets_ref         ON support_tickets (ref_number);

-- Auto-generate ref_number: TKT-YYYYMMDD-NNNN
CREATE SEQUENCE ticket_daily_seq START 1;
CREATE OR REPLACE FUNCTION generate_ticket_ref() RETURNS TRIGGER AS $$
BEGIN
    NEW.ref_number := 'TKT-' || TO_CHAR(NOW(), 'YYYYMMDD') || '-' ||
                      LPAD(nextval('ticket_daily_seq')::TEXT, 4, '0');
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_ticket_ref BEFORE INSERT ON support_tickets
    FOR EACH ROW WHEN (NEW.ref_number IS NULL OR NEW.ref_number = '')
    EXECUTE FUNCTION generate_ticket_ref();

CREATE TRIGGER trg_tickets_updated_at BEFORE UPDATE ON support_tickets
    FOR EACH ROW EXECUTE FUNCTION update_updated_at();

-- ─── Ticket Comments ──────────────────────────────────────────────────────────
CREATE TABLE ticket_comments (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    ticket_id   UUID NOT NULL REFERENCES support_tickets(id) ON DELETE CASCADE,
    author_id   UUID NOT NULL,
    author_type VARCHAR(10) NOT NULL CHECK (author_type IN ('admin','user','system')),
    body        TEXT NOT NULL,
    is_internal BOOLEAN NOT NULL DEFAULT FALSE,
    attachments TEXT[] NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_comments_ticket ON ticket_comments (ticket_id, created_at);

-- ─── Partners ─────────────────────────────────────────────────────────────────
CREATE TABLE partners (
    id               UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    type             VARCHAR(30) NOT NULL,
    status           VARCHAR(20) NOT NULL DEFAULT 'pending'
                         CHECK (status IN ('pending','active','suspended','closed','deleted')),
    name             VARCHAR(255) NOT NULL,
    slug             VARCHAR(100) NOT NULL UNIQUE,
    description      TEXT,
    email            VARCHAR(255),
    phone            VARCHAR(30),
    website          TEXT,
    address          TEXT,
    city             VARCHAR(100),
    province         VARCHAR(100),
    country          CHAR(2) DEFAULT 'TH',
    postal_code      VARCHAR(10),
    lat              NUMERIC(10,7),
    lng              NUMERIC(10,7),
    zone_id          UUID REFERENCES pricing_zones(id),
    tax_id           VARCHAR(50),
    bank_account_id  UUID,
    commission_pct   NUMERIC(6,4) NOT NULL DEFAULT 20,
    delivery_fee     NUMERIC(12,4) NOT NULL DEFAULT 0,
    min_order_amount NUMERIC(12,4) NOT NULL DEFAULT 0,
    logo_url         TEXT,
    cover_url        TEXT,
    gallery_urls     TEXT[] NOT NULL DEFAULT '{}',
    schedule         JSONB NOT NULL DEFAULT '[]',
    average_rating   NUMERIC(3,2) DEFAULT 0,
    total_orders     INTEGER NOT NULL DEFAULT 0,
    is_verified      BOOLEAN NOT NULL DEFAULT FALSE,
    is_featured      BOOLEAN NOT NULL DEFAULT FALSE,
    tags             TEXT[] NOT NULL DEFAULT '{}',
    owner_id         UUID,
    owner_type       VARCHAR(20),
    suspended_at     TIMESTAMPTZ,
    suspended_by     UUID REFERENCES admins(id),
    suspended_reason TEXT,
    created_by       UUID NOT NULL REFERENCES admins(id),
    updated_by       UUID NOT NULL REFERENCES admins(id),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_partners_status   ON partners (status);
CREATE INDEX idx_partners_type     ON partners (type);
CREATE INDEX idx_partners_zone     ON partners (zone_id);
CREATE INDEX idx_partners_featured ON partners (is_featured) WHERE is_featured = TRUE;
CREATE INDEX idx_partners_search   ON partners USING gin (name gin_trgm_ops);
CREATE INDEX idx_partners_slug     ON partners (slug);
CREATE INDEX idx_partners_location ON partners (lat, lng) WHERE lat IS NOT NULL;

CREATE TRIGGER trg_partners_updated_at BEFORE UPDATE ON partners
    FOR EACH ROW EXECUTE FUNCTION update_updated_at();

-- ─── Catalog Items ────────────────────────────────────────────────────────────
CREATE TABLE catalog_items (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    partner_id  UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
    sku         VARCHAR(100),
    name        VARCHAR(255) NOT NULL,
    description TEXT,
    category    VARCHAR(100),
    price       NUMERIC(12,4) NOT NULL CHECK (price >= 0),
    sale_price  NUMERIC(12,4),
    currency    CHAR(3) NOT NULL DEFAULT 'THB',
    image_url   TEXT,
    is_available BOOLEAN NOT NULL DEFAULT TRUE,
    sort_order  INTEGER NOT NULL DEFAULT 0,
    tags        TEXT[] NOT NULL DEFAULT '{}',
    metadata    JSONB NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT catalog_sale_price_check CHECK (sale_price IS NULL OR sale_price <= price)
);

CREATE INDEX idx_catalog_partner   ON catalog_items (partner_id, is_available);
CREATE INDEX idx_catalog_category  ON catalog_items (category);
CREATE INDEX idx_catalog_sort      ON catalog_items (partner_id, sort_order);

CREATE TRIGGER trg_catalog_updated_at BEFORE UPDATE ON catalog_items
    FOR EACH ROW EXECUTE FUNCTION update_updated_at();

-- ─── Password Reset Tokens ────────────────────────────────────────────────────
CREATE TABLE admin_password_resets (
    token      TEXT PRIMARY KEY,
    admin_id   UUID NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL,
    used       BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_pwd_reset_admin ON admin_password_resets (admin_id);
