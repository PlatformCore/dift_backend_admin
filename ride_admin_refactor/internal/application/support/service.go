// internal/application/support/service.go
// Support ticket service — create, assign, respond, escalate, resolve.
package support

import (
	"context"

	"github.com/google/uuid"
	"go.uber.org/zap"

	domainsupport "github.com/yourorg/ride-admin-service/internal/domain/support"
	"github.com/yourorg/ride-admin-service/pkg/errors"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

// ─── Ports ────────────────────────────────────────────────────────────────────

type Repository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*domainsupport.Ticket, error)
	FindByRefNumber(ctx context.Context, ref string) (*domainsupport.Ticket, error)
	List(ctx context.Context, filter ListFilter) ([]*domainsupport.Ticket, int, error)
	Save(ctx context.Context, t *domainsupport.Ticket) error
	CountOverdue(ctx context.Context) (int, error)
}

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

// ─── Commands ─────────────────────────────────────────────────────────────────

type CreateTicketCmd struct {
	Subject      string
	Description  string
	Category     domainsupport.Category
	Priority     domainsupport.Priority
	ReporterID   uuid.UUID
	ReporterType string
	RideID       *uuid.UUID
	CouponID     *uuid.UUID
	Tags         []string
}

type ReplyTicketCmd struct {
	TicketID    uuid.UUID
	AuthorID    uuid.UUID
	Body        string
	IsInternal  bool
	Attachments []string
}

type ListFilter struct {
	Status      *domainsupport.TicketStatus
	Priority    *domainsupport.Priority
	Category    *domainsupport.Category
	AssignedTo  *uuid.UUID
	IsOverdue   *bool
	Page, Limit int
}

// ─── Service ──────────────────────────────────────────────────────────────────

type Service struct {
	repo      Repository
	publisher EventPublisher
	log       *zap.Logger
}

func NewService(repo Repository, publisher EventPublisher, log *zap.Logger) *Service {
	return &Service{repo: repo, publisher: publisher, log: log}
}

func (s *Service) CreateTicket(ctx context.Context, cmd CreateTicketCmd) (*domainsupport.Ticket, error) {
	ticket, err := domainsupport.NewTicket(
		cmd.Subject, cmd.Description,
		cmd.Category, cmd.Priority,
		cmd.ReporterID, cmd.ReporterType,
	)
	if err != nil {
		return nil, err
	}

	ticket.RideID = cmd.RideID
	ticket.CouponID = cmd.CouponID
	ticket.Tags = cmd.Tags

	if err := s.repo.Save(ctx, ticket); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "save ticket", err)
	}

	// Notify support admins via notification service
	_ = s.publisher.Publish(ctx, events.TopicNotificationSend, events.NotificationSendEvent{
		BaseEvent:  events.NewBase(events.TopicNotificationSend, cmd.ReporterID, ""),
		TemplateID: "support_ticket_created",
		Channels:   []string{"in_app"},
		Recipients: events.NotifRecipients{Broadcast: false},
		Payload:    map[string]any{"ticket_id": ticket.ID, "subject": ticket.Subject, "priority": ticket.Priority},
		Priority:   "high",
	})

	s.log.Info("support ticket created",
		zap.String("ticket_id", ticket.ID.String()),
		zap.String("priority", string(ticket.Priority)),
	)
	return ticket, nil
}

func (s *Service) AssignTicket(ctx context.Context, ticketID, adminID uuid.UUID) error {
	ticket, err := s.repo.FindByID(ctx, ticketID)
	if err != nil {
		return err
	}

	if err := ticket.Assign(adminID); err != nil {
		return err
	}

	return s.repo.Save(ctx, ticket)
}

func (s *Service) Reply(ctx context.Context, cmd ReplyTicketCmd) error {
	ticket, err := s.repo.FindByID(ctx, cmd.TicketID)
	if err != nil {
		return err
	}

	if err := ticket.AddComment(cmd.AuthorID, domainsupport.AuthorAdmin, cmd.Body, cmd.IsInternal, cmd.Attachments); err != nil {
		return err
	}

	if err := s.repo.Save(ctx, ticket); err != nil {
		return errors.Wrap(errors.ErrInternal, "save ticket", err)
	}

	// Notify user of admin reply (non-internal only)
	if !cmd.IsInternal {
		_ = s.publisher.Publish(ctx, events.TopicNotificationSend, events.NotificationSendEvent{
			BaseEvent:  events.NewBase(events.TopicNotificationSend, cmd.AuthorID, ""),
			TemplateID: "support_admin_reply",
			Channels:   []string{"push", "in_app"},
			Recipients: events.NotifRecipients{UserIDs: []uuid.UUID{ticket.ReporterID}},
			Payload:    map[string]any{"ticket_id": ticket.ID, "ref": ticket.RefNumber},
			Priority:   "normal",
		})
	}
	return nil
}

func (s *Service) Resolve(ctx context.Context, ticketID, adminID uuid.UUID, note string) error {
	ticket, err := s.repo.FindByID(ctx, ticketID)
	if err != nil {
		return err
	}

	if err := ticket.Resolve(adminID, note); err != nil {
		return err
	}

	if err := s.repo.Save(ctx, ticket); err != nil {
		return errors.Wrap(errors.ErrInternal, "save ticket", err)
	}

	_ = s.publisher.Publish(ctx, events.TopicSupportTicketUpdate, map[string]any{
		"ticket_id": ticketID, "status": domainsupport.StatusResolved,
		"sla_breached": ticket.SLABreached,
	})
	return nil
}

func (s *Service) Escalate(ctx context.Context, ticketID, adminID uuid.UUID, reason string) error {
	ticket, err := s.repo.FindByID(ctx, ticketID)
	if err != nil {
		return err
	}

	if err := ticket.Escalate(adminID, reason); err != nil {
		return err
	}

	return s.repo.Save(ctx, ticket)
}

func (s *Service) Close(ctx context.Context, ticketID, adminID uuid.UUID) error {
	ticket, err := s.repo.FindByID(ctx, ticketID)
	if err != nil {
		return err
	}

	if err := ticket.Close(adminID); err != nil {
		return err
	}

	return s.repo.Save(ctx, ticket)
}

func (s *Service) GetTicket(ctx context.Context, id uuid.UUID) (*domainsupport.Ticket, error) {
	return s.repo.FindByID(ctx, id)
}

func (s *Service) ListTickets(ctx context.Context, filter ListFilter) ([]*domainsupport.Ticket, int, error) {
	return s.repo.List(ctx, filter)
}

func (s *Service) OverdueCount(ctx context.Context) (int, error) {
	return s.repo.CountOverdue(ctx)
}
