// internal/domain/coupon/entity.go
// Coupon aggregate — rich domain model with lifecycle and rule validation.
package coupon

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

// ─── Types ────────────────────────────────────────────────────────────────────

type Type string

const (
	TypeFlat       Type = "flat"       // fixed discount amount
	TypePercentage Type = "percentage" // percentage off
	TypeFreeRide   Type = "free_ride"  // completely free up to max amount
	TypeDelivery   Type = "delivery"   // delivery fee discount
	TypeCashback   Type = "cashback"   // cashback after ride
)

type Status string

const (
	StatusDraft   Status = "draft"
	StatusActive  Status = "active"
	StatusPaused  Status = "paused"
	StatusExpired Status = "expired"
	StatusDeleted Status = "deleted"
)

type TargetScope string

const (
	ScopeAll      TargetScope = "all"      // broadcast to all users
	ScopeTargeted TargetScope = "targeted" // specific user list
	ScopeSegment  TargetScope = "segment"  // audience segment
)

// ─── Value Objects ────────────────────────────────────────────────────────────

// DiscountValue encapsulates the discount calculation logic.
type DiscountValue struct {
	Type        Type
	Amount      float64  // flat amount or percentage value
	MaxDiscount *float64 // cap for percentage type
}

func (dv DiscountValue) Calculate(orderAmount float64) float64 {
	switch dv.Type {
	case TypeFlat, TypeDelivery, TypeCashback:
		return min(dv.Amount, orderAmount)
	case TypePercentage:
		discount := orderAmount * (dv.Amount / 100.0)
		if dv.MaxDiscount != nil && discount > *dv.MaxDiscount {
			return *dv.MaxDiscount
		}
		return discount
	case TypeFreeRide:
		if dv.MaxDiscount != nil {
			return min(orderAmount, *dv.MaxDiscount)
		}
		return orderAmount
	}
	return 0
}

// UsageLimit defines redemption quota controls.
type UsageLimit struct {
	TotalQuota   int // -1 = unlimited
	PerUserQuota int // max times single user can use
	TotalUsed    int
}

func (ul *UsageLimit) IsAvailable() bool {
	return ul.TotalQuota == -1 || ul.TotalUsed < ul.TotalQuota
}

// ─── Eligibility Rules ────────────────────────────────────────────────────────

// EligibilityRule defines conditions for coupon applicability.
type EligibilityRule struct {
	MinOrderAmount        *float64    // minimum order value
	MinTripsRequired      *int        // user must have N+ trips
	MaxTripsAllowed       *int        // only for users with < N trips (new user promo)
	ValidServiceTypes     []string    // "ride", "delivery", "food" etc.
	ValidZoneIDs          []uuid.UUID // coupon valid only in these zones
	ValidTimeWindows      []TimeWindow
	FirstRideOnly         bool     // one-time new user coupon
	AllowedPaymentMethods []string // "wallet", "card", "cash"
}

type TimeWindow struct {
	DayOfWeek int // 0=Sunday .. 6=Saturday; -1 = all days
	StartHour int // 0-23
	EndHour   int // 0-23
}

// IsWithinTimeWindow checks if current time satisfies any defined window.
func (er *EligibilityRule) IsWithinTimeWindow(t time.Time) bool {
	if len(er.ValidTimeWindows) == 0 {
		return true
	}
	for _, tw := range er.ValidTimeWindows {
		dow := int(t.Weekday())
		if tw.DayOfWeek != -1 && tw.DayOfWeek != dow {
			continue
		}
		h := t.Hour()
		if h >= tw.StartHour && h < tw.EndHour {
			return true
		}
	}
	return false
}

// ─── Coupon Aggregate ─────────────────────────────────────────────────────────

type Coupon struct {
	ID          uuid.UUID
	Code        string
	Name        string
	Description string

	Discount DiscountValue
	Limit    UsageLimit
	Rules    EligibilityRule

	Targeting struct {
		Scope   TargetScope
		UserIDs []uuid.UUID
		Segment *events.Segment
	}

	Status    Status
	StartAt   time.Time
	ExpiresAt time.Time

	CampaignID *uuid.UUID // belongs to a campaign if set
	CreatedBy  uuid.UUID
	UpdatedBy  uuid.UUID
	CreatedAt  time.Time
	UpdatedAt  time.Time

	// Domain events accumulated — flushed by the repository
	domainEvents []any
}

