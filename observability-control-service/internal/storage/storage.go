// Package storage provides data-access repositories backed by PostgreSQL and Redis.
// Postgres: durable state (rules, history, silences, tenants, API keys, scrape targets)
// Redis:    ephemeral / fast state (dedup windows, rate-limit counters, session cache)
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // pgx driver for database/sql
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/observability-control/internal/config"
)

// ── Connection factories ─────────────────────────────────────────────────────

// NewPostgres opens a pgx-backed *sql.DB with connection-pool settings.
func NewPostgres(cfg config.StorageConfig, log *zap.Logger) (*sql.DB, error) {
	db, err := sql.Open("pgx", cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}

	maxConns := cfg.MaxConns
	if maxConns <= 0 {
		maxConns = 20
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns / 2)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("postgres ping: %w", err)
	}

	log.Info("postgres connected", zap.String("dsn_masked", maskDSN(cfg.DSN)))
	return db, nil
}

// NewRedis creates a Redis client with health check.
func NewRedis(cfg config.RedisConfig, log *zap.Logger) (*redis.Client, error) {
	rdb := redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Password:     cfg.Password,
		DB:           cfg.DB,
		PoolSize:     cfg.PoolSize,
		MinIdleConns: cfg.PoolSize / 4,
		DialTimeout:  5 * time.Second,
		ReadTimeout:  3 * time.Second,
		WriteTimeout: 3 * time.Second,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis ping: %w", err)
	}

	log.Info("redis connected", zap.String("addr", cfg.Addr))
	return rdb, nil
}

// ── Alert Rule Repository ────────────────────────────────────────────────────

type AlertRule struct {
	ID          string            `db:"id"`
	TenantID    string            `db:"tenant_id"`
	Name        string            `db:"name"`
	RuleGroup   string            `db:"rule_group"`
	Expr        string            `db:"expr"`
	ForDuration time.Duration     `db:"for_duration"`
	Severity    string            `db:"severity"`
	Labels      map[string]string `db:"labels"`
	Annotations map[string]string `db:"annotations"`
	Enabled     bool              `db:"enabled"`
	CreatedAt   time.Time         `db:"created_at"`
	UpdatedAt   time.Time         `db:"updated_at"`
}

type AlertRuleRepo struct{ db *sql.DB }

func NewAlertRuleRepo(db *sql.DB) *AlertRuleRepo { return &AlertRuleRepo{db: db} }

func (r *AlertRuleRepo) List(ctx context.Context, tenantID string) ([]*AlertRule, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, tenant_id, name, rule_group, expr, for_duration, severity,
		       labels, annotations, enabled, created_at, updated_at
		FROM alert_rules
		WHERE tenant_id = $1 AND enabled = true
		ORDER BY rule_group, name`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var rules []*AlertRule
	for rows.Next() {
		var rule AlertRule
		var labelsJSON, annotationsJSON []byte
		var forSeconds float64
		if err := rows.Scan(
			&rule.ID, &rule.TenantID, &rule.Name, &rule.RuleGroup, &rule.Expr,
			&forSeconds, &rule.Severity, &labelsJSON, &annotationsJSON,
			&rule.Enabled, &rule.CreatedAt, &rule.UpdatedAt,
		); err != nil {
			return nil, err
		}
		rule.ForDuration = time.Duration(forSeconds) * time.Second
		_ = json.Unmarshal(labelsJSON, &rule.Labels)
		_ = json.Unmarshal(annotationsJSON, &rule.Annotations)
		rules = append(rules, &rule)
	}
	return rules, rows.Err()
}

func (r *AlertRuleRepo) Upsert(ctx context.Context, rule *AlertRule) error {
	labelsJSON, _ := json.Marshal(rule.Labels)
	annotationsJSON, _ := json.Marshal(rule.Annotations)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO alert_rules (tenant_id, name, rule_group, expr, for_duration, severity, labels, annotations, enabled)
		VALUES ($1,$2,$3,$4,make_interval(secs=>$5),$6,$7,$8,$9)
		ON CONFLICT (tenant_id, name) DO UPDATE SET
			rule_group   = EXCLUDED.rule_group,
			expr         = EXCLUDED.expr,
			for_duration = EXCLUDED.for_duration,
			severity     = EXCLUDED.severity,
			labels       = EXCLUDED.labels,
			annotations  = EXCLUDED.annotations,
			enabled      = EXCLUDED.enabled,
			updated_at   = NOW()`,
		rule.TenantID, rule.Name, rule.RuleGroup, rule.Expr,
		rule.ForDuration.Seconds(), rule.Severity,
		labelsJSON, annotationsJSON, rule.Enabled,
	)
	return err
}

