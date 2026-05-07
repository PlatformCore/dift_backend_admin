// internal/application/promotion/service.go
// Promotion application service — orchestrates domain, S3, broker, and gRPC.
package promotion

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	domainpromo "github.com/yourorg/ride-admin-service/internal/domain/promotion"
	"github.com/yourorg/ride-admin-service/internal/integration/storage"
	"github.com/yourorg/ride-admin-service/pkg/errors"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

// ─── Ports ────────────────────────────────────────────────────────────────────

type Repository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*domainpromo.Promotion, error)
	List(ctx context.Context, filter ListFilter) ([]*domainpromo.Promotion, int, error)
	Save(ctx context.Context, p *domainpromo.Promotion) error
	Delete(ctx context.Context, id uuid.UUID) error
}

type PromotionServiceClient interface {
	SyncCreate(ctx context.Context, p *domainpromo.Promotion) error
	SyncUpdate(ctx context.Context, p *domainpromo.Promotion) error
	SyncDelete(ctx context.Context, promoID uuid.UUID) error
}

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

// ─── Commands ─────────────────────────────────────────────────────────────────

type CreatePromotionCmd struct {
	Type          domainpromo.PromotionType
	Title         string
	Description   string
	StartAt       time.Time
	EndAt         time.Time
	TermsURL      string
	ActionURL     string
	ActionLabel   string
	Tags          []string
	IsHighlighted bool
	DisplayOrder  int
	ActorID       uuid.UUID
	TraceID       string
}

type UpdatePromotionCmd struct {
	PromotionID   uuid.UUID
	Title         *string
	Description   *string
	EndAt         *time.Time
	TermsURL      *string
	ActionURL     *string
	ActionLabel   *string
	IsHighlighted *bool
	DisplayOrder  *int
	Tags          []string
	ActorID       uuid.UUID
	TraceID       string
}

type UploadBannerCmd struct {
	PromotionID uuid.UUID
	FileName    string
	Content     []byte
	MimeType    string
	MediaType   domainpromo.MediaType
	AltText     string
	DeepLink    string
	Order       int
	SizeBytes   int64
	ActorID     uuid.UUID
	TraceID     string
}

type ReplaceBannerCmd struct {
	PromotionID uuid.UUID
	MediaType   domainpromo.MediaType
	FileName    string
	Content     []byte
	MimeType    string
	SizeBytes   int64
	ActorID     uuid.UUID
	TraceID     string
}

type ListFilter struct {
	Status      *domainpromo.PromotionStatus
	Type        *domainpromo.PromotionType
	Page, Limit int
}

// ─── Service ──────────────────────────────────────────────────────────────────

type Service struct {
	repo      Repository
	s3        *storage.S3Store
	client    PromotionServiceClient
	publisher EventPublisher
	log       *zap.Logger
}

func NewService(
	repo Repository,
	s3 *storage.S3Store,
	client PromotionServiceClient,
	publisher EventPublisher,
	log *zap.Logger,
) *Service {
	return &Service{repo: repo, s3: s3, client: client, publisher: publisher, log: log}
}

func (s *Service) CreatePromotion(ctx context.Context, cmd CreatePromotionCmd) (*domainpromo.Promotion, error) {
	promo, err := domainpromo.NewPromotion(cmd.Type, cmd.Title, cmd.Description, cmd.StartAt, cmd.EndAt, cmd.ActorID)
	if err != nil {
		return nil, err
	}

	promo.TermsURL = cmd.TermsURL
	promo.ActionURL = cmd.ActionURL
	promo.ActionLabel = cmd.ActionLabel
	promo.Tags = cmd.Tags
	promo.IsHighlighted = cmd.IsHighlighted
	promo.DisplayOrder = cmd.DisplayOrder

	if err := s.repo.Save(ctx, promo); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "failed to save promotion", err)
	}

	go func() {
		gCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.client.SyncCreate(gCtx, promo); err != nil {
			s.log.Error("failed to sync promotion create", zap.Error(err))
		}
	}()

	_ = s.publisher.Publish(ctx, events.TopicPromotionCreated, events.PromotionCreatedEvent{
		BaseEvent:   events.NewBase(events.TopicPromotionCreated, cmd.ActorID, cmd.TraceID),
		PromotionID: promo.ID,
		Title:       promo.Title,
		StartAt:     promo.StartAt,
		EndAt:       promo.EndAt,
		Targeting:   promo.Targeting,
	})
	return promo, nil
}

