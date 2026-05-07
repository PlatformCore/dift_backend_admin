// internal/application/coupon/service.go
// Coupon application service — orchestrates domain logic, messaging, and remote calls.
package coupon

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	domaincoupon "github.com/yourorg/ride-admin-service/internal/domain/coupon"
	"github.com/yourorg/ride-admin-service/pkg/errors"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

// ─── Port Interfaces ──────────────────────────────────────────────────────────
// Defined here so infrastructure implements them (Dependency Inversion)

type Repository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*domaincoupon.Coupon, error)
	FindByCode(ctx context.Context, code string) (*domaincoupon.Coupon, error)
	List(ctx context.Context, filter ListFilter) ([]*domaincoupon.Coupon, int, error)
	Save(ctx context.Context, c *domaincoupon.Coupon) error
	Delete(ctx context.Context, id uuid.UUID) error
}

// CouponServiceClient is the gRPC client port to the downstream coupon microservice.
type CouponServiceClient interface {
	// SyncCreate notifies coupon service to create its own copy.
	SyncCreate(ctx context.Context, cmd SyncCreateCmd) error
	// SyncUpdate syncs an update to coupon service.
	SyncUpdate(ctx context.Context, cmd SyncUpdateCmd) error
	// SyncDelete notifies deletion.
	SyncDelete(ctx context.Context, couponID uuid.UUID) error
	// GrantToUsers tells coupon service to grant to specific users.
	GrantToUsers(ctx context.Context, couponID uuid.UUID, userIDs []uuid.UUID) error
}

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

type AuditLogger interface {
	Log(ctx context.Context, entry AuditEntry) error
}

// ─── Commands ─────────────────────────────────────────────────────────────────

type CreateCouponCmd struct {
	Code         string
	Name         string
	Description  string
	Type         domaincoupon.Type
	Amount       float64
	MaxDiscount  *float64
	MinOrder     *float64
	TotalQuota   int
	PerUserQuota int
	StartAt      time.Time
	ExpiresAt    time.Time
	Rules        domaincoupon.EligibilityRule
	Targeting    TargetingCmd
	CampaignID   *uuid.UUID
	ActorID      uuid.UUID
	TraceID      string
}

type TargetingCmd struct {
	Scope   domaincoupon.TargetScope
	UserIDs []uuid.UUID
	Segment *events.Segment
}

type UpdateCouponCmd struct {
	CouponID    uuid.UUID
	Name        *string
	Description *string
	Amount      *float64
	MaxDiscount *float64
	MinOrder    *float64
	ExpiresAt   *time.Time
	Rules       *domaincoupon.EligibilityRule
	ActorID     uuid.UUID
	TraceID     string
}

type GrantCouponCmd struct {
	CouponID uuid.UUID
	Scope    domaincoupon.TargetScope
	UserIDs  []uuid.UUID
	Segment  *events.Segment
	ActorID  uuid.UUID
	TraceID  string
}

type SyncCreateCmd struct {
	CouponID     uuid.UUID
	Code         string
	Type         string
	Amount       float64
	MaxDiscount  *float64
	MinOrder     float64
	Quota        int
	PerUserQuota int
	ExpiresAt    time.Time
}

type SyncUpdateCmd struct {
	CouponID    uuid.UUID
	Amount      *float64
	MaxDiscount *float64
	ExpiresAt   *time.Time
}

type ListFilter struct {
	Status      *domaincoupon.Status
	Type        *domaincoupon.Type
	Code        *string
	CampaignID  *uuid.UUID
	Page, Limit int
}

type AuditEntry struct {
	ActorID    uuid.UUID
	TraceID    string
	Action     string
	Resource   string
	ResourceID string
	Before     map[string]any
	After      map[string]any
}

// ─── Service ──────────────────────────────────────────────────────────────────

type Service struct {
	repo      Repository
	client    CouponServiceClient
	publisher EventPublisher
	audit     AuditLogger
	log       *zap.Logger
}

func NewService(
	repo Repository,
	client CouponServiceClient,
	publisher EventPublisher,
	audit AuditLogger,
	log *zap.Logger,
) *Service {
	return &Service{repo: repo, client: client, publisher: publisher, audit: audit, log: log}
}