func (r *AlertRuleRepo) Delete(ctx context.Context, tenantID, name string) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM alert_rules WHERE tenant_id=$1 AND name=$2`, tenantID, name)
	return err
}

// ── Alert History Repository ─────────────────────────────────────────────────

type AlertHistoryEntry struct {
	ID          string            `json:"id"`
	TenantID    string            `json:"tenant_id"`
	AlertName   string            `json:"alert_name"`
	Severity    string            `json:"severity"`
	State       string            `json:"state"`
	Fingerprint string            `json:"fingerprint"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    time.Time         `json:"starts_at"`
	EndsAt      *time.Time        `json:"ends_at,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
}

type AlertHistoryRepo struct{ db *sql.DB }

func NewAlertHistoryRepo(db *sql.DB) *AlertHistoryRepo { return &AlertHistoryRepo{db: db} }

func (r *AlertHistoryRepo) Insert(ctx context.Context, e *AlertHistoryEntry) error {
	labelsJSON, _ := json.Marshal(e.Labels)
	annotationsJSON, _ := json.Marshal(e.Annotations)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO alert_history
			(tenant_id, alert_name, severity, state, fingerprint, labels, annotations, starts_at, ends_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		e.TenantID, e.AlertName, e.Severity, e.State, e.Fingerprint,
		labelsJSON, annotationsJSON, e.StartsAt, e.EndsAt,
	)
	return err
}

type HistoryFilter struct {
	TenantID  string
	AlertName string
	State     string
	Since     time.Time
	Until     time.Time
	Limit     int
	Offset    int
}

func (r *AlertHistoryRepo) List(ctx context.Context, f HistoryFilter) ([]*AlertHistoryEntry, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	query := `
		SELECT id, tenant_id, alert_name, severity, state, fingerprint,
		       labels, annotations, starts_at, ends_at, created_at
		FROM alert_history
		WHERE tenant_id = $1`
	args := []any{f.TenantID}
	n := 2

	if f.AlertName != "" {
		query += fmt.Sprintf(" AND alert_name = $%d", n)
		args = append(args, f.AlertName)
		n++
	}
	if f.State != "" {
		query += fmt.Sprintf(" AND state = $%d", n)
		args = append(args, f.State)
		n++
	}
	if !f.Since.IsZero() {
		query += fmt.Sprintf(" AND starts_at >= $%d", n)
		args = append(args, f.Since)
		n++
	}
	query += fmt.Sprintf(" ORDER BY starts_at DESC LIMIT $%d OFFSET $%d", n, n+1)
	args = append(args, f.Limit, f.Offset)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []*AlertHistoryEntry
	for rows.Next() {
		var e AlertHistoryEntry
		var labelsJSON, annotationsJSON []byte
		if err := rows.Scan(
			&e.ID, &e.TenantID, &e.AlertName, &e.Severity, &e.State, &e.Fingerprint,
			&labelsJSON, &annotationsJSON, &e.StartsAt, &e.EndsAt, &e.CreatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(labelsJSON, &e.Labels)
		_ = json.Unmarshal(annotationsJSON, &e.Annotations)
		entries = append(entries, &e)
	}
	return entries, rows.Err()
}

// ── Silence Repository ────────────────────────────────────────────────────────

type Silence struct {
	ID        string            `json:"id"`
	TenantID  string            `json:"tenant_id"`
	Matchers  map[string]string `json:"matchers"`
	StartsAt  time.Time         `json:"starts_at"`
	EndsAt    time.Time         `json:"ends_at"`
	CreatedBy string            `json:"created_by"`
	Comment   string            `json:"comment"`
	Active    bool              `json:"active"`
	CreatedAt time.Time         `json:"created_at"`
}

type SilenceRepo struct{ db *sql.DB }

func NewSilenceRepo(db *sql.DB) *SilenceRepo { return &SilenceRepo{db: db} }

func (r *SilenceRepo) Create(ctx context.Context, s *Silence) error {
	matchersJSON, _ := json.Marshal(s.Matchers)
	return r.db.QueryRowContext(ctx, `
		INSERT INTO silences (tenant_id, matchers, starts_at, ends_at, created_by, comment)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		s.TenantID, matchersJSON, s.StartsAt, s.EndsAt, s.CreatedBy, s.Comment,
	).Scan(&s.ID)
}