func (s *Service) UpdatePromotion(ctx context.Context, cmd UpdatePromotionCmd) (*domainpromo.Promotion, error) {
	promo, err := s.repo.FindByID(ctx, cmd.PromotionID)
	if err != nil {
		return nil, err
	}

	if cmd.Title != nil {
		promo.Title = *cmd.Title
	}
	if cmd.Description != nil {
		promo.Description = *cmd.Description
	}
	if cmd.EndAt != nil {
		promo.EndAt = *cmd.EndAt
	}
	if cmd.TermsURL != nil {
		promo.TermsURL = *cmd.TermsURL
	}
	if cmd.ActionURL != nil {
		promo.ActionURL = *cmd.ActionURL
	}
	if cmd.ActionLabel != nil {
		promo.ActionLabel = *cmd.ActionLabel
	}
	if cmd.IsHighlighted != nil {
		promo.IsHighlighted = *cmd.IsHighlighted
	}
	if cmd.DisplayOrder != nil {
		promo.DisplayOrder = *cmd.DisplayOrder
	}
	if cmd.Tags != nil {
		promo.Tags = cmd.Tags
	}
	promo.UpdatedBy = cmd.ActorID
	promo.UpdatedAt = time.Now().UTC()

	if err := s.repo.Save(ctx, promo); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "failed to update promotion", err)
	}
	_ = s.publisher.Publish(ctx, events.TopicPromotionUpdated, map[string]any{
		"promotion_id": promo.ID, "updated_by": cmd.ActorID,
	})
	return promo, nil
}

func (s *Service) DeletePromotion(ctx context.Context, id, actorID uuid.UUID, traceID string) error {
	promo, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return err
	}

	if err := promo.Delete(actorID); err != nil {
		return err
	}

	if err := s.repo.Save(ctx, promo); err != nil {
		return errors.Wrap(errors.ErrInternal, "failed to delete promotion", err)
	}

	// Clean up all S3 assets for this promotion
	go func() {
		_ = s.s3.DeleteFolder(context.Background(), "promotions/"+id.String()+"/")
	}()

	_ = s.client.SyncDelete(ctx, id)
	_ = s.publisher.Publish(ctx, events.TopicPromotionDeleted, map[string]any{"promotion_id": id})
	return nil
}

func (s *Service) SchedulePromotion(ctx context.Context, id, actorID uuid.UUID, traceID string) error {
	promo, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if err := promo.Schedule(); err != nil {
		return err
	}
	return s.repo.Save(ctx, promo)
}

func (s *Service) ActivatePromotion(ctx context.Context, id, actorID uuid.UUID, traceID string) error {
	promo, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if err := promo.Activate(); err != nil {
		return err
	}
	if err := s.repo.Save(ctx, promo); err != nil {
		return err
	}
	_ = s.publisher.Publish(ctx, events.TopicPromotionUpdated, map[string]any{
		"promotion_id": id, "status": domainpromo.PromStatusActive,
	})
	return nil
}

func (s *Service) EndPromotion(ctx context.Context, id, actorID uuid.UUID, traceID string) error {
	promo, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if err := promo.End(actorID); err != nil {
		return err
	}
	return s.repo.Save(ctx, promo)
}

func (s *Service) SetTargeting(ctx context.Context, id uuid.UUID, segment *events.Segment, actorID uuid.UUID) error {
	promo, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return err
	}
	promo.SetTargeting(segment)
	return s.repo.Save(ctx, promo)
}

func (s *Service) LinkCoupon(ctx context.Context, promoID, couponID, actorID uuid.UUID) error {
	promo, err := s.repo.FindByID(ctx, promoID)
	if err != nil {
		return err
	}
	promo.LinkCoupon(couponID)
	return s.repo.Save(ctx, promo)
}

