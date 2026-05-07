// internal/domain/promotion/entity.go
// Promotion aggregate — manages promotions, banners, and audience targeting.
package promotion

import (
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

// ─── Types ────────────────────────────────────────────────────────────────────

type PromotionType string

const (
	TypeBanner   PromotionType = "banner" // purely visual, links to deep link
	TypeCashback PromotionType = "cashback"
	TypeDiscount PromotionType = "discount"
	TypeFreeRide PromotionType = "free_ride"
	TypeReferral PromotionType = "referral"
	TypeEvent    PromotionType = "event" // special events (new year etc.)
)

type PromotionStatus string

const (
	PromStatusDraft     PromotionStatus = "draft"
	PromStatusScheduled PromotionStatus = "scheduled"
	PromStatusActive    PromotionStatus = "active"
	PromStatusEnded     PromotionStatus = "ended"
	PromStatusDeleted   PromotionStatus = "deleted"
)

type MediaType string

const (
	MediaBanner    MediaType = "banner"    // main banner image
	MediaThumbnail MediaType = "thumbnail" // list thumbnail
	MediaSquare    MediaType = "square"    // square format (social)
	MediaDeepLink  MediaType = "deep_link" // linked action
)

// ─── Banner Entity ────────────────────────────────────────────────────────────

// Banner represents a single media asset attached to a promotion.
type Banner struct {
	ID         uuid.UUID
	MediaType  MediaType
	S3Key      string // e.g., "promotions/2025/q1/banner-hero.webp"
	PublicURL  string // CDN URL
	Width      int    // px
	Height     int    // px
	SizeBytes  int64
	MimeType   string // "image/webp", "image/jpeg"
	AltText    string
	DeepLink   string // deep link URL for tap action
	Order      int    // display order if multiple banners
	UploadedBy uuid.UUID
	UploadedAt time.Time
	IsActive   bool
}

func (b *Banner) Validate() error {
	if b.S3Key == "" {
		return apperrors.ValidationError("s3_key", "S3 key required")
	}
	if b.PublicURL == "" {
		return apperrors.ValidationError("public_url", "public URL required")
	}
	validMimes := map[string]bool{
		"image/jpeg": true, "image/png": true,
		"image/webp": true, "image/gif": true,
	}
	if !validMimes[b.MimeType] {
		return apperrors.ValidationError("mime_type", "unsupported image format")
	}
	const maxSizeBytes = 5 * 1024 * 1024 // 5 MB
	if b.SizeBytes > maxSizeBytes {
		return apperrors.ValidationError("size_bytes", "image exceeds 5MB limit")
	}
	return nil
}

// ─── Promotion Aggregate ──────────────────────────────────────────────────────

type Promotion struct {
	ID          uuid.UUID
	Type        PromotionType
	Status      PromotionStatus
	Title       string
	Description string
	TermsURL    string

	// Associated coupon (optional)
	CouponID *uuid.UUID

	// Media assets
	Banners []Banner

	// Scheduling
	StartAt time.Time
	EndAt   time.Time

	// Audience targeting
	Targeting *events.Segment

	// Display config
	DisplayOrder  int
	IsHighlighted bool // pinned to top of promotion list

	// Deep link
	ActionURL   string
	ActionLabel string

	// Metadata
	Tags      []string
	CreatedBy uuid.UUID
	UpdatedBy uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NewPromotion constructs and validates a new promotion.
func NewPromotion(
	promType PromotionType,
	title, description string,
	startAt, endAt time.Time,
	createdBy uuid.UUID,
) (*Promotion, error) {
	if title == "" {
		return nil, apperrors.ValidationError("title", "title is required")
	}
	if endAt.Before(startAt) {
		return nil, apperrors.ValidationError("end_at", "end must be after start")
	}
	if endAt.Before(time.Now().UTC()) {
		return nil, apperrors.ValidationError("end_at", "end date is in the past")
	}

	return &Promotion{
		ID:          uuid.New(),
		Type:        promType,
		Status:      PromStatusDraft,
		Title:       title,
		Description: description,
		StartAt:     startAt,
		EndAt:       endAt,
		CreatedBy:   createdBy,
		UpdatedBy:   createdBy,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}, nil
}

// Schedule transitions a draft to scheduled.
func (p *Promotion) Schedule() error {
	if p.Status != PromStatusDraft {
		return apperrors.InvalidState(string(p.Status), string(PromStatusDraft))
	}
	if len(p.Banners) == 0 {
		return apperrors.New(apperrors.ErrPreconditionFailed, "at least one banner is required before scheduling")
	}
	p.Status = PromStatusScheduled
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// Activate transitions to active (called by scheduler or manual admin action).
func (p *Promotion) Activate() error {
	if p.Status != PromStatusScheduled && p.Status != PromStatusDraft {
		return apperrors.InvalidState(string(p.Status), "draft|scheduled")
	}
	p.Status = PromStatusActive
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// End terminates the promotion.
func (p *Promotion) End(by uuid.UUID) error {
	if p.Status == PromStatusDeleted || p.Status == PromStatusEnded {
		return apperrors.New(apperrors.ErrConflict, "promotion already ended or deleted")
	}
	p.Status = PromStatusEnded
	p.UpdatedBy = by
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// Delete soft-deletes the promotion.
func (p *Promotion) Delete(by uuid.UUID) error {
	if p.Status == PromStatusDeleted {
		return apperrors.New(apperrors.ErrConflict, "already deleted")
	}
	p.Status = PromStatusDeleted
	p.UpdatedBy = by
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// AddBanner attaches a new banner asset.
func (p *Promotion) AddBanner(b Banner) error {
	if err := b.Validate(); err != nil {
		return err
	}
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	b.UploadedAt = time.Now().UTC()
	p.Banners = append(p.Banners, b)
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// ReplaceBanner swaps an existing banner by media type.
func (p *Promotion) ReplaceBanner(mediaType MediaType, newBanner Banner) error {
	if err := newBanner.Validate(); err != nil {
		return err
	}
	newBanner.MediaType = mediaType
	newBanner.ID = uuid.New()
	newBanner.UploadedAt = time.Now().UTC()

	for i, b := range p.Banners {
		if b.MediaType == mediaType {
			// Deactivate old, insert new
			p.Banners[i].IsActive = false
			p.Banners = append(p.Banners, newBanner)
			p.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	// Not found — just add
	return p.AddBanner(newBanner)
}

// RemoveBanner removes a banner by ID.
func (p *Promotion) RemoveBanner(bannerID uuid.UUID) error {
	for i, b := range p.Banners {
		if b.ID == bannerID {
			p.Banners = append(p.Banners[:i], p.Banners[i+1:]...)
			p.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return apperrors.NotFound("banner", bannerID.String())
}

// ActiveBanners returns only active/latest banners per type.
func (p *Promotion) ActiveBanners() []Banner {
	// Return most recent per media type
	latest := make(map[MediaType]Banner)
	for _, b := range p.Banners {
		if existing, ok := latest[b.MediaType]; !ok || b.UploadedAt.After(existing.UploadedAt) {
			latest[b.MediaType] = b
		}
	}
	result := make([]Banner, 0, len(latest))
	for _, b := range latest {
		result = append(result, b)
	}
	return result
}

// SetTargeting configures audience targeting.
func (p *Promotion) SetTargeting(segment *events.Segment) {
	p.Targeting = segment
	p.UpdatedAt = time.Now().UTC()
}

// LinkCoupon associates a coupon with this promotion.
func (p *Promotion) LinkCoupon(couponID uuid.UUID) {
	p.CouponID = &couponID
	p.UpdatedAt = time.Now().UTC()
}

// IsAutoActivatable checks if promotion should be auto-activated by the scheduler.
func (p *Promotion) IsAutoActivatable() bool {
	now := time.Now().UTC()
	return p.Status == PromStatusScheduled &&
		!now.Before(p.StartAt) &&
		now.Before(p.EndAt)
}
