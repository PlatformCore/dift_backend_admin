package grpcoutbound

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/grpc"

	appcoupon "github.com/yourorg/ride-admin-service/internal/application/coupon"
)

// CouponAdapter is an outbound adapter for coupon-service integration.
// It implements application port appcoupon.CouponServiceClient.
type CouponAdapter struct {
	conn    *grpc.ClientConn
	timeout time.Duration
	log     *zap.Logger
}

func NewCouponAdapter(conn *grpc.ClientConn, log *zap.Logger) *CouponAdapter {
	return &CouponAdapter{
		conn:    conn,
		timeout: 10 * time.Second,
		log:     log,
	}
}

func (a *CouponAdapter) SyncCreate(ctx context.Context, cmd appcoupon.SyncCreateCmd) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	a.log.Info("coupon-service sync create",
		zap.String("coupon_id", cmd.CouponID.String()),
		zap.String("code", cmd.Code),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}

func (a *CouponAdapter) SyncUpdate(ctx context.Context, cmd appcoupon.SyncUpdateCmd) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	a.log.Info("coupon-service sync update",
		zap.String("coupon_id", cmd.CouponID.String()),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}

func (a *CouponAdapter) SyncDelete(ctx context.Context, couponID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	a.log.Info("coupon-service sync delete",
		zap.String("coupon_id", couponID.String()),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}

func (a *CouponAdapter) GrantToUsers(ctx context.Context, couponID uuid.UUID, userIDs []uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	a.log.Info("coupon-service grant to users",
		zap.String("coupon_id", couponID.String()),
		zap.Int("user_count", len(userIDs)),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}
