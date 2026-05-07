package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"

	"github.com/org/cloudflare-control-service/internal/models"
)

// ─── Actor ───────────────────────────────────────────────────────────────────

// Actor represents who performed an action
type Actor struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"` // user, service, api_key, ci
	IPAddress string `json:"ip_address,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// ─── AuditEntry ──────────────────────────────────────────────────────────────

type AuditEntry struct {
	Service    string
	Action     string
	Resource   string
	ResourceID string
	Actor      Actor
	ZoneID     string
	AccountID  string
	Before     interface{}
	After      interface{}
	Status     string // success | failed
	Error      string
	Duration   int64 // ms
}

// ─── CacheService interface ───────────────────────────────────────────────────

// CacheService is a generic local cache (Redis)
type CacheService interface {
	Get(ctx context.Context, key string) (interface{}, error)
	Set(ctx context.Context, key string, value interface{}) error
	Delete(ctx context.Context, key string) error
}

// ─── AuditService ────────────────────────────────────────────────────────────

type AuditService struct {
	db      *gorm.DB
	async   bool
	queue   chan AuditEntry
	enabled bool
}

func NewAuditService(db *gorm.DB, async bool, enabled bool) *AuditService {
	svc := &AuditService{
		db:      db,
		async:   async,
		enabled: enabled,
	}

	if async {
		svc.queue = make(chan AuditEntry, 2048)
		go svc.worker()
	}

	return svc
}

// Log records an audit event
func (s *AuditService) Log(ctx context.Context, entry AuditEntry) {
	if !s.enabled {
		return
	}

	if s.async {
		select {
		case s.queue <- entry:
		default:
			log.Warn().Msg("audit queue full, dropping entry")
		}
		return
	}

	s.persist(entry)
}

// List returns audit logs with pagination and filtering
func (s *AuditService) List(ctx context.Context, filter AuditFilter) ([]models.AuditLog, int64, error) {
	q := s.db.WithContext(ctx).Model(&models.AuditLog{})

	if filter.Service != "" {
		q = q.Where("service = ?", filter.Service)
	}
	if filter.Action != "" {
		q = q.Where("action = ?", filter.Action)
	}
	if filter.ActorID != "" {
		q = q.Where("actor_id = ?", filter.ActorID)
	}
	if filter.ZoneID != "" {
		q = q.Where("zone_id = ?", filter.ZoneID)
	}
	if filter.ResourceID != "" {
		q = q.Where("resource_id = ?", filter.ResourceID)
	}
	if !filter.From.IsZero() {
		q = q.Where("created_at >= ?", filter.From)
	}
	if !filter.To.IsZero() {
		q = q.Where("created_at <= ?", filter.To)
	}

	var total int64
	q.Count(&total)

	var logs []models.AuditLog
	err := q.Order("created_at DESC").
		Limit(filter.Limit).
		Offset(filter.Offset).
		Find(&logs).Error

	return logs, total, err
}

// Purge deletes audit logs older than retainDays
func (s *AuditService) Purge(ctx context.Context, retainDays int) (int64, error) {
	cutoff := time.Now().AddDate(0, 0, -retainDays)
	result := s.db.WithContext(ctx).
		Where("created_at < ?", cutoff).
		Delete(&models.AuditLog{})
	return result.RowsAffected, result.Error
}

func (s *AuditService) worker() {
	for entry := range s.queue {
		s.persist(entry)
	}
}

func (s *AuditService) persist(entry AuditEntry) {
	var before, after map[string]interface{}

	if entry.Before != nil {
		b, _ := json.Marshal(entry.Before)
		json.Unmarshal(b, &before)
	}
	if entry.After != nil {
		b, _ := json.Marshal(entry.After)
		json.Unmarshal(b, &after)
	}

	log := models.AuditLog{
		Base: models.Base{
			ID:        uuid.New(),
			CreatedAt: time.Now(),
		},
		Service:    entry.Service,
		Action:     entry.Action,
		Resource:   entry.Resource,
		ResourceID: entry.ResourceID,
		ActorID:    entry.Actor.ID,
		ActorName:  entry.Actor.Name,
		ActorType:  entry.Actor.Type,
		IPAddress:  entry.Actor.IPAddress,
		UserAgent:  entry.Actor.UserAgent,
		RequestID:  entry.Actor.RequestID,
		ZoneID:     entry.ZoneID,
		AccountID:  entry.AccountID,
		Before:     before,
		After:      after,
		Status:     entry.Status,
		Error:      entry.Error,
		Duration:   entry.Duration,
	}

	if err := s.db.Create(&log).Error; err != nil {
		// don't crash; just log to stderr
		_ = err
	}
}

// ─── SSL Service ─────────────────────────────────────────────────────────────

type SSLService struct {
	client interface{ API() interface{} }
	audit  *AuditService
}

// ─── Filter / Pagination ─────────────────────────────────────────────────────

type AuditFilter struct {
	Service    string
	Action     string
	ActorID    string
	ZoneID     string
	ResourceID string
	From       time.Time
	To         time.Time
	Limit      int
	Offset     int
}
