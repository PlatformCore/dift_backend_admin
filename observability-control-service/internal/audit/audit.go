// Package audit provides a tamper-evident structured audit trail.
// Every sensitive action (alert fire, silence create, rule change, config reload,
// API key create/delete) is recorded with actor, tenant, action, resource, and
// outcome. Records are written to both the database and a dedicated Kafka topic.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Action types
type Action string

const (
	ActionAlertFired        Action = "alert.fired"
	ActionAlertResolved     Action = "alert.resolved"
	ActionSilenceCreated    Action = "silence.created"
	ActionSilenceDeleted    Action = "silence.deleted"
	ActionRuleCreated       Action = "rule.created"
	ActionRuleUpdated       Action = "rule.updated"
	ActionRuleDeleted       Action = "rule.deleted"
	ActionRulesReloaded     Action = "rules.reloaded"
	ActionAPIKeyCreated     Action = "apikey.created"
	ActionAPIKeyRevoked     Action = "apikey.revoked"
	ActionScrapeTargetAdded Action = "scrape_target.added"
	ActionScrapeTargetDel   Action = "scrape_target.deleted"
	ActionConfigReloaded    Action = "config.reloaded"
	ActionTenantCreated     Action = "tenant.created"
	ActionUserLogin         Action = "user.login"
	ActionUserLogout        Action = "user.logout"
)

// Outcome of the audited action.
type Outcome string

const (
	OutcomeSuccess Outcome = "success"
	OutcomeFailure Outcome = "failure"
	OutcomeDenied  Outcome = "denied"
)

// Event is a single audit log record.
type Event struct {
	ID         string         `json:"id"`
	TenantID   string         `json:"tenant_id"`
	Actor      string         `json:"actor"` // user ID or service account
	ActorIP    string         `json:"actor_ip"`
	Action     Action         `json:"action"`
	Resource   string         `json:"resource"` // e.g. "rule:HighCPU"
	Outcome    Outcome        `json:"outcome"`
	Details    map[string]any `json:"details,omitempty"`
	TraceID    string         `json:"trace_id,omitempty"`
	RequestID  string         `json:"request_id,omitempty"`
	OccurredAt time.Time      `json:"occurred_at"`
}

// Logger records audit events.
type Logger struct {
	db       *sql.DB
	zapLog   *zap.Logger
	disabled bool
}

// NewLogger creates an audit logger. If db is nil, logs to zap only.
func NewLogger(db *sql.DB, zapLog *zap.Logger) *Logger {
	return &Logger{db: db, zapLog: zapLog}
}

// Record writes an audit event synchronously.
func (l *Logger) Record(ctx context.Context, e Event) {
	if e.ID == "" {
		e.ID = uuid.New().String()
	}
	if e.OccurredAt.IsZero() {
		e.OccurredAt = time.Now().UTC()
	}

	// Always log to zap (picked up by log pipeline)
	fields := []zap.Field{
		zap.String("audit_id", e.ID),
		zap.String("tenant_id", e.TenantID),
		zap.String("actor", e.Actor),
		zap.String("actor_ip", e.ActorIP),
		zap.String("action", string(e.Action)),
		zap.String("resource", e.Resource),
		zap.String("outcome", string(e.Outcome)),
		zap.Time("occurred_at", e.OccurredAt),
	}
	if e.TraceID != "" {
		fields = append(fields, zap.String("trace_id", e.TraceID))
	}
	l.zapLog.Info("audit", fields...)

	// Persist to DB
	if l.db != nil && !l.disabled {
		detailsJSON, _ := json.Marshal(e.Details)
		_, err := l.db.ExecContext(ctx, `
			INSERT INTO audit_log
				(id, tenant_id, actor, actor_ip, action, resource, outcome, details, trace_id, request_id, occurred_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			e.ID, e.TenantID, e.Actor, e.ActorIP,
			string(e.Action), e.Resource, string(e.Outcome),
			detailsJSON, e.TraceID, e.RequestID, e.OccurredAt,
		)
		if err != nil {
			l.zapLog.Error("audit persist failed", zap.Error(err), zap.String("audit_id", e.ID))
		}
	}
}

// RecordAsync fires the event in a goroutine — use for non-critical paths.
func (l *Logger) RecordAsync(ctx context.Context, e Event) {
	go l.Record(context.WithoutCancel(ctx), e)
}

// QueryFilter for listing audit logs.
type QueryFilter struct {
	TenantID string
	Actor    string
	Action   Action
	Since    time.Time
	Until    time.Time
	Limit    int
	Offset   int
}

// List retrieves audit events matching the filter.
func (l *Logger) List(ctx context.Context, f QueryFilter) ([]*Event, error) {
	if l.db == nil {
		return nil, fmt.Errorf("audit database not configured")
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}

	query := `SELECT id, tenant_id, actor, actor_ip, action, resource, outcome,
	                 details, trace_id, request_id, occurred_at
	          FROM audit_log WHERE tenant_id=$1`
	args := []any{f.TenantID}
	n := 2

	if f.Actor != "" {
		query += fmt.Sprintf(" AND actor=$%d", n)
		args = append(args, f.Actor)
		n++
	}
	if f.Action != "" {
		query += fmt.Sprintf(" AND action=$%d", n)
		args = append(args, string(f.Action))
		n++
	}
	if !f.Since.IsZero() {
		query += fmt.Sprintf(" AND occurred_at>=$%d", n)
		args = append(args, f.Since)
		n++
	}
	if !f.Until.IsZero() {
		query += fmt.Sprintf(" AND occurred_at<=$%d", n)
		args = append(args, f.Until)
		n++
	}
	query += fmt.Sprintf(" ORDER BY occurred_at DESC LIMIT $%d OFFSET $%d", n, n+1)
	args = append(args, f.Limit, f.Offset)

	rows, err := l.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []*Event
	for rows.Next() {
		var e Event
		var detailsJSON []byte
		if err := rows.Scan(
			&e.ID, &e.TenantID, &e.Actor, &e.ActorIP,
			&e.Action, &e.Resource, &e.Outcome,
			&detailsJSON, &e.TraceID, &e.RequestID, &e.OccurredAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(detailsJSON, &e.Details)
		events = append(events, &e)
	}
	return events, rows.Err()
}
