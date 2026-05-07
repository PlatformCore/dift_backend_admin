// pkg/events/events.go
// Event contracts published by admin service to message broker.
// All downstream services subscribe to relevant topics.
package events

import (
	"time"

	"github.com/google/uuid"
)

// Topic names — Kafka topics / RabbitMQ exchanges
const (
	TopicCouponCreated   = "admin.coupon.created"
	TopicCouponUpdated   = "admin.coupon.updated"
	TopicCouponDeleted   = "admin.coupon.deleted"
	TopicCouponGranted   = "admin.coupon.granted"   // targeted grant to users
	TopicCouponBroadcast = "admin.coupon.broadcast" // broadcast to all/segment

	TopicPromotionCreated = "admin.promotion.created"
	TopicPromotionUpdated = "admin.promotion.updated"
	TopicPromotionDeleted = "admin.promotion.deleted"
	TopicBannerUpdated    = "admin.promotion.banner_updated"

	TopicMemberBlocked   = "admin.member.blocked"
	TopicMemberUnblocked = "admin.member.unblocked"
	TopicMemberDeleted   = "admin.member.deleted"
	TopicDriverVerified  = "admin.driver.verified"
	TopicDriverSuspended = "admin.driver.suspended"

	TopicPartnerSuspended = "admin.partner.suspended"
	TopicPartnerApproved  = "admin.partner.approved"
	TopicCatalogUpdated   = "admin.partner.catalog_updated"

	TopicPricingUpdated = "admin.pricing.config_updated"
	TopicZoneUpdated    = "admin.pricing.zone_updated"

	TopicNotificationSend    = "admin.notification.send" // fan-out to notification service
	TopicSupportTicketUpdate = "admin.support.ticket_updated"

	TopicAuditLog = "admin.audit.log" // consumed by audit service
)

// BaseEvent carries metadata common to all events.
type BaseEvent struct {
	EventID       uuid.UUID `json:"event_id"`
	EventType     string    `json:"event_type"`
	OccurredAt    time.Time `json:"occurred_at"`
	ActorID       uuid.UUID `json:"actor_id"`       // admin user who triggered
	CorrelationID string    `json:"correlation_id"` // trace across services
	Version       int       `json:"version"`        // schema version for consumers
}

func NewBase(eventType string, actorID uuid.UUID, correlationID string) BaseEvent {
	return BaseEvent{
		EventID:       uuid.New(),
		EventType:     eventType,
		OccurredAt:    time.Now().UTC(),
		ActorID:       actorID,
		CorrelationID: correlationID,
		Version:       1,
	}
}

// ─── Coupon Events ────────────────────────────────────────────────────────────

type CouponCreatedEvent struct {
	BaseEvent
	CouponID    uuid.UUID       `json:"coupon_id"`
	Code        string          `json:"code"`
	Type        string          `json:"type"`
	Value       float64         `json:"value"`
	MinOrder    float64         `json:"min_order"`
	MaxDiscount *float64        `json:"max_discount,omitempty"`
	Quota       int             `json:"quota"`
	ExpiresAt   time.Time       `json:"expires_at"`
	Targeting   CouponTargeting `json:"targeting"`
}

type CouponGrantedEvent struct {
	BaseEvent
	CouponID uuid.UUID   `json:"coupon_id"`
	UserIDs  []uuid.UUID `json:"user_ids"` // empty = broadcast
	Segment  *Segment    `json:"segment,omitempty"`
}

type CouponBroadcastEvent struct {
	BaseEvent
	CouponID uuid.UUID `json:"coupon_id"`
	Segment  *Segment  `json:"segment,omitempty"` // nil = all users
}

// ─── Promotion Events ─────────────────────────────────────────────────────────

type PromotionCreatedEvent struct {
	BaseEvent
	PromotionID uuid.UUID `json:"promotion_id"`
	Title       string    `json:"title"`
	StartAt     time.Time `json:"start_at"`
	EndAt       time.Time `json:"end_at"`
	BannerURL   string    `json:"banner_url"`
	Targeting   *Segment  `json:"targeting,omitempty"`
}

type BannerUpdatedEvent struct {
	BaseEvent
	PromotionID uuid.UUID `json:"promotion_id"`
	OldURL      string    `json:"old_url"`
	NewURL      string    `json:"new_url"`
	MediaKey    string    `json:"media_key"` // S3 key
}

// ─── Member Events ────────────────────────────────────────────────────────────

type MemberStatusChangedEvent struct {
	BaseEvent
	MemberID   uuid.UUID `json:"member_id"`
	MemberType string    `json:"member_type"` // "user" | "driver"
	OldStatus  string    `json:"old_status"`
	NewStatus  string    `json:"new_status"`
	Reason     string    `json:"reason"`
}

// ─── Pricing Events ───────────────────────────────────────────────────────────

type PricingConfigUpdatedEvent struct {
	BaseEvent
	ConfigID    uuid.UUID          `json:"config_id"`
	ZoneID      *uuid.UUID         `json:"zone_id,omitempty"`
	Variables   map[string]float64 `json:"variables"` // full variable snapshot
	EffectiveAt time.Time          `json:"effective_at"`
}

// ─── Notification Events ──────────────────────────────────────────────────────

type NotificationSendEvent struct {
	BaseEvent
	TemplateID  string          `json:"template_id"`
	Channels    []string        `json:"channels"` // "push", "sms", "email", "in_app"
	Recipients  NotifRecipients `json:"recipients"`
	Payload     map[string]any  `json:"payload"`  // template variables
	Priority    string          `json:"priority"` // "high" | "normal" | "low"
	ScheduledAt *time.Time      `json:"scheduled_at,omitempty"`
}

type NotifRecipients struct {
	UserIDs   []uuid.UUID `json:"user_ids,omitempty"`
	DriverIDs []uuid.UUID `json:"driver_ids,omitempty"`
	Segment   *Segment    `json:"segment,omitempty"`
	Broadcast bool        `json:"broadcast"`
}

// ─── Audit Events ─────────────────────────────────────────────────────────────

type AuditLogEvent struct {
	BaseEvent
	Action     string         `json:"action"`
	Resource   string         `json:"resource"`
	ResourceID string         `json:"resource_id"`
	Before     map[string]any `json:"before,omitempty"`
	After      map[string]any `json:"after,omitempty"`
	IPAddress  string         `json:"ip_address"`
	UserAgent  string         `json:"user_agent"`
}

// ─── Shared Types ─────────────────────────────────────────────────────────────

// Segment defines an audience targeting criteria.
type Segment struct {
	Type             string         `json:"type"` // "all" | "new_users" | "inactive" | "zone" | "custom"
	ZoneIDs          []uuid.UUID    `json:"zone_ids,omitempty"`
	RegisteredAfter  *time.Time     `json:"registered_after,omitempty"`
	RegisteredBefore *time.Time     `json:"registered_before,omitempty"`
	MinTrips         *int           `json:"min_trips,omitempty"`
	MaxTrips         *int           `json:"max_trips,omitempty"`
	CustomFilter     map[string]any `json:"custom_filter,omitempty"`
}

type CouponTargeting struct {
	Scope   string      `json:"scope"` // "all" | "targeted" | "segment"
	UserIDs []uuid.UUID `json:"user_ids,omitempty"`
	Segment *Segment    `json:"segment,omitempty"`
}

// Backward compatibility alias used by older application code.
type TargetScope = string
