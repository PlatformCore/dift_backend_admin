// internal/application/partner/service.go
// Partner application service — manage stores, catalog, approval, suspension.
package partner

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	domainpartner "github.com/yourorg/ride-admin-service/internal/domain/partner"
	"github.com/yourorg/ride-admin-service/pkg/errors"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

// ─── Ports ────────────────────────────────────────────────────────────────────

type PartnerServiceClient interface {
	SuspendPartner(ctx context.Context, partnerID uuid.UUID, reason string) error
	ApprovePartner(ctx context.Context, partnerID uuid.UUID) error
}

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

// ─── Commands ─────────────────────────────────────────────────────────────────

type CreatePartnerCmd struct {
	Type           domainpartner.PartnerType
	Name           string
	Slug           string
	Description    string
	Email          string
	Phone          string
	Address        string
	City           string
	Province       string
	Country        string
	PostalCode     string
	Lat, Lng       float64
	ZoneID         *uuid.UUID
	TaxID          string
	CommissionPct  float64
	DeliveryFee    float64
	MinOrderAmount float64
	Tags           []string
	OwnerID        *uuid.UUID
	OwnerType      string
	ActorID        uuid.UUID
	TraceID        string
}

type UpdatePartnerCmd struct {
	PartnerID      uuid.UUID
	Name           *string
	Description    *string
	Email          *string
	Phone          *string
	CommissionPct  *float64
	DeliveryFee    *float64
	MinOrderAmount *float64
	IsFeatured     *bool
	Tags           []string
	Schedule       []domainpartner.DaySchedule
	ActorID        uuid.UUID
	TraceID        string
}

type ListPartnerFilter struct {
	Status      *domainpartner.PartnerStatus
	Type        *domainpartner.PartnerType
	ZoneID      *uuid.UUID
	IsFeatured  *bool
	IsVerified  *bool
	Name        *string
	City        *string
	Page, Limit int
}

type UpsertCatalogItemCmd struct {
	ItemID      *uuid.UUID // nil = create
	PartnerID   uuid.UUID
	SKU         string
	Name        string
	Description string
	Category    string
	Price       float64
	SalePrice   *float64
	Currency    string
	ImageURL    string
	IsAvailable bool
	SortOrder   int
	Tags        []string
	ActorID     uuid.UUID
}

// ─── Service ──────────────────────────────────────────────────────────────────

type Service struct {
	repo        domainpartner.Repository
	catalogRepo domainpartner.CatalogRepository
	client      PartnerServiceClient
	publisher   EventPublisher
	log         *zap.Logger
}

func NewService(
	repo domainpartner.Repository,
	catalogRepo domainpartner.CatalogRepository,
	client PartnerServiceClient,
	publisher EventPublisher,
	log *zap.Logger,
) *Service {
	return &Service{
		repo: repo, catalogRepo: catalogRepo,
		client: client, publisher: publisher, log: log,
	}
}

func (s *Service) CreatePartner(ctx context.Context, cmd CreatePartnerCmd) (*domainpartner.Partner, error) {
	// Check slug uniqueness
	if existing, _ := s.repo.FindBySlug(cmd.Slug); existing != nil {
		return nil, errors.New(errors.ErrAlreadyExists, "partner slug already taken")
	}

	p := &domainpartner.Partner{
		ID:             uuid.New(),
		Type:           cmd.Type,
		Status:         domainpartner.PartnerPending,
		Name:           cmd.Name,
		Slug:           cmd.Slug,
		Description:    cmd.Description,
		Email:          cmd.Email,
		Phone:          cmd.Phone,
		Address:        cmd.Address,
		City:           cmd.City,
		Province:       cmd.Province,
		Country:        cmd.Country,
		PostalCode:     cmd.PostalCode,
		Lat:            cmd.Lat,
		Lng:            cmd.Lng,
		ZoneID:         cmd.ZoneID,
		TaxID:          cmd.TaxID,
		CommissionPct:  cmd.CommissionPct,
		DeliveryFee:    cmd.DeliveryFee,
		MinOrderAmount: cmd.MinOrderAmount,
		Tags:           cmd.Tags,
		OwnerID:        cmd.OwnerID,
		OwnerType:      cmd.OwnerType,
		CreatedBy:      cmd.ActorID,
		UpdatedBy:      cmd.ActorID,
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}

	if err := s.repo.Save(p); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "failed to save partner", err)
	}

	s.log.Info("partner created", zap.String("id", p.ID.String()), zap.String("name", p.Name))
	return p, nil
}

func (s *Service) UpdatePartner(ctx context.Context, cmd UpdatePartnerCmd) (*domainpartner.Partner, error) {
	p, err := s.repo.FindByID(cmd.PartnerID)
	if err != nil {
		return nil, err
	}

	if cmd.Name != nil {
		p.Name = *cmd.Name
	}
	if cmd.Description != nil {
		p.Description = *cmd.Description
	}
	if cmd.Email != nil {
		p.Email = *cmd.Email
	}
	if cmd.Phone != nil {
		p.Phone = *cmd.Phone
	}
	if cmd.IsFeatured != nil {
		p.Feature(*cmd.IsFeatured, cmd.ActorID)
	}
	if cmd.Tags != nil {
		p.Tags = cmd.Tags
	}
	if cmd.Schedule != nil {
		p.Schedule = cmd.Schedule
	}
	if cmd.DeliveryFee != nil {
		p.DeliveryFee = *cmd.DeliveryFee
	}
	if cmd.MinOrderAmount != nil {
		p.MinOrderAmount = *cmd.MinOrderAmount
	}
	if cmd.CommissionPct != nil {
		if err := p.UpdateCommission(*cmd.CommissionPct, cmd.ActorID); err != nil {
			return nil, err
		}
	}
	p.UpdatedBy = cmd.ActorID
	p.UpdatedAt = time.Now().UTC()

	if err := s.repo.Save(p); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "failed to update partner", err)
	}
	return p, nil
}

