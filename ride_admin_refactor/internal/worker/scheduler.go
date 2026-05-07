package worker

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	apppromo "github.com/yourorg/ride-admin-service/internal/application/promotion"
	appsupport "github.com/yourorg/ride-admin-service/internal/application/support"
	domainpromo "github.com/yourorg/ride-admin-service/internal/domain/promotion"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

type Scheduler struct {
	promoSvc   *apppromo.Service
	supportSvc *appsupport.Service
	publisher  EventPublisher
	log        *zap.Logger
	stop       chan struct{}
}

func NewScheduler(
	promoSvc *apppromo.Service,
	supportSvc *appsupport.Service,
	publisher EventPublisher,
	log *zap.Logger,
) *Scheduler {
	return &Scheduler{
		promoSvc:   promoSvc,
		supportSvc: supportSvc,
		publisher:  publisher,
		log:        log,
		stop:       make(chan struct{}),
	}
}

func (s *Scheduler) Start(ctx context.Context) {
	s.log.Info("scheduler starting")

	go s.runEvery(ctx, "promo-activator", 1*time.Minute, s.activateScheduledPromotions)
	go s.runEvery(ctx, "promo-ender", 5*time.Minute, s.endExpiredPromotions)
	go s.runEvery(ctx, "sla-checker", 15*time.Minute, s.checkSLABreaches)
	go s.runEvery(ctx, "coupon-expiry", 1*time.Hour, s.markExpiredCoupons)
}

func (s *Scheduler) Stop() {
	close(s.stop)
	s.log.Info("scheduler stopped")
}

func (s *Scheduler) runEvery(ctx context.Context, name string, interval time.Duration, task func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	s.log.Info("worker started", zap.String("name", name), zap.Duration("interval", interval))

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-ticker.C:
			start := time.Now()
			s.log.Debug("worker tick", zap.String("name", name))

			func() {
				defer func() {
					if r := recover(); r != nil {
						s.log.Error("worker panic recovered", zap.String("name", name), zap.Any("panic", r))
					}
				}()
				task(ctx)
			}()

			s.log.Debug("worker done", zap.String("name", name), zap.Duration("elapsed", time.Since(start)))
		}
	}
}

func (s *Scheduler) activateScheduledPromotions(ctx context.Context) {
	filter := apppromo.ListFilter{Status: statusPtr("scheduled"), Page: 1, Limit: 100}

	promos, _, err := s.promoSvc.ListPromotions(ctx, filter)
	if err != nil {
		s.log.Error("list scheduled promotions failed", zap.Error(err))
		return
	}

	now := time.Now().UTC()
	for _, promo := range promos {
		if !now.Before(promo.StartAt) && now.Before(promo.EndAt) {
			if err := s.promoSvc.ActivatePromotion(ctx, promo.ID, systemActorID(), ""); err != nil {
				s.log.Error("auto-activate promotion failed", zap.String("promo_id", promo.ID.String()), zap.Error(err))
				continue
			}
			s.log.Info("promotion auto-activated", zap.String("promo_id", promo.ID.String()))

			_ = s.publisher.Publish(ctx, events.TopicPromotionUpdated, map[string]any{
				"promotion_id": promo.ID,
				"status":       "active",
				"triggered_by": "scheduler",
			})
		}
	}
}

func (s *Scheduler) endExpiredPromotions(ctx context.Context) {
	filter := apppromo.ListFilter{Status: statusPtr("active"), Page: 1, Limit: 100}

	promos, _, err := s.promoSvc.ListPromotions(ctx, filter)
	if err != nil {
		s.log.Error("list active promotions failed", zap.Error(err))
		return
	}

	now := time.Now().UTC()
	for _, promo := range promos {
		if now.After(promo.EndAt) {
			actor := systemActorID()
			if err := s.promoSvc.EndPromotion(ctx, promo.ID, actor, ""); err != nil {
				s.log.Error("auto-end promotion failed", zap.String("promo_id", promo.ID.String()), zap.Error(err))
				continue
			}
			s.log.Info("promotion auto-ended", zap.String("promo_id", promo.ID.String()))
			_ = s.publisher.Publish(ctx, events.TopicPromotionUpdated, map[string]any{
				"promotion_id": promo.ID,
				"status":       "ended",
				"triggered_by": "scheduler",
			})
		}
	}
}

func (s *Scheduler) checkSLABreaches(ctx context.Context) {
	count, err := s.supportSvc.OverdueCount(ctx)
	if err != nil {
		s.log.Error("overdue ticket count failed", zap.Error(err))
		return
	}

	if count > 0 {
		s.log.Warn("SLA breached tickets detected", zap.Int("count", count))
		_ = s.publisher.Publish(ctx, events.TopicNotificationSend, events.NotificationSendEvent{
			BaseEvent:  events.NewBase(events.TopicNotificationSend, systemActorID(), ""),
			TemplateID: "sla_breach_alert",
			Channels:   []string{"email", "in_app"},
			Recipients: events.NotifRecipients{Broadcast: false},
			Payload: map[string]any{
				"overdue_count": count,
				"checked_at":    time.Now().UTC().Format(time.RFC3339),
			},
			Priority: "high",
		})
	}
}

func (s *Scheduler) markExpiredCoupons(ctx context.Context) {
	s.log.Debug("coupon expiry check noop")
}

func systemActorID() uuid.UUID {
	id, _ := uuid.Parse("00000000-0000-0000-0000-000000000001")
	return id
}

func statusPtr(s string) *domainpromo.PromotionStatus {
	st := domainpromo.PromotionStatus(s)
	return &st
}

type PromotionStatus = string
