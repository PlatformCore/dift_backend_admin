// internal/domain/partner/entity.go
// Partner (store/merchant) aggregate and catalog model.
package partner

import (
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Types ────────────────────────────────────────────────────────────────────

type PartnerType string

const (
	TypeRestaurant    PartnerType = "restaurant"
	TypeGrocery       PartnerType = "grocery"
	TypePharmacy      PartnerType = "pharmacy"
	TypeConvenience   PartnerType = "convenience"
	TypeService       PartnerType = "service" // car wash, cleaning, etc.
	TypeEntertainment PartnerType = "entertainment"
)

type PartnerStatus string

const (
	PartnerPending   PartnerStatus = "pending"
	PartnerActive    PartnerStatus = "active"
	PartnerSuspended PartnerStatus = "suspended"
	PartnerClosed    PartnerStatus = "closed"
	PartnerDeleted   PartnerStatus = "deleted"
)

// ─── Catalog / Product ────────────────────────────────────────────────────────

type CatalogItem struct {
	ID          uuid.UUID
	PartnerID   uuid.UUID
	SKU         string
	Name        string
	Description string
	Category    string
	Price       float64
	SalePrice   *float64
	Currency    string
	ImageURL    string // S3 key or CDN URL
	IsAvailable bool
	SortOrder   int
	Tags        []string
	Metadata    map[string]any // service-specific fields
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (ci *CatalogItem) Validate() error {
	if ci.Name == "" {
		return apperrors.ValidationError("name", "item name required")
	}
	if ci.Price < 0 {
		return apperrors.ValidationError("price", "price cannot be negative")
	}
	if ci.SalePrice != nil && *ci.SalePrice > ci.Price {
		return apperrors.ValidationError("sale_price", "sale price cannot exceed regular price")
	}
	return nil
}

func (ci *CatalogItem) EffectivePrice() float64 {
	if ci.SalePrice != nil {
		return *ci.SalePrice
	}
	return ci.Price
}

// ─── Operating Hours ──────────────────────────────────────────────────────────

type DaySchedule struct {
	DayOfWeek int    // 0=Sun, 6=Sat
	OpenTime  string // "HH:MM"
	CloseTime string // "HH:MM"
	IsClosed  bool
}

// ─── Partner Aggregate ────────────────────────────────────────────────────────

type Partner struct {
	ID          uuid.UUID
	Type        PartnerType
	Status      PartnerStatus
	Name        string
	Slug        string // URL-safe identifier
	Description string

	// Contact
	Email   string
	Phone   string
	Website string

	// Location
	Address    string
	City       string
	Province   string
	Country    string
	PostalCode string
	Lat        float64
	Lng        float64
	ZoneID     *uuid.UUID

	// Media
	LogoURL     string // S3 key
	CoverURL    string // S3 key / banner image
	GalleryURLs []string

	// Business
	TaxID          string
	BankAccountID  *uuid.UUID
	CommissionPct  float64 // platform commission
	DeliveryFee    float64
	MinOrderAmount float64

	// Operations
	Schedule      []DaySchedule
	AverageRating float64
	TotalOrders   int
	IsVerified    bool
	IsFeatured    bool
	Tags          []string

	// Owner reference (links to driver/user entity if applicable)
	OwnerID   *uuid.UUID
	OwnerType string // "user" | "driver" | "company"

	// Suspension
	SuspendedAt     *time.Time
	SuspendedBy     *uuid.UUID
	SuspendedReason string

	CreatedBy uuid.UUID
	UpdatedBy uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Approve transitions partner from pending to active.
func (p *Partner) Approve(by uuid.UUID) error {
	if p.Status != PartnerPending {
		return apperrors.InvalidState(string(p.Status), string(PartnerPending))
	}
	p.Status = PartnerActive
	p.IsVerified = true
	p.UpdatedBy = by
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// Suspend temporarily halts the partner.
func (p *Partner) Suspend(by uuid.UUID, reason string) error {
	if p.Status == PartnerSuspended || p.Status == PartnerDeleted {
		return apperrors.New(apperrors.ErrConflict, "partner already suspended or deleted")
	}
	now := time.Now().UTC()
	p.Status = PartnerSuspended
	p.SuspendedAt = &now
	p.SuspendedBy = &by
	p.SuspendedReason = reason
	p.UpdatedBy = by
	p.UpdatedAt = now
	return nil
}

// Reinstate reactivates a suspended partner.
func (p *Partner) Reinstate(by uuid.UUID) error {
	if p.Status != PartnerSuspended {
		return apperrors.InvalidState(string(p.Status), string(PartnerSuspended))
	}
	p.Status = PartnerActive
	p.SuspendedAt = nil
	p.SuspendedBy = nil
	p.SuspendedReason = ""
	p.UpdatedBy = by
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// Feature pins the partner to featured listings.
func (p *Partner) Feature(featured bool, by uuid.UUID) {
	p.IsFeatured = featured
	p.UpdatedBy = by
	p.UpdatedAt = time.Now().UTC()
}

// Delete soft-deletes the partner.
func (p *Partner) Delete(by uuid.UUID) error {
	if p.Status == PartnerDeleted {
		return apperrors.New(apperrors.ErrConflict, "already deleted")
	}
	p.Status = PartnerDeleted
	p.UpdatedBy = by
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// UpdateCommission changes the platform commission rate.
func (p *Partner) UpdateCommission(pct float64, by uuid.UUID) error {
	if pct < 0 || pct > 100 {
		return apperrors.ValidationError("commission_pct", "must be 0-100")
	}
	p.CommissionPct = pct
	p.UpdatedBy = by
	p.UpdatedAt = time.Now().UTC()
	return nil
}

// ─── Repository Contract ──────────────────────────────────────────────────────

type Repository interface {
	FindByID(id uuid.UUID) (*Partner, error)
	FindBySlug(slug string) (*Partner, error)
	Search(filter Filter, page, limit int) ([]*Partner, int, error)
	Save(p *Partner) error
	Delete(id uuid.UUID) error
}

type CatalogRepository interface {
	FindByPartner(partnerID uuid.UUID, page, limit int) ([]*CatalogItem, int, error)
	FindByID(id uuid.UUID) (*CatalogItem, error)
	Save(item *CatalogItem) error
	Delete(id uuid.UUID) error
	BulkUpdateAvailability(partnerID uuid.UUID, available bool) error
}

type Filter struct {
	Status      *PartnerStatus
	Type        *PartnerType
	ZoneID      *uuid.UUID
	IsFeatured  *bool
	IsVerified  *bool
	Name        *string
	City        *string
	CreatedFrom *time.Time
	CreatedTo   *time.Time
}