// NewCoupon creates and validates a new Coupon aggregate.
func NewCoupon(
	code, name, description string,
	discount DiscountValue,
	limit UsageLimit,
	rules EligibilityRule,
	startAt, expiresAt time.Time,
	createdBy uuid.UUID,
) (*Coupon, error) {
	if code == "" {
		return nil, apperrors.ValidationError("code", "coupon code cannot be empty")
	}
	if len(code) > 32 {
		return nil, apperrors.ValidationError("code", "coupon code max 32 characters")
	}
	if expiresAt.Before(startAt) {
		return nil, apperrors.ValidationError("expires_at", "expiry must be after start date")
	}
	if discount.Amount <= 0 {
		return nil, apperrors.ValidationError("discount.amount", "must be positive")
	}
	if discount.Type == TypePercentage && discount.Amount > 100 {
		return nil, apperrors.ValidationError("discount.amount", "percentage cannot exceed 100")
	}
	if limit.TotalQuota == 0 {
		return nil, apperrors.ValidationError("limit.total_quota", "quota cannot be zero; use -1 for unlimited")
	}

	c := &Coupon{
		ID:          uuid.New(),
		Code:        code,
		Name:        name,
		Description: description,
		Discount:    discount,
		Limit:       limit,
		Rules:       rules,
		Status:      StatusDraft,
		StartAt:     startAt,
		ExpiresAt:   expiresAt,
		CreatedBy:   createdBy,
		UpdatedBy:   createdBy,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}

	return c, nil
}

// Activate transitions coupon from draft/paused to active.
func (c *Coupon) Activate() error {
	switch c.Status {
	case StatusDraft, StatusPaused:
		if time.Now().UTC().After(c.ExpiresAt) {
			return apperrors.New(apperrors.ErrPreconditionFailed, "cannot activate an expired coupon")
		}
		c.Status = StatusActive
		c.UpdatedAt = time.Now().UTC()
		return nil
	default:
		return apperrors.InvalidState(string(c.Status), "draft|paused")
	}
}

// Pause halts an active coupon without deleting it.
func (c *Coupon) Pause() error {
	if c.Status != StatusActive {
		return apperrors.InvalidState(string(c.Status), string(StatusActive))
	}
	c.Status = StatusPaused
	c.UpdatedAt = time.Now().UTC()
	return nil
}

// SoftDelete marks the coupon as deleted.
func (c *Coupon) SoftDelete(by uuid.UUID) error {
	if c.Status == StatusDeleted {
		return apperrors.New(apperrors.ErrConflict, "coupon already deleted")
	}
	c.Status = StatusDeleted
	c.UpdatedBy = by
	c.UpdatedAt = time.Now().UTC()
	return nil
}

// CheckExpiry auto-transitions to expired if past expiry.
func (c *Coupon) CheckExpiry() {
	if c.Status == StatusActive && time.Now().UTC().After(c.ExpiresAt) {
		c.Status = StatusExpired
		c.UpdatedAt = time.Now().UTC()
	}
}

// IncrementUsage records a redemption and checks quota.
func (c *Coupon) IncrementUsage() error {
	if !c.Limit.IsAvailable() {
		return apperrors.New(apperrors.ErrPreconditionFailed, "coupon quota exhausted")
	}
	c.Limit.TotalUsed++
	c.UpdatedAt = time.Now().UTC()
	return nil
}

// SetTargeting configures the audience targeting.
func (c *Coupon) SetTargeting(scope TargetScope, userIDs []uuid.UUID, segment *events.Segment) error {
	switch scope {
	case ScopeTargeted:
		if len(userIDs) == 0 {
			return apperrors.ValidationError("user_ids", "targeted scope requires at least one user ID")
		}
	case ScopeSegment:
		if segment == nil {
			return apperrors.ValidationError("segment", "segment scope requires segment definition")
		}
	}
	c.Targeting.Scope = scope
	c.Targeting.UserIDs = userIDs
	c.Targeting.Segment = segment
	c.UpdatedAt = time.Now().UTC()
	return nil
}

// UpdateDiscount replaces the discount value with validation.
func (c *Coupon) UpdateDiscount(d DiscountValue, by uuid.UUID) error {
	if c.Status == StatusDeleted || c.Status == StatusExpired {
		return apperrors.New(apperrors.ErrPreconditionFailed,
			fmt.Sprintf("cannot update coupon in status %s", c.Status))
	}
	if d.Amount <= 0 {
		return apperrors.ValidationError("amount", "must be positive")
	}
	c.Discount = d
	c.UpdatedBy = by
	c.UpdatedAt = time.Now().UTC()
	return nil
}

// PullDomainEvents returns and clears accumulated domain events.
func (c *Coupon) PullDomainEvents() []any {
	evts := c.domainEvents
	c.domainEvents = nil
	return evts
}

func (c *Coupon) recordEvent(e any) {
	c.domainEvents = append(c.domainEvents, e)
}

func min(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
