package grpcoutbound

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/grpc"

	apppricing "github.com/yourorg/ride-admin-service/internal/application/pricing"
)

// PricingSignalsAdapter is an outbound adapter for pricing-signals-service.
// It implements apppricing.PricingServiceClient.
type PricingSignalsAdapter struct {
	conn    *grpc.ClientConn
	timeout time.Duration
	log     *zap.Logger
}

func NewPricingSignalsAdapter(conn *grpc.ClientConn, log *zap.Logger) *PricingSignalsAdapter {
	return &PricingSignalsAdapter{
		conn:    conn,
		timeout: 5 * time.Second,
		log:     log,
	}
}

var _ apppricing.PricingServiceClient = (*PricingSignalsAdapter)(nil)

func (a *PricingSignalsAdapter) InvalidateConfig(ctx context.Context, zoneID *uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	zone := "global"
	if zoneID != nil {
		zone = zoneID.String()
	}
	a.log.Info("pricing-signals-service invalidate config",
		zap.String("zone_id", zone),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}
