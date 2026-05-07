// internal/domain/member/entity.go
// User and Driver aggregates with lifecycle state machine.
package member

import (
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Member Types ─────────────────────────────────────────────────────────────

type MemberType string

const (
	MemberTypeUser   MemberType = "user"
	MemberTypeDriver MemberType = "driver"
)

type MemberStatus string

const (
	StatusPending   MemberStatus = "pending"   // registered, unverified
	StatusActive    MemberStatus = "active"    // normal active state
	StatusBlocked   MemberStatus = "blocked"   // blocked by admin
	StatusSuspended MemberStatus = "suspended" // temp suspension
	StatusDeleted   MemberStatus = "deleted"   // soft deleted
	StatusBanned    MemberStatus = "banned"    // permanent ban
)

// validTransitions defines the allowed status state machine.
var validTransitions = map[MemberStatus][]MemberStatus{
	StatusPending:   {StatusActive, StatusDeleted},
	StatusActive:    {StatusBlocked, StatusSuspended, StatusDeleted, StatusBanned},
	StatusBlocked:   {StatusActive, StatusDeleted, StatusBanned},
	StatusSuspended: {StatusActive, StatusBlocked, StatusDeleted, StatusBanned},
	StatusBanned:    {StatusDeleted},
	StatusDeleted:   {}, // terminal
}

func (s MemberStatus) CanTransitionTo(next MemberStatus) bool {
	for _, allowed := range validTransitions[s] {
		if allowed == next {
			return true
		}
	}
	return false
}

// ─── Shared Base ──────────────────────────────────────────────────────────────

type Base struct {
	ID          uuid.UUID
	Type        MemberType
	Status      MemberStatus
	Email       string
	Phone       string
	FullName    string
	AvatarURL   string
	CountryCode string
	Timezone    string
	Language    string

	// Admin controls
	IsVerified        bool
	IsEmailVerified   bool
	IsPhoneVerified   bool
	PrivilegedCoupons []uuid.UUID // coupons granted by admin

	BlockedAt     *time.Time
	BlockedBy     *uuid.UUID
	BlockedReason string

	SuspendedUntil *time.Time
	SuspendReason  string

	LastActiveAt *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

// Transition changes status with validation.
func (b *Base) Transition(next MemberStatus, by uuid.UUID, reason string) error {
	if !b.Status.CanTransitionTo(next) {
		return apperrors.InvalidState(string(b.Status), string(next))
	}
	now := time.Now().UTC()
	switch next {
	case StatusBlocked:
		b.BlockedAt = &now
		b.BlockedBy = &by
		b.BlockedReason = reason
	case StatusDeleted:
		b.DeletedAt = &now
	}
	b.Status = next
	b.UpdatedAt = now
	return nil
}

// GrantCoupon adds a privileged coupon to the member.
func (b *Base) GrantCoupon(couponID uuid.UUID) {
	for _, id := range b.PrivilegedCoupons {
		if id == couponID {
			return // already granted
		}
	}
	b.PrivilegedCoupons = append(b.PrivilegedCoupons, couponID)
	b.UpdatedAt = time.Now().UTC()
}

// ─── User Aggregate ───────────────────────────────────────────────────────────

type User struct {
	Base
	TotalTrips       int
	TotalSpent       float64
	ReferralCode     string
	ReferredBy       *uuid.UUID
	PreferredPayment string
	HomeAddress      *Address
	WorkAddress      *Address
	Rating           float64
}

// ─── Driver Aggregate ─────────────────────────────────────────────────────────

type DriverVerificationStatus string

const (
	VerifPending   DriverVerificationStatus = "pending"
	VerifReviewing DriverVerificationStatus = "reviewing"
	VerifApproved  DriverVerificationStatus = "approved"
	VerifRejected  DriverVerificationStatus = "rejected"
)

type Driver struct {
	Base

	// Professional info
	LicenseNumber string
	LicenseExpiry time.Time
	NationalID    string
	TaxID         string

	// Vehicle
	Vehicle Vehicle

	// Verification
	VerificationStatus DriverVerificationStatus
	VerificationNote   string
	VerifiedAt         *time.Time
	VerifiedBy         *uuid.UUID

	// Performance
	TotalTripsCompleted int
	TotalEarnings       float64
	Rating              float64
	AcceptanceRate      float64
	CancellationRate    float64

	// Operating zone
	PrimaryZoneID *uuid.UUID
	ActiveZoneIDs []uuid.UUID

	// Documents (S3 keys or URLs)
	Documents DriverDocuments

	// Payout
	BankAccountID *uuid.UUID
	IsOnline      bool
}

type Vehicle struct {
	ID           uuid.UUID
	Type         string // "sedan" | "van" | "motorcycle" | "truck"
	Make         string
	Model        string
	Year         int
	PlateNumber  string
	Color        string
	InsuranceExp time.Time
}

type DriverDocuments struct {
	LicenseFront        string // S3 key
	LicenseBack         string
	NationalIDFront     string
	NationalIDBack      string
	VehicleRegistration string
	InsuranceCert       string
	ProfilePhoto        string
}

// Verify approves the driver after document review.
func (d *Driver) Verify(by uuid.UUID, note string) error {
	if d.VerificationStatus == VerifApproved {
		return apperrors.New(apperrors.ErrConflict, "driver already verified")
	}
	now := time.Now().UTC()
	d.VerificationStatus = VerifApproved
	d.VerificationNote = note
	d.VerifiedAt = &now
	d.VerifiedBy = &by
	d.UpdatedAt = now

	// Auto-activate if still pending
	if d.Status == StatusPending {
		return d.Transition(StatusActive, by, "verified by admin")
	}
	return nil
}

// Reject marks the verification as rejected with a reason.
func (d *Driver) Reject(by uuid.UUID, note string) error {
	d.VerificationStatus = VerifRejected
	d.VerificationNote = note
	d.UpdatedAt = time.Now().UTC()
	return nil
}

// ─── Value Objects ────────────────────────────────────────────────────────────

type Address struct {
	Label      string
	Street     string
	City       string
	Province   string
	PostalCode string
	Lat        float64
	Lng        float64
}

// ─── Repository Contract (interface) ─────────────────────────────────────────
// Defined here so domain doesn't depend on infrastructure.

type UserRepository interface {
	FindByID(id uuid.UUID) (*User, error)
	FindByEmail(email string) (*User, error)
	FindByPhone(phone string) (*User, error)
	Search(filter UserFilter, page, limit int) ([]*User, int, error)
	Save(u *User) error
	Delete(id uuid.UUID) error
}

type DriverRepository interface {
	FindByID(id uuid.UUID) (*Driver, error)
	FindByLicense(license string) (*Driver, error)
	Search(filter DriverFilter, page, limit int) ([]*Driver, int, error)
	FindPendingVerification(page, limit int) ([]*Driver, int, error)
	Save(d *Driver) error
	Delete(id uuid.UUID) error
}

type UserFilter struct {
	Status      *MemberStatus
	Email       *string
	Phone       *string
	Name        *string
	CreatedFrom *time.Time
	CreatedTo   *time.Time
	MinTrips    *int
	MaxTrips    *int
	CountryCode *string
}

type DriverFilter struct {
	Status             *MemberStatus
	VerificationStatus *DriverVerificationStatus
	ZoneID             *uuid.UUID
	VehicleType        *string
	Name               *string
	CreatedFrom        *time.Time
	CreatedTo          *time.Time
	IsOnline           *bool
}
