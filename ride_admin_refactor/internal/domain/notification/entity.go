// internal/domain/notification/entity.go
// Notification template definitions and delivery tracking.
package notification

import (
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Channel Types ────────────────────────────────────────────────────────────

type Channel string

const (
	ChannelPush  Channel = "push"
	ChannelSMS   Channel = "sms"
	ChannelEmail Channel = "email"
	ChannelInApp Channel = "in_app"
	ChannelLine  Channel = "line" // LINE messaging for TH market
)

// ─── Template ─────────────────────────────────────────────────────────────────

type TemplateStatus string

const (
	TemplateDraft    TemplateStatus = "draft"
	TemplateActive   TemplateStatus = "active"
	TemplateArchived TemplateStatus = "archived"
)

// Template defines a reusable notification template with variable substitution.
type Template struct {
	ID          uuid.UUID
	TemplateID  string // human-readable identifier e.g. "coupon_granted"
	Name        string
	Description string
	Channels    []Channel // which channels this template supports
	Status      TemplateStatus

	// Per-channel content
	PushTitle     string `json:"push_title"`
	PushBody      string `json:"push_body"`
	SMSBody       string `json:"sms_body"`
	EmailSubject  string `json:"email_subject"`
	EmailHTMLBody string `json:"email_html_body"`
	InAppTitle    string `json:"in_app_title"`
	InAppBody     string `json:"in_app_body"`

	// Available variables e.g. ["user_name", "coupon_code", "discount_amount"]
	Variables []string

	// Audience restriction
	AudienceType string // "all" | "users" | "drivers"

	// A/B test support
	IsABTest bool
	VariantA string
	VariantB string

	CreatedBy uuid.UUID
	UpdatedBy uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Validate checks template completeness.
func (t *Template) Validate() error {
	if t.TemplateID == "" {
		return apperrors.ValidationError("template_id", "template ID required")
	}
	if t.Name == "" {
		return apperrors.ValidationError("name", "template name required")
	}
	if len(t.Channels) == 0 {
		return apperrors.ValidationError("channels", "at least one channel required")
	}
	for _, ch := range t.Channels {
		switch ch {
		case ChannelPush:
			if t.PushTitle == "" || t.PushBody == "" {
				return apperrors.ValidationError("push_body", "push title and body required for push channel")
			}
		case ChannelSMS:
			if t.SMSBody == "" {
				return apperrors.ValidationError("sms_body", "SMS body required for SMS channel")
			}
		case ChannelEmail:
			if t.EmailSubject == "" || t.EmailHTMLBody == "" {
				return apperrors.ValidationError("email_html_body", "email subject and body required for email channel")
			}
		}
	}
	return nil
}

// Activate transitions a draft template to active.
func (t *Template) Activate() error {
	if t.Status != TemplateDraft {
		return apperrors.InvalidState(string(t.Status), string(TemplateDraft))
	}
	if err := t.Validate(); err != nil {
		return err
	}
	t.Status = TemplateActive
	t.UpdatedAt = time.Now().UTC()
	return nil
}

// ─── Delivery Record ──────────────────────────────────────────────────────────

type DeliveryStatus string

const (
	DeliveryPending   DeliveryStatus = "pending"
	DeliveryQueued    DeliveryStatus = "queued"
	DeliveryDelivered DeliveryStatus = "delivered"
	DeliveryFailed    DeliveryStatus = "failed"
	DeliveryBounced   DeliveryStatus = "bounced"
)

// DeliveryRecord tracks a single notification delivery attempt.
type DeliveryRecord struct {
	ID            uuid.UUID
	TemplateID    string
	Channel       Channel
	RecipientID   uuid.UUID
	RecipientType string // "user" | "driver"
	Payload       map[string]any
	Status        DeliveryStatus
	ErrorMessage  string
	SentAt        *time.Time
	DeliveredAt   *time.Time
	ReadAt        *time.Time
	CreatedAt     time.Time
}

// ─── Built-in Template IDs ────────────────────────────────────────────────────
// Convention for template_id values used across the system.

const (
	TplCouponGranted        = "coupon_granted"
	TplCouponExpiringSoon   = "coupon_expiring_soon"
	TplPromotionNew         = "promotion_new"
	TplDriverVerified       = "driver_verified"
	TplDriverRejected       = "driver_rejected"
	TplAccountBlocked       = "account_blocked"
	TplAccountUnblocked     = "account_unblocked"
	TplSupportReply         = "support_admin_reply"
	TplSupportTicketCreated = "support_ticket_created"
	TplSLABreachAlert       = "sla_breach_alert"
	TplSystemMaintenance    = "system_maintenance"
	TplPriceUpdate          = "price_update_notice"
)
