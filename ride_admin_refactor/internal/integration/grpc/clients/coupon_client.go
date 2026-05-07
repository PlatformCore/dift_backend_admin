// internal/infrastructure/grpc/clients/coupon_client.go
// gRPC client adapter for the coupon microservice admin interface.
// Calls the admin endpoint exposed by the coupon service.
package clients

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	appcoupon "github.com/yourorg/ride-admin-service/internal/application/coupon"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// CouponAdminClient implements appcoupon.CouponServiceClient.
// It wraps the generated protobuf stub (CouponAdminServiceClient).
// Replace the stub calls below with actual generated pb calls once proto is compiled.
type CouponAdminClient struct {
	conn    *grpc.ClientConn
	timeout time.Duration
	log     *zap.Logger
}

func NewCouponAdminClient(conn *grpc.ClientConn, log *zap.Logger) *CouponAdminClient {
	return &CouponAdminClient{conn: conn, timeout: 10 * time.Second, log: log}
}

// SyncCreate calls coupon service to create its internal copy of the coupon.
func (c *CouponAdminClient) SyncCreate(ctx context.Context, cmd appcoupon.SyncCreateCmd) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	// In production, replace with:
	// stub := pb.NewCouponAdminServiceClient(c.conn)
	// _, err := stub.AdminCreateCoupon(ctx, &pb.AdminCreateCouponRequest{
	//     CouponId:     cmd.CouponID.String(),
	//     Code:         cmd.Code,
	//     Type:         cmd.Type,
	//     Amount:       cmd.Amount,
	//     MaxDiscount:  cmd.MaxDiscount,
	//     MinOrder:     cmd.MinOrder,
	//     Quota:        int32(cmd.Quota),
	//     PerUserQuota: int32(cmd.PerUserQuota),
	//     ExpiresAt:    timestamppb.New(cmd.ExpiresAt),
	// })
	// return mapGRPCError(err)

	c.log.Debug("coupon sync create (stub)",
		zap.String("coupon_id", cmd.CouponID.String()),
		zap.String("code", cmd.Code),
	)
	return nil // stub
}

// SyncUpdate pushes a coupon update to the coupon service.
func (c *CouponAdminClient) SyncUpdate(ctx context.Context, cmd appcoupon.SyncUpdateCmd) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	c.log.Debug("coupon sync update (stub)", zap.String("coupon_id", cmd.CouponID.String()))
	return nil
}

// SyncDelete notifies the coupon service to mark a coupon as deleted.
func (c *CouponAdminClient) SyncDelete(ctx context.Context, couponID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	c.log.Debug("coupon sync delete (stub)", zap.String("coupon_id", couponID.String()))
	return nil
}

// GrantToUsers tells the coupon service to grant the coupon to a list of users.
func (c *CouponAdminClient) GrantToUsers(ctx context.Context, couponID uuid.UUID, userIDs []uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	if len(userIDs) == 0 {
		return nil
	}
	c.log.Debug("coupon grant to users (stub)",
		zap.String("coupon_id", couponID.String()),
		zap.Int("user_count", len(userIDs)),
	)
	return nil
}

// ─── Member Admin Client ──────────────────────────────────────────────────────

type MemberAdminClient struct {
	conn    *grpc.ClientConn
	timeout time.Duration
	log     *zap.Logger
}

func NewMemberAdminClient(conn *grpc.ClientConn, log *zap.Logger) *MemberAdminClient {
	return &MemberAdminClient{conn: conn, timeout: 10 * time.Second, log: log}
}

type RemoteUserDetail struct {
	ID           uuid.UUID
	Status       string
	Email        string
	Phone        string
	FullName     string
	TotalTrips   int
	TotalSpent   float64
	CreatedAt    time.Time
	LastActiveAt *time.Time
}

type RemoteDriverDetail struct {
	ID                 uuid.UUID
	Status             string
	Email              string
	FullName           string
	VerificationStatus string
	TotalTrips         int
	Rating             float64
	AcceptanceRate     float64
}

func (c *MemberAdminClient) GetUserDetail(ctx context.Context, userID uuid.UUID) (*RemoteUserDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	// stub — replace with pb call
	return &RemoteUserDetail{ID: userID}, nil
}

func (c *MemberAdminClient) GetDriverDetail(ctx context.Context, driverID uuid.UUID) (*RemoteDriverDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return &RemoteDriverDetail{ID: driverID}, nil
}

func (c *MemberAdminClient) UpdateUserStatus(ctx context.Context, userID uuid.UUID, status, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	c.log.Info("member service: update user status",
		zap.String("user_id", userID.String()),
		zap.String("status", status),
		zap.String("reason", reason),
	)
	return nil
}

