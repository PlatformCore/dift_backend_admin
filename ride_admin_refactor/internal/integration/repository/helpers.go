// internal/infrastructure/repository/helpers.go
// Shared utilities used across all repositories.
package repository

import (
	"encoding/json"
	"fmt"
	"time"

	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.uber.org/zap"
)

// ─── JSON helpers ─────────────────────────────────────────────────────────────

func jsonMarshal(v any) ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}
	return json.Marshal(v)
}

func jsonUnmarshal(data []byte, v any) {
	if len(data) == 0 || string(data) == "null" {
		return
	}
	_ = json.Unmarshal(data, v)
}

// ─── UUID slice for pgx ───────────────────────────────────────────────────────

// uuidSlice converts []uuid.UUID to a format pgx can bind as UUID[].
func uuidSlice(ids []uuid.UUID) []string {
	result := make([]string, len(ids))
	for i, id := range ids {
		result[i] = id.String()
	}
	return result
}

// ─── Rule JSON builder ────────────────────────────────────────────────────────

func buildRulesJSON(rules interface{}) []byte {
	data, _ := json.Marshal(rules)
	return data
}

// ─── Database connection pool ─────────────────────────────────────────────────

// DBConfig holds PostgreSQL connection settings.
type DBConfig struct {
	DSN               string
	MaxConns          int32
	MinConns          int32
	MaxConnLifetime   time.Duration
	MaxConnIdleTime   time.Duration
	HealthCheckPeriod time.Duration
}

// NewPool creates and validates a pgxpool connection.
func NewPool(ctx context.Context, cfg DBConfig, log *zap.Logger) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse db dsn: %w", err)
	}

	poolCfg.MaxConns = cfg.MaxConns
	if poolCfg.MaxConns == 0 {
		poolCfg.MaxConns = 20
	}
	poolCfg.MinConns = cfg.MinConns
	poolCfg.MaxConnLifetime = cfg.MaxConnLifetime
	if poolCfg.MaxConnLifetime == 0 {
		poolCfg.MaxConnLifetime = 30 * time.Minute
	}
	poolCfg.MaxConnIdleTime = cfg.MaxConnIdleTime
	if poolCfg.MaxConnIdleTime == 0 {
		poolCfg.MaxConnIdleTime = 5 * time.Minute
	}
	poolCfg.HealthCheckPeriod = cfg.HealthCheckPeriod
	if poolCfg.HealthCheckPeriod == 0 {
		poolCfg.HealthCheckPeriod = time.Minute
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create pgxpool: %w", err)
	}

	// Verify connectivity
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	stat := pool.Stat()
	log.Info("postgres connected",
		zap.Int32("max_conns", poolCfg.MaxConns),
		zap.Int32("idle_conns", stat.IdleConns()),
	)
	return pool, nil
}

// ─── Audit log repository ─────────────────────────────────────────────────────

type AuditRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewAuditRepo(db *pgxpool.Pool, log *zap.Logger) *AuditRepo {
	return &AuditRepo{db: db, log: log}
}

type AuditEntry struct {
	ActorID    uuid.UUID
	TraceID    string
	Action     string
	Resource   string
	ResourceID string
	Before     map[string]any
	After      map[string]any
	IPAddress  string
	UserAgent  string
}

func (r *AuditRepo) Log(ctx context.Context, entry AuditEntry) error {
	beforeJSON, _ := jsonMarshal(entry.Before)
	afterJSON, _ := jsonMarshal(entry.After)

	_, err := r.db.Exec(ctx, `
		INSERT INTO audit_logs (
			actor_id, trace_id, action, resource, resource_id,
			before_state, after_state, ip_address, user_agent, occurred_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`,
		entry.ActorID, entry.TraceID, entry.Action, entry.Resource, entry.ResourceID,
		beforeJSON, afterJSON, entry.IPAddress, entry.UserAgent, time.Now().UTC(),
	)
	if err != nil {
		r.log.Warn("audit log write failed", zap.Error(err), zap.String("action", entry.Action))
		// Non-fatal — audit log failure should not block the main operation
	}
	return nil
}

// QueryAuditLogs returns paginated audit records for a resource.
func (r *AuditRepo) QueryAuditLogs(ctx context.Context,
	resource, resourceID string,
	from, to time.Time,
	page, limit int,
) ([]AuditEntry, int, error) {
	var total int
	countQ := `SELECT COUNT(*) FROM audit_logs WHERE resource=$1 AND resource_id=$2 AND occurred_at BETWEEN $3 AND $4`
	if err := r.db.QueryRow(ctx, countQ, resource, resourceID, from, to).Scan(&total); err != nil {
		return nil, 0, err
	}

	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	offset := (page - 1) * limit

	rows, err := r.db.Query(ctx, `
		SELECT actor_id, trace_id, action, resource, resource_id,
		       before_state, after_state, ip_address, user_agent
		FROM audit_logs
		WHERE resource=$1 AND resource_id=$2 AND occurred_at BETWEEN $3 AND $4
		ORDER BY occurred_at DESC LIMIT $5 OFFSET $6
	`, resource, resourceID, from, to, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var entries []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var beforeJSON, afterJSON []byte
		if err := rows.Scan(&e.ActorID, &e.TraceID, &e.Action, &e.Resource, &e.ResourceID,
			&beforeJSON, &afterJSON, &e.IPAddress, &e.UserAgent); err != nil {
			return nil, 0, err
		}
		jsonUnmarshal(beforeJSON, &e.Before)
		jsonUnmarshal(afterJSON, &e.After)
		entries = append(entries, e)
	}
	return entries, total, rows.Err()
}
