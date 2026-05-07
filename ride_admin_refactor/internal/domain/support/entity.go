// internal/domain/support/entity.go
// Support ticket aggregate with SLA tracking.
package support

import (
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Types ────────────────────────────────────────────────────────────────────

type TicketStatus string

const (
	StatusOpen       TicketStatus = "open"
	StatusInProgress TicketStatus = "in_progress"
	StatusPending    TicketStatus = "pending_user" // waiting for user reply
	StatusResolved   TicketStatus = "resolved"
	StatusClosed     TicketStatus = "closed"
	StatusEscalated  TicketStatus = "escalated"
)

type Priority string

const (
	PriorityLow      Priority = "low"
	PriorityMedium   Priority = "medium"
	PriorityHigh     Priority = "high"
	PriorityCritical Priority = "critical"
)

type Category string

const (
	CategoryPayment   Category = "payment"
	CategoryRide      Category = "ride"
	CategoryDriver    Category = "driver"
	CategoryAccount   Category = "account"
	CategoryCoupon    Category = "coupon"
	CategoryPromotion Category = "promotion"
	CategoryDelivery  Category = "delivery"
	CategoryOther     Category = "other"
)

// ─── SLA Definitions ──────────────────────────────────────────────────────────

// SLAPolicy defines response time targets per priority.
var SLAPolicy = map[Priority]struct {
	FirstResponseTarget time.Duration
	ResolutionTarget    time.Duration
}{
	PriorityCritical: {FirstResponseTarget: 1 * time.Hour, ResolutionTarget: 4 * time.Hour},
	PriorityHigh:     {FirstResponseTarget: 4 * time.Hour, ResolutionTarget: 24 * time.Hour},
	PriorityMedium:   {FirstResponseTarget: 8 * time.Hour, ResolutionTarget: 48 * time.Hour},
	PriorityLow:      {FirstResponseTarget: 24 * time.Hour, ResolutionTarget: 72 * time.Hour},
}

// ─── Comment ──────────────────────────────────────────────────────────────────

type AuthorType string

const (
	AuthorAdmin  AuthorType = "admin"
	AuthorUser   AuthorType = "user"
	AuthorSystem AuthorType = "system"
)

type Comment struct {
	ID          uuid.UUID
	TicketID    uuid.UUID
	AuthorID    uuid.UUID
	AuthorType  AuthorType
	Body        string
	IsInternal  bool     // internal note — not visible to end user
	Attachments []string // S3 keys
	CreatedAt   time.Time
}

// ─── Ticket Aggregate ─────────────────────────────────────────────────────────

type Ticket struct {
	ID          uuid.UUID
	RefNumber   string // human-readable e.g. "TKT-20250101-0042"
	Status      TicketStatus
	Priority    Priority
	Category    Category
	Subject     string
	Description string

	// Reporter
	ReporterID   uuid.UUID
	ReporterType string // "user" | "driver"

	// Assignment
	AssignedTo *uuid.UUID // admin user ID
	AssignedAt *time.Time

	// Related entities
	RideID   *uuid.UUID
	OrderID  *uuid.UUID
	CouponID *uuid.UUID

	// Tags for routing / analytics
	Tags []string

	// SLA tracking
	FirstResponseAt *time.Time
	ResolvedAt      *time.Time
	SLABreached     bool
	DueAt           time.Time // computed from priority SLA

	// Conversation
	Comments []Comment

	// Metadata
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NewTicket creates a new support ticket.
func NewTicket(
	subject, description string,
	category Category,
	priority Priority,
	reporterID uuid.UUID,
	reporterType string,
) (*Ticket, error) {
	if subject == "" {
		return nil, apperrors.ValidationError("subject", "subject is required")
	}
	if len(subject) > 300 {
		return nil, apperrors.ValidationError("subject", "subject max 300 characters")
	}

	now := time.Now().UTC()
	sla := SLAPolicy[priority]

	return &Ticket{
		ID:           uuid.New(),
		Status:       StatusOpen,
		Priority:     priority,
		Category:     category,
		Subject:      subject,
		Description:  description,
		ReporterID:   reporterID,
		ReporterType: reporterType,
		DueAt:        now.Add(sla.ResolutionTarget),
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}

// Assign assigns the ticket to an admin agent.
func (t *Ticket) Assign(adminID uuid.UUID) error {
	if t.Status == StatusClosed || t.Status == StatusResolved {
		return apperrors.New(apperrors.ErrPreconditionFailed, "cannot assign a closed or resolved ticket")
	}
	now := time.Now().UTC()
	t.AssignedTo = &adminID
	t.AssignedAt = &now
	if t.Status == StatusOpen {
		t.Status = StatusInProgress
	}
	t.UpdatedAt = now
	return nil
}

// AddComment adds a new comment and updates SLA tracking.
func (t *Ticket) AddComment(authorID uuid.UUID, authorType AuthorType, body string, isInternal bool, attachments []string) error {
	if body == "" {
		return apperrors.ValidationError("body", "comment body required")
	}

	now := time.Now().UTC()
	comment := Comment{
		ID:          uuid.New(),
		TicketID:    t.ID,
		AuthorID:    authorID,
		AuthorType:  authorType,
		Body:        body,
		IsInternal:  isInternal,
		Attachments: attachments,
		CreatedAt:   now,
	}
	t.Comments = append(t.Comments, comment)

	// Track first admin response for SLA
	if authorType == AuthorAdmin && !isInternal && t.FirstResponseAt == nil {
		t.FirstResponseAt = &now
	}

	// Auto-transition status based on who replied
	if authorType == AuthorAdmin && t.Status == StatusPending {
		t.Status = StatusInProgress
	} else if authorType == AuthorUser && t.Status == StatusInProgress {
		t.Status = StatusPending
	}

	t.UpdatedAt = now
	return nil
}

// Resolve marks the ticket as resolved.
func (t *Ticket) Resolve(by uuid.UUID, note string) error {
	if t.Status == StatusResolved || t.Status == StatusClosed {
		return apperrors.New(apperrors.ErrConflict, "ticket already resolved or closed")
	}
	now := time.Now().UTC()
	t.Status = StatusResolved
	t.ResolvedAt = &now
	t.UpdatedAt = now

	// Add resolution note
	if note != "" {
		_ = t.AddComment(by, AuthorAdmin, note, false, nil)
	}

	// Check if SLA was breached
	if now.After(t.DueAt) {
		t.SLABreached = true
	}
	return nil
}

// Close permanently closes the ticket.
func (t *Ticket) Close(by uuid.UUID) error {
	if t.Status == StatusClosed {
		return apperrors.New(apperrors.ErrConflict, "ticket already closed")
	}
	t.Status = StatusClosed
	t.UpdatedAt = time.Now().UTC()
	return nil
}

// Escalate raises priority and flags for senior review.
func (t *Ticket) Escalate(by uuid.UUID, reason string) error {
	t.Status = StatusEscalated
	if t.Priority != PriorityCritical {
		// Bump priority one level
		switch t.Priority {
		case PriorityLow:
			t.Priority = PriorityMedium
		case PriorityMedium:
			t.Priority = PriorityHigh
		case PriorityHigh:
			t.Priority = PriorityCritical
		}
		// Recalculate SLA
		t.DueAt = time.Now().UTC().Add(SLAPolicy[t.Priority].ResolutionTarget)
	}
	_ = t.AddComment(by, AuthorSystem, "[ESCALATED] "+reason, true, nil)
	t.UpdatedAt = time.Now().UTC()
	return nil
}

// IsOverdue returns true if SLA deadline has passed without resolution.
func (t *Ticket) IsOverdue() bool {
	return t.Status != StatusResolved && t.Status != StatusClosed && time.Now().UTC().After(t.DueAt)
}