func (c *MemberAdminClient) UpdateDriverStatus(ctx context.Context, driverID uuid.UUID, st, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	c.log.Info("member service: update driver status",
		zap.String("driver_id", driverID.String()),
		zap.String("status", st),
	)
	return nil
}

func (c *MemberAdminClient) VerifyDriver(ctx context.Context, driverID uuid.UUID, approved bool, note string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	c.log.Info("member service: verify driver",
		zap.String("driver_id", driverID.String()),
		zap.Bool("approved", approved),
		zap.String("note", note),
	)
	return nil
}

// ─── Pricing Admin Client ─────────────────────────────────────────────────────

type PricingAdminClient struct {
	conn    *grpc.ClientConn
	timeout time.Duration
	log     *zap.Logger
}

func NewPricingAdminClient(conn *grpc.ClientConn, log *zap.Logger) *PricingAdminClient {
	return &PricingAdminClient{conn: conn, timeout: 5 * time.Second, log: log}
}

// InvalidateConfig tells the pricing service to evict its local in-memory config cache.
func (c *PricingAdminClient) InvalidateConfig(ctx context.Context, zoneID *uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	zoneStr := "global"
	if zoneID != nil {
		zoneStr = zoneID.String()
	}

	c.log.Info("pricing service: invalidate config cache", zap.String("zone", zoneStr))
	// stub — replace with:
	// stub := pb.NewPricingAdminServiceClient(c.conn)
	// _, err := stub.InvalidateConfigCache(ctx, &pb.InvalidateConfigRequest{ZoneId: zoneStr})
	// return mapGRPCError(err)
	return nil
}

// ─── Promotion Admin Client ───────────────────────────────────────────────────

type PromotionAdminClient struct {
	conn    *grpc.ClientConn
	timeout time.Duration
	log     *zap.Logger
}

func NewPromotionAdminClient(conn *grpc.ClientConn, log *zap.Logger) *PromotionAdminClient {
	return &PromotionAdminClient{conn: conn, timeout: 10 * time.Second, log: log}
}

func (c *PromotionAdminClient) SyncCreate(ctx context.Context, promo any) error {
	c.log.Debug("promotion sync create (stub)")
	return nil
}

func (c *PromotionAdminClient) SyncUpdate(ctx context.Context, promo any) error {
	c.log.Debug("promotion sync update (stub)")
	return nil
}

func (c *PromotionAdminClient) SyncDelete(ctx context.Context, promoID uuid.UUID) error {
	c.log.Debug("promotion sync delete (stub)", zap.String("promo_id", promoID.String()))
	return nil
}

// ─── Partner HTTP Client ──────────────────────────────────────────────────────
// Partner service uses REST (HTTP) not gRPC — different from other services.

type PartnerHTTPClient struct {
	baseURL string
	timeout time.Duration
	log     *zap.Logger
}

func NewPartnerHTTPClient(baseURL string, log *zap.Logger) *PartnerHTTPClient {
	return &PartnerHTTPClient{baseURL: baseURL, timeout: 10 * time.Second, log: log}
}

func (c *PartnerHTTPClient) SuspendPartner(ctx context.Context, partnerID uuid.UUID, reason string) error {
	// HTTP PATCH {baseURL}/admin/partners/{id}/suspend
	c.log.Info("partner service: suspend partner",
		zap.String("partner_id", partnerID.String()),
		zap.String("reason", reason),
	)
	return nil
}

func (c *PartnerHTTPClient) ApprovePartner(ctx context.Context, partnerID uuid.UUID) error {
	c.log.Info("partner service: approve partner", zap.String("partner_id", partnerID.String()))
	return nil
}

// ─── gRPC error mapper ────────────────────────────────────────────────────────

func mapGRPCError(err error) error {
	if err == nil {
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}

	switch st.Code() {
	case codes.NotFound:
		return apperrors.New(apperrors.ErrNotFound, st.Message())
	case codes.AlreadyExists:
		return apperrors.New(apperrors.ErrAlreadyExists, st.Message())
	case codes.InvalidArgument:
		return apperrors.New(apperrors.ErrValidation, st.Message())
	case codes.PermissionDenied:
		return apperrors.New(apperrors.ErrPermissionDenied, st.Message())
	case codes.Unavailable, codes.DeadlineExceeded:
		return apperrors.New(apperrors.ErrServiceUnavailable, fmt.Sprintf("downstream service unavailable: %s", st.Message()))
	default:
		return apperrors.New(apperrors.ErrInternal, st.Message())
	}
}