// CreateCoupon creates a new coupon, syncs to coupon service, and publishes event.
func (s *Service) CreateCoupon(ctx context.Context, cmd CreateCouponCmd) (*domaincoupon.Coupon, error) {
	// Guard: duplicate code
	if existing, _ := s.repo.FindByCode(ctx, cmd.Code); existing != nil {
		return nil, errors.New(errors.ErrAlreadyExists, fmt.Sprintf("coupon code '%s' already exists", cmd.Code))
	}

	minOrder := 0.0
	if cmd.Rules.MinOrderAmount != nil {
		minOrder = *cmd.Rules.MinOrderAmount
	}

	discount := domaincoupon.DiscountValue{
		Type:        cmd.Type,
		Amount:      cmd.Amount,
		MaxDiscount: cmd.MaxDiscount,
	}
	limit := domaincoupon.UsageLimit{
		TotalQuota:   cmd.TotalQuota,
		PerUserQuota: cmd.PerUserQuota,
	}

	coupon, err := domaincoupon.NewCoupon(
		cmd.Code, cmd.Name, cmd.Description,
		discount, limit, cmd.Rules,
		cmd.StartAt, cmd.ExpiresAt, cmd.ActorID,
	)
	if err != nil {
		return nil, err
	}

	if err := coupon.SetTargeting(cmd.Targeting.Scope, cmd.Targeting.UserIDs, cmd.Targeting.Segment); err != nil {
		return nil, err
	}

	coupon.CampaignID = cmd.CampaignID

	// Persist locally
	if err := s.repo.Save(ctx, coupon); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "failed to save coupon", err)
	}

	// Sync to coupon service via gRPC (non-blocking best-effort)
	go func() {
		syncCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.client.SyncCreate(syncCtx, SyncCreateCmd{
			CouponID:     coupon.ID,
			Code:         coupon.Code,
			Type:         string(coupon.Discount.Type),
			Amount:       coupon.Discount.Amount,
			MaxDiscount:  coupon.Discount.MaxDiscount,
			MinOrder:     minOrder,
			Quota:        coupon.Limit.TotalQuota,
			PerUserQuota: coupon.Limit.PerUserQuota,
			ExpiresAt:    coupon.ExpiresAt,
		}); err != nil {
			s.log.Error("failed to sync coupon to coupon service", zap.Error(err), zap.String("coupon_id", coupon.ID.String()))
		}
	}()

	// Publish event to broker
	evt := events.CouponCreatedEvent{
		BaseEvent:   events.NewBase(events.TopicCouponCreated, cmd.ActorID, cmd.TraceID),
		CouponID:    coupon.ID,
		Code:        coupon.Code,
		Type:        string(coupon.Discount.Type),
		Value:       coupon.Discount.Amount,
		MaxDiscount: coupon.Discount.MaxDiscount,
		Quota:       coupon.Limit.TotalQuota,
		ExpiresAt:   coupon.ExpiresAt,
		Targeting: events.CouponTargeting{
			Scope:   events.TargetScope(coupon.Targeting.Scope),
			UserIDs: coupon.Targeting.UserIDs,
			Segment: coupon.Targeting.Segment,
		},
	}
	if pubErr := s.publisher.Publish(ctx, events.TopicCouponCreated, evt); pubErr != nil {
		s.log.Warn("coupon event publish failed", zap.Error(pubErr))
		// Non-fatal: persisted to DB, sync done separately
	}

	// Audit log
	_ = s.audit.Log(ctx, AuditEntry{
		ActorID: cmd.ActorID, TraceID: cmd.TraceID,
		Action: "CREATE", Resource: "coupon", ResourceID: coupon.ID.String(),
		After: map[string]any{"code": coupon.Code, "type": coupon.Discount.Type, "amount": coupon.Discount.Amount},
	})

	s.log.Info("coupon created", zap.String("coupon_id", coupon.ID.String()), zap.String("code", coupon.Code))
	return coupon, nil
}