// UploadBanner uploads image to S3 and attaches to promotion.
func (s *Service) UploadBanner(ctx context.Context, cmd UploadBannerCmd) (*domainpromo.Banner, error) {
	promo, err := s.repo.FindByID(ctx, cmd.PromotionID)
	if err != nil {
		return nil, err
	}

	meta, err := s.s3.UploadBanner(ctx, cmd.PromotionID, cmd.FileName, cmd.Content, cmd.MimeType)
	if err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "s3 upload failed", err)
	}

	banner := domainpromo.Banner{
		MediaType:  cmd.MediaType,
		S3Key:      meta.S3Key,
		PublicURL:  meta.PublicURL,
		SizeBytes:  meta.SizeBytes,
		MimeType:   cmd.MimeType,
		AltText:    cmd.AltText,
		DeepLink:   cmd.DeepLink,
		Order:      cmd.Order,
		UploadedBy: cmd.ActorID,
		IsActive:   true,
	}

	if err := promo.AddBanner(banner); err != nil {
		_ = s.s3.Delete(ctx, meta.S3Key) // rollback S3 upload
		return nil, err
	}

	if err := s.repo.Save(ctx, promo); err != nil {
		_ = s.s3.Delete(ctx, meta.S3Key)
		return nil, errors.Wrap(errors.ErrInternal, "failed to save promotion", err)
	}

	_ = s.publisher.Publish(ctx, events.TopicBannerUpdated, events.BannerUpdatedEvent{
		BaseEvent:   events.NewBase(events.TopicBannerUpdated, cmd.ActorID, cmd.TraceID),
		PromotionID: cmd.PromotionID,
		NewURL:      meta.PublicURL,
		MediaKey:    meta.S3Key,
	})

	addedBanner := promo.Banners[len(promo.Banners)-1]
	return &addedBanner, nil
}

// ReplaceBanner swaps a banner by media type, deleting the old S3 object.
func (s *Service) ReplaceBanner(ctx context.Context, cmd ReplaceBannerCmd) (*domainpromo.Banner, error) {
	promo, err := s.repo.FindByID(ctx, cmd.PromotionID)
	if err != nil {
		return nil, err
	}

	// Find old banner S3 key for deletion
	var oldKey string
	for _, b := range promo.Banners {
		if b.MediaType == cmd.MediaType && b.IsActive {
			oldKey = b.S3Key
			break
		}
	}

	meta, err := s.s3.UploadBanner(ctx, cmd.PromotionID, cmd.FileName, cmd.Content, cmd.MimeType)
	if err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "s3 upload failed", err)
	}

	newBanner := domainpromo.Banner{
		MediaType:  cmd.MediaType,
		S3Key:      meta.S3Key,
		PublicURL:  meta.PublicURL,
		SizeBytes:  meta.SizeBytes,
		MimeType:   cmd.MimeType,
		IsActive:   true,
		UploadedBy: cmd.ActorID,
	}

	if err := promo.ReplaceBanner(cmd.MediaType, newBanner); err != nil {
		return nil, err
	}

	if err := s.repo.Save(ctx, promo); err != nil {
		return nil, err
	}

	// Delete old S3 object asynchronously
	if oldKey != "" {
		go func() { _ = s.s3.Delete(context.Background(), oldKey) }()
	}

	_ = s.publisher.Publish(ctx, events.TopicBannerUpdated, events.BannerUpdatedEvent{
		BaseEvent:   events.NewBase(events.TopicBannerUpdated, cmd.ActorID, cmd.TraceID),
		PromotionID: cmd.PromotionID,
		OldURL:      oldKey,
		NewURL:      meta.PublicURL,
		MediaKey:    meta.S3Key,
	})

	return &newBanner, nil
}

func (s *Service) DeleteBanner(ctx context.Context, promoID, bannerID, actorID uuid.UUID) error {
	promo, err := s.repo.FindByID(ctx, promoID)
	if err != nil {
		return err
	}

	// Find S3 key before removing
	var s3Key string
	for _, b := range promo.Banners {
		if b.ID == bannerID {
			s3Key = b.S3Key
			break
		}
	}

	if err := promo.RemoveBanner(bannerID); err != nil {
		return err
	}
	if err := s.repo.Save(ctx, promo); err != nil {
		return err
	}

	if s3Key != "" {
		go func() { _ = s.s3.Delete(context.Background(), s3Key) }()
	}
	return nil
}

func (s *Service) GetPromotion(ctx context.Context, id uuid.UUID) (*domainpromo.Promotion, error) {
	return s.repo.FindByID(ctx, id)
}

func (s *Service) ListPromotions(ctx context.Context, filter ListFilter) ([]*domainpromo.Promotion, int, error) {
	return s.repo.List(ctx, filter)
}
