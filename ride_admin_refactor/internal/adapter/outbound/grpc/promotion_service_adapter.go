package grpcoutbound

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/grpc"

	apppromo "github.com/yourorg/ride-admin-service/internal/application/promotion"
	domainpromo "github.com/yourorg/ride-admin-service/internal/domain/promotion"
)

// PromotionAdapter is an outbound adapter for promotion-service integration.
// It implements application port apppromo.PromotionServiceClient.
type PromotionAdapter struct {
	conn    *grpc.ClientConn
	timeout time.Duration
	log     *zap.Logger
}

func NewPromotionAdapter(conn *grpc.ClientConn, log *zap.Logger) *PromotionAdapter {
	return &PromotionAdapter{
		conn:    conn,
		timeout: 10 * time.Second,
		log:     log,
	}
}

var _ apppromo.PromotionServiceClient = (*PromotionAdapter)(nil)

func (a *PromotionAdapter) SyncCreate(ctx context.Context, p *domainpromo.Promotion) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	a.log.Info("promotion-service sync create",
		zap.String("promotion_id", p.ID.String()),
		zap.String("title", p.Title),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}

func (a *PromotionAdapter) SyncUpdate(ctx context.Context, p *domainpromo.Promotion) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	a.log.Info("promotion-service sync update",
		zap.String("promotion_id", p.ID.String()),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}

func (a *PromotionAdapter) SyncDelete(ctx context.Context, promoID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	a.log.Info("promotion-service sync delete",
		zap.String("promotion_id", promoID.String()),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}