func (r *SilenceRepo) ListActive(ctx context.Context, tenantID string) ([]*Silence, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, tenant_id, matchers, starts_at, ends_at, created_by, comment, active, created_at
		FROM silences
		WHERE tenant_id=$1 AND active=true
		ORDER BY ends_at`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var silences []*Silence
	for rows.Next() {
		var s Silence
		var matchersJSON []byte
		if err := rows.Scan(
			&s.ID, &s.TenantID, &matchersJSON,
			&s.StartsAt, &s.EndsAt, &s.CreatedBy, &s.Comment, &s.Active, &s.CreatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(matchersJSON, &s.Matchers)
		silences = append(silences, &s)
	}
	return silences, rows.Err()
}

func (r *SilenceRepo) Delete(ctx context.Context, tenantID, id string) error {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM silences WHERE id=$1 AND tenant_id=$2`, id, tenantID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("silence %s not found", id)
	}
	return nil
}

// ── Scrape Target Repository ─────────────────────────────────────────────────

type ScrapeTargetRecord struct {
	ID         string            `json:"id"`
	TenantID   string            `json:"tenant_id"`
	Name       string            `json:"name"`
	URL        string            `json:"url"`
	IntervalS  int               `json:"interval_seconds"`
	TimeoutS   int               `json:"timeout_seconds"`
	Labels     map[string]string `json:"labels"`
	Enabled    bool              `json:"enabled"`
	LastScrape *time.Time        `json:"last_scrape,omitempty"`
	LastError  string            `json:"last_error,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
}

type ScrapeTargetRepo struct{ db *sql.DB }

func NewScrapeTargetRepo(db *sql.DB) *ScrapeTargetRepo { return &ScrapeTargetRepo{db: db} }

func (r *ScrapeTargetRepo) List(ctx context.Context, tenantID string) ([]*ScrapeTargetRecord, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, tenant_id, name, url, interval_s, timeout_s, labels,
		       enabled, last_scrape, last_error, created_at
		FROM scrape_targets WHERE tenant_id=$1 ORDER BY name`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var targets []*ScrapeTargetRecord
	for rows.Next() {
		var t ScrapeTargetRecord
		var labelsJSON []byte
		if err := rows.Scan(
			&t.ID, &t.TenantID, &t.Name, &t.URL, &t.IntervalS, &t.TimeoutS, &labelsJSON,
			&t.Enabled, &t.LastScrape, &t.LastError, &t.CreatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(labelsJSON, &t.Labels)
		targets = append(targets, &t)
	}
	return targets, rows.Err()
}

func (r *ScrapeTargetRepo) Upsert(ctx context.Context, t *ScrapeTargetRecord) error {
	labelsJSON, _ := json.Marshal(t.Labels)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO scrape_targets (tenant_id, name, url, interval_s, timeout_s, labels, enabled)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (tenant_id, name) DO UPDATE SET
			url=EXCLUDED.url, interval_s=EXCLUDED.interval_s,
			timeout_s=EXCLUDED.timeout_s, labels=EXCLUDED.labels,
			enabled=EXCLUDED.enabled, updated_at=NOW()`,
		t.TenantID, t.Name, t.URL, t.IntervalS, t.TimeoutS, labelsJSON, t.Enabled,
	)
	return err
}

func (r *ScrapeTargetRepo) UpdateScrapeStatus(ctx context.Context, id string, lastScrape time.Time, lastErr string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE scrape_targets SET last_scrape=$2, last_error=$3, updated_at=NOW() WHERE id=$1`,
		id, lastScrape, lastErr)
	return err
}