// ActivateCoupon transitions a draft coupon to active.
func (s *Service) ActivateCoupon(ctx context.Context, couponID uuid.UUID, actorID uuid.UUID, traceID string) error {
	coupon, err := s.repo.FindByID(ctx, couponID)
	if err != nil {
		return err
	}
	before := map[string]any{"status": coupon.Status}
	if err := coupon.Activate(); err != nil {
		return err
	}
	if err := s.repo.Save(ctx, coupon); err != nil {
		return errors.Wrap(errors.ErrInternal, "failed to update coupon", err)
	}
	_ = s.publisher.Publish(ctx, events.TopicCouponUpdated, map[string]any{
		"coupon_id": couponID, "status": coupon.Status,
	})
	_ = s.audit.Log(ctx, AuditEntry{
		ActorID: actorID, TraceID: traceID,
		Action: "ACTIVATE", Resource: "coupon", ResourceID: couponID.String(),
		Before: before, After: map[string]any{"status": coupon.Status},
	})
	return nil
}

// GrantCoupon grants a coupon to users/segment.
func (s *Service) GrantCoupon(ctx context.Context, cmd GrantCouponCmd) error {
	coupon, err := s.repo.FindByID(ctx, cmd.CouponID)
	if err != nil {
		return err
	}
	if coupon.Status != domaincoupon.StatusActive {
		return errors.New(errors.ErrPreconditionFailed, "only active coupons can be granted")
	}

	// Targeted grant via gRPC to coupon service
	if cmd.Scope == domaincoupon.ScopeTargeted && len(cmd.UserIDs) > 0 {
		if err := s.client.GrantToUsers(ctx, cmd.CouponID, cmd.UserIDs); err != nil {
			return errors.Wrap(errors.ErrServiceUnavailable, "failed to grant coupon via coupon service", err)
		}
		// Publish targeted grant event
		return s.publisher.Publish(ctx, events.TopicCouponGranted, events.CouponGrantedEvent{
			BaseEvent: events.NewBase(events.TopicCouponGranted, cmd.ActorID, cmd.TraceID),
			CouponID:  cmd.CouponID,
			UserIDs:   cmd.UserIDs,
		})
	}

	// Broadcast via message broker (fan-out to notification + coupon service)
	return s.publisher.Publish(ctx, events.TopicCouponBroadcast, events.CouponBroadcastEvent{
		BaseEvent: events.NewBase(events.TopicCouponBroadcast, cmd.ActorID, cmd.TraceID),
		CouponID:  cmd.CouponID,
		Segment:   cmd.Segment,
	})
}

// DeleteCoupon soft-deletes and notifies downstream.
func (s *Service) DeleteCoupon(ctx context.Context, couponID, actorID uuid.UUID, traceID string) error {
	coupon, err := s.repo.FindByID(ctx, couponID)
	if err != nil {
		return err
	}
	before := map[string]any{"status": coupon.Status}
	if err := coupon.SoftDelete(actorID); err != nil {
		return err
	}
	if err := s.repo.Save(ctx, coupon); err != nil {
		return errors.Wrap(errors.ErrInternal, "failed to delete coupon", err)
	}
	_ = s.client.SyncDelete(ctx, couponID) // best-effort gRPC
	_ = s.publisher.Publish(ctx, events.TopicCouponDeleted, map[string]any{"coupon_id": couponID})
	_ = s.audit.Log(ctx, AuditEntry{
		ActorID: actorID, TraceID: traceID,
		Action: "DELETE", Resource: "coupon", ResourceID: couponID.String(),
		Before: before, After: map[string]any{"status": domaincoupon.StatusDeleted},
	})
	return nil
}

// ListCoupons returns a paginated list of coupons.
func (s *Service) ListCoupons(ctx context.Context, filter ListFilter) ([]*domaincoupon.Coupon, int, error) {
	return s.repo.List(ctx, filter)
}

// GetCoupon retrieves a single coupon by ID.
func (s *Service) GetCoupon(ctx context.Context, id uuid.UUID) (*domaincoupon.Coupon, error) {
	return s.repo.FindByID(ctx, id)
}