func (s *Service) ApprovePartner(ctx context.Context, partnerID, actorID uuid.UUID, traceID string) error {
	p, err := s.repo.FindByID(partnerID)
	if err != nil {
		return err
	}

	if err := p.Approve(actorID); err != nil {
		return err
	}

	if err := s.repo.Save(p); err != nil {
		return errors.Wrap(errors.ErrInternal, "save partner", err)
	}

	// Sync to partner service
	go func() {
		gCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.client.ApprovePartner(gCtx, partnerID); err != nil {
			s.log.Error("partner service approve sync failed", zap.Error(err))
		}
	}()

	return s.publisher.Publish(ctx, events.TopicPartnerApproved, map[string]any{
		"partner_id": partnerID, "actor_id": actorID,
	})
}

func (s *Service) SuspendPartner(ctx context.Context, partnerID, actorID uuid.UUID, reason, traceID string) error {
	p, err := s.repo.FindByID(partnerID)
	if err != nil {
		return err
	}

	if err := p.Suspend(actorID, reason); err != nil {
		return err
	}

	if err := s.repo.Save(p); err != nil {
		return errors.Wrap(errors.ErrInternal, "save partner", err)
	}

	go func() {
		gCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.client.SuspendPartner(gCtx, partnerID, reason); err != nil {
			s.log.Error("partner service suspend sync failed", zap.Error(err))
		}
	}()

	return s.publisher.Publish(ctx, events.TopicPartnerSuspended, map[string]any{
		"partner_id": partnerID, "reason": reason,
	})
}

func (s *Service) ReinstatePartner(ctx context.Context, partnerID, actorID uuid.UUID) error {
	p, err := s.repo.FindByID(partnerID)
	if err != nil {
		return err
	}
	if err := p.Reinstate(actorID); err != nil {
		return err
	}
	return s.repo.Save(p)
}

func (s *Service) DeletePartner(ctx context.Context, partnerID, actorID uuid.UUID) error {
	p, err := s.repo.FindByID(partnerID)
	if err != nil {
		return err
	}
	if err := p.Delete(actorID); err != nil {
		return err
	}
	return s.repo.Save(p)
}

func (s *Service) GetPartner(ctx context.Context, partnerID uuid.UUID) (*domainpartner.Partner, error) {
	return s.repo.FindByID(partnerID)
}

func (s *Service) ListPartners(ctx context.Context, filter ListPartnerFilter) ([]*domainpartner.Partner, int, error) {
	df := domainpartner.Filter{
		Status:     filter.Status,
		Type:       filter.Type,
		ZoneID:     filter.ZoneID,
		IsFeatured: filter.IsFeatured,
		IsVerified: filter.IsVerified,
		Name:       filter.Name,
		City:       filter.City,
	}
	return s.repo.Search(df, filter.Page, filter.Limit)
}

// ─── Catalog Management ───────────────────────────────────────────────────────

func (s *Service) UpsertCatalogItem(ctx context.Context, cmd UpsertCatalogItemCmd) (*domainpartner.CatalogItem, error) {
	var item *domainpartner.CatalogItem

	if cmd.ItemID != nil {
		existing, err := s.catalogRepo.FindByID(*cmd.ItemID)
		if err != nil {
			return nil, err
		}
		item = existing
	} else {
		item = &domainpartner.CatalogItem{
			ID:        uuid.New(),
			PartnerID: cmd.PartnerID,
			Currency:  "THB",
			CreatedAt: time.Now().UTC(),
		}
	}

	item.SKU = cmd.SKU
	item.Name = cmd.Name
	item.Description = cmd.Description
	item.Category = cmd.Category
	item.Price = cmd.Price
	item.SalePrice = cmd.SalePrice
	item.ImageURL = cmd.ImageURL
	item.IsAvailable = cmd.IsAvailable
	item.SortOrder = cmd.SortOrder
	item.Tags = cmd.Tags
	item.UpdatedAt = time.Now().UTC()

	if err := item.Validate(); err != nil {
		return nil, err
	}

	if err := s.catalogRepo.Save(item); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "save catalog item", err)
	}

	_ = s.publisher.Publish(ctx, events.TopicCatalogUpdated, map[string]any{
		"partner_id": cmd.PartnerID, "item_id": item.ID,
	})
	return item, nil
}

func (s *Service) DeleteCatalogItem(ctx context.Context, itemID uuid.UUID) error {
	return s.catalogRepo.Delete(itemID)
}

func (s *Service) ListCatalogItems(ctx context.Context, partnerID uuid.UUID, page, limit int) ([]*domainpartner.CatalogItem, int, error) {
	return s.catalogRepo.FindByPartner(partnerID, page, limit)
}

func (s *Service) ToggleCatalogAvailability(ctx context.Context, partnerID uuid.UUID, available bool) error {
	return s.catalogRepo.BulkUpdateAvailability(partnerID, available)
}