func (r *ScrapeTargetRepo) Delete(ctx context.Context, tenantID, name string) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM scrape_targets WHERE tenant_id=$1 AND name=$2`, tenantID, name)
	return err
}

// ── Tenant Repository ────────────────────────────────────────────────────────

type Tenant struct {
	ID        string         `json:"id"`
	Slug      string         `json:"slug"`
	Name      string         `json:"name"`
	Settings  map[string]any `json:"settings"`
	CreatedAt time.Time      `json:"created_at"`
}

type TenantRepo struct{ db *sql.DB }

func NewTenantRepo(db *sql.DB) *TenantRepo { return &TenantRepo{db: db} }

func (r *TenantRepo) List(ctx context.Context) ([]*Tenant, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, slug, name, settings, created_at FROM tenants ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tenants []*Tenant
	for rows.Next() {
		var t Tenant
		var settingsJSON []byte
		if err := rows.Scan(&t.ID, &t.Slug, &t.Name, &settingsJSON, &t.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(settingsJSON, &t.Settings)
		tenants = append(tenants, &t)
	}
	return tenants, rows.Err()
}

func (r *TenantRepo) Create(ctx context.Context, t *Tenant) error {
	settingsJSON, _ := json.Marshal(t.Settings)
	return r.db.QueryRowContext(ctx,
		`INSERT INTO tenants (slug, name, settings) VALUES ($1,$2,$3) RETURNING id, created_at`,
		t.Slug, t.Name, settingsJSON,
	).Scan(&t.ID, &t.CreatedAt)
}

// ── Notification Log ─────────────────────────────────────────────────────────

type NotificationLogRepo struct{ db *sql.DB }

func NewNotificationLogRepo(db *sql.DB) *NotificationLogRepo {
	return &NotificationLogRepo{db: db}
}

func (r *NotificationLogRepo) Insert(ctx context.Context, tenantID, alertName, fingerprint, channel, status, errMsg string) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO notification_log (tenant_id, alert_name, fingerprint, channel, status, error_msg)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6,''))`,
		tenantID, alertName, fingerprint, channel, status, errMsg,
	)
	return err
}

// ── Redis Cache / Dedup helpers ──────────────────────────────────────────────

// RedisDedup provides distributed dedup via Redis SET NX with TTL.
type RedisDedup struct {
	rdb *redis.Client
}

func NewRedisDedup(rdb *redis.Client) *RedisDedup { return &RedisDedup{rdb: rdb} }

// IsDuplicate returns true if key was seen within ttl window; sets key if not.
func (d *RedisDedup) IsDuplicate(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	ok, err := d.rdb.SetNX(ctx, "dedup:"+key, 1, ttl).Result()
	if err != nil {
		return false, err
	}
	return !ok, nil // SetNX returns true if key was SET (not duplicate)
}

// RedisRateLimit is a sliding-window rate limiter backed by Redis sorted sets.
type RedisRateLimit struct {
	rdb    *redis.Client
	window time.Duration
	limit  int64
}

func NewRedisRateLimit(rdb *redis.Client, window time.Duration, limit int64) *RedisRateLimit {
	return &RedisRateLimit{rdb: rdb, window: window, limit: limit}
}

// Allow returns true if the key is within the rate limit.
func (r *RedisRateLimit) Allow(ctx context.Context, key string) (bool, error) {
	now := time.Now().UnixMicro()
	pipe := r.rdb.Pipeline()
	k := "ratelimit:" + key
	pipe.ZRemRangeByScore(ctx, k, "0", fmt.Sprintf("%d", now-r.window.Microseconds()))
	pipe.ZCard(ctx, k)
	pipe.ZAdd(ctx, k, redis.Z{Score: float64(now), Member: now})
	pipe.Expire(ctx, k, r.window*2)
	cmds, err := pipe.Exec(ctx)
	if err != nil {
		return true, err // fail open
	}
	count := cmds[1].(*redis.IntCmd).Val()
	return count < r.limit, nil
}

// ── helpers ──────────────────────────────────────────────────────────────────

func maskDSN(dsn string) string {
	// mask password in DSN for logging
	if len(dsn) > 20 {
		return dsn[:20] + "***"
	}
	return "***"
}
