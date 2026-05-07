package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	appcoupon "github.com/yourorg/ride-admin-service/internal/application/coupon"
	appmember "github.com/yourorg/ride-admin-service/internal/application/member"
	apppromo "github.com/yourorg/ride-admin-service/internal/application/promotion"
	appreport "github.com/yourorg/ride-admin-service/internal/application/report"
	domainadmin "github.com/yourorg/ride-admin-service/internal/domain/admin"
	domaincoupon "github.com/yourorg/ride-admin-service/internal/domain/coupon"
	domainmember "github.com/yourorg/ride-admin-service/internal/domain/member"
	domainpricing "github.com/yourorg/ride-admin-service/internal/domain/pricing"
	domainpromo "github.com/yourorg/ride-admin-service/internal/domain/promotion"
	domainreport "github.com/yourorg/ride-admin-service/internal/domain/report"
	"github.com/yourorg/ride-admin-service/internal/integration/cache"
)

type couponAuditLoggerAdapter struct {
	publisher appcoupon.EventPublisher
}

func (a *couponAuditLoggerAdapter) Log(ctx context.Context, entry appcoupon.AuditEntry) error {
	return a.publisher.Publish(ctx, "admin.audit.log", entry)
}

type memberAuditLoggerAdapter struct {
	publisher appmember.EventPublisher
}

func (a *memberAuditLoggerAdapter) Log(ctx context.Context, entry appmember.AuditEntry) error {
	return a.publisher.Publish(ctx, "admin.audit.log", entry)
}

type redisAdminLoader struct{ cache *cache.Store }

func (r *redisAdminLoader) LoadAdmin(ctx context.Context, id uuid.UUID) (*domainadmin.Admin, error) {
	_ = ctx
	_ = id
	return nil, nil
}

type pricingCacheAdapter struct {
	store *cache.Store
}

func (a *pricingCacheAdapter) SetHash(ctx context.Context, key string, fields map[string]float64, ttl time.Duration) error {
	return a.store.SetHash(ctx, key, fields, ttl)
}

func (a *pricingCacheAdapter) SetJSON(ctx context.Context, key string, value any, ttl time.Duration) error {
	return a.store.SetJSON(ctx, key, value, ttl)
}

func (a *pricingCacheAdapter) Delete(ctx context.Context, key string) error {
	return a.store.Delete(ctx, key)
}

func (a *pricingCacheAdapter) Publish(ctx context.Context, channel, message string) error {
	return a.store.Publish(ctx, channel, message)
}

func (s *stubCouponRepo) FindByID(ctx context.Context, id uuid.UUID) (*domaincoupon.Coupon, error) {
	_ = ctx
	_ = id
	return nil, nil
}

func (s *stubCouponRepo) FindByCode(ctx context.Context, code string) (*domaincoupon.Coupon, error) {
	_ = ctx
	_ = code
	return nil, nil
}

func (s *stubCouponRepo) List(ctx context.Context, filter appcoupon.ListFilter) ([]*domaincoupon.Coupon, int, error) {
	_ = ctx
	_ = filter
	return []*domaincoupon.Coupon{}, 0, nil
}

func (s *stubCouponRepo) Save(ctx context.Context, c *domaincoupon.Coupon) error {
	_ = ctx
	_ = c
	return nil
}

func (s *stubCouponRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_ = ctx
	_ = id
	return nil
}

func (s *stubCouponClient) SyncCreate(ctx context.Context, cmd appcoupon.SyncCreateCmd) error {
	_ = ctx
	_ = cmd
	return nil
}

func (s *stubCouponClient) SyncUpdate(ctx context.Context, cmd appcoupon.SyncUpdateCmd) error {
	_ = ctx
	_ = cmd
	return nil
}

func (s *stubCouponClient) SyncDelete(ctx context.Context, couponID uuid.UUID) error {
	_ = ctx
	_ = couponID
	return nil
}

func (s *stubCouponClient) GrantToUsers(ctx context.Context, couponID uuid.UUID, userIDs []uuid.UUID) error {
	_ = ctx
	_ = couponID
	_ = userIDs
	return nil
}

func (s *stubPromoRepo) FindByID(ctx context.Context, id uuid.UUID) (*domainpromo.Promotion, error) {
	_ = ctx
	_ = id
	return nil, nil
}

func (s *stubPromoRepo) List(ctx context.Context, filter apppromo.ListFilter) ([]*domainpromo.Promotion, int, error) {
	_ = ctx
	_ = filter
	return []*domainpromo.Promotion{}, 0, nil
}

func (s *stubPromoRepo) Save(ctx context.Context, p *domainpromo.Promotion) error {
	_ = ctx
	_ = p
	return nil
}

func (s *stubPromoRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_ = ctx
	_ = id
	return nil
}

func (s *stubPromoClient) SyncCreate(ctx context.Context, p *domainpromo.Promotion) error {
	_ = ctx
	_ = p
	return nil
}

func (s *stubPromoClient) SyncUpdate(ctx context.Context, p *domainpromo.Promotion) error {
	_ = ctx
	_ = p
	return nil
}

func (s *stubPromoClient) SyncDelete(ctx context.Context, promoID uuid.UUID) error {
	_ = ctx
	_ = promoID
	return nil
}

func (s *stubUserRepo) FindByID(id uuid.UUID) (*domainmember.User, error) {
	_ = id
	return nil, nil
}

func (s *stubUserRepo) FindByEmail(email string) (*domainmember.User, error) {
	_ = email
	return nil, nil
}

func (s *stubUserRepo) FindByPhone(phone string) (*domainmember.User, error) {
	_ = phone
	return nil, nil
}

func (s *stubUserRepo) Search(filter domainmember.UserFilter, page, limit int) ([]*domainmember.User, int, error) {
	_ = filter
	_ = page
	_ = limit
	return []*domainmember.User{}, 0, nil
}

func (s *stubUserRepo) Save(u *domainmember.User) error {
	_ = u
	return nil
}

func (s *stubUserRepo) Delete(id uuid.UUID) error {
	_ = id
	return nil
}

func (s *stubDriverRepo) FindByID(id uuid.UUID) (*domainmember.Driver, error) {
	_ = id
	return nil, nil
}

func (s *stubDriverRepo) FindByLicense(license string) (*domainmember.Driver, error) {
	_ = license
	return nil, nil
}

func (s *stubDriverRepo) Search(filter domainmember.DriverFilter, page, limit int) ([]*domainmember.Driver, int, error) {
	_ = filter
	_ = page
	_ = limit
	return []*domainmember.Driver{}, 0, nil
}

func (s *stubDriverRepo) FindPendingVerification(page, limit int) ([]*domainmember.Driver, int, error) {
	_ = page
	_ = limit
	return []*domainmember.Driver{}, 0, nil
}

func (s *stubDriverRepo) Save(d *domainmember.Driver) error {
	_ = d
	return nil
}

func (s *stubDriverRepo) Delete(id uuid.UUID) error {
	_ = id
	return nil
}

func (s *stubMemberClient) GetUserDetail(ctx context.Context, userID uuid.UUID) (*appmember.RemoteUserDetail, error) {
	_ = ctx
	_ = userID
	return nil, nil
}

func (s *stubMemberClient) GetDriverDetail(ctx context.Context, driverID uuid.UUID) (*appmember.RemoteDriverDetail, error) {
	_ = ctx
	_ = driverID
	return nil, nil
}

func (s *stubMemberClient) UpdateUserStatus(ctx context.Context, userID uuid.UUID, status string, reason string) error {
	_ = ctx
	_ = userID
	_ = status
	_ = reason
	return nil
}

func (s *stubMemberClient) UpdateDriverStatus(ctx context.Context, driverID uuid.UUID, status string, reason string) error {
	_ = ctx
	_ = driverID
	_ = status
	_ = reason
	return nil
}

func (s *stubMemberClient) VerifyDriver(ctx context.Context, driverID uuid.UUID, approved bool, note string) error {
	_ = ctx
	_ = driverID
	_ = approved
	_ = note
	return nil
}

func (s *stubPricingRepo) FindByID(ctx context.Context, id uuid.UUID) (*domainpricing.PricingConfig, error) {
	_ = ctx
	_ = id
	return nil, nil
}

func (s *stubPricingRepo) FindByZone(ctx context.Context, zoneID *uuid.UUID) (*domainpricing.PricingConfig, error) {
	_ = ctx
	_ = zoneID
	return nil, nil
}

func (s *stubPricingRepo) ListAll(ctx context.Context) ([]*domainpricing.PricingConfig, error) {
	_ = ctx
	return []*domainpricing.PricingConfig{}, nil
}

func (s *stubPricingRepo) Save(ctx context.Context, cfg *domainpricing.PricingConfig) error {
	_ = ctx
	_ = cfg
	return nil
}

func (s *stubZoneRepo) FindByID(ctx context.Context, id uuid.UUID) (*domainpricing.Zone, error) {
	_ = ctx
	_ = id
	return nil, nil
}

func (s *stubZoneRepo) ListAll(ctx context.Context) ([]*domainpricing.Zone, error) {
	_ = ctx
	return []*domainpricing.Zone{}, nil
}

func (s *stubZoneRepo) FindContaining(ctx context.Context, lat, lng float64) (*domainpricing.Zone, error) {
	_ = ctx
	_ = lat
	_ = lng
	return nil, nil
}

func (s *stubZoneRepo) Save(ctx context.Context, z *domainpricing.Zone) error {
	_ = ctx
	_ = z
	return nil
}

func (s *stubZoneRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_ = ctx
	_ = id
	return nil
}

func (s *stubPricingClient) InvalidateConfig(ctx context.Context, zoneID *uuid.UUID) error {
	_ = ctx
	_ = zoneID
	return nil
}

func (s *stubReportRepo) Save(ctx context.Context, r *domainreport.ReportRequest) error {
	_ = ctx
	_ = r
	return nil
}

func (s *stubReportRepo) FindByID(ctx context.Context, id uuid.UUID) (*domainreport.ReportRequest, error) {
	_ = ctx
	_ = id
	return nil, nil
}

func (s *stubReportRepo) List(ctx context.Context, filter appreport.ListFilter) ([]*domainreport.ReportRequest, int, error) {
	_ = ctx
	_ = filter
	return []*domainreport.ReportRequest{}, 0, nil
}

func (s *stubReportRepo) Update(ctx context.Context, r *domainreport.ReportRequest) error {
	_ = ctx
	_ = r
	return nil
}

func (s *stubReportDataSource) QueryRevenue(ctx context.Context, q appreport.RevenueQuery) ([]domainreport.ReportRow, domainreport.ReportRow, error) {
	_ = ctx
	_ = q
	return []domainreport.ReportRow{}, domainreport.ReportRow{}, nil
}

func (s *stubReportDataSource) QueryDriverPerformance(ctx context.Context, q appreport.DriverPerfQuery) ([]domainreport.ReportRow, domainreport.ReportRow, error) {
	_ = ctx
	_ = q
	return []domainreport.ReportRow{}, domainreport.ReportRow{}, nil
}

func (s *stubReportDataSource) QueryCouponUsage(ctx context.Context, q appreport.CouponQuery) ([]domainreport.ReportRow, domainreport.ReportRow, error) {
	_ = ctx
	_ = q
	return []domainreport.ReportRow{}, domainreport.ReportRow{}, nil
}

func (s *stubReportDataSource) QueryUserGrowth(ctx context.Context, q appreport.UserGrowthQuery) ([]domainreport.ReportRow, domainreport.ReportRow, error) {
	_ = ctx
	_ = q
	return []domainreport.ReportRow{}, domainreport.ReportRow{}, nil
}

func (s *stubReportDataSource) QueryPartnerSales(ctx context.Context, q appreport.PartnerSalesQuery) ([]domainreport.ReportRow, domainreport.ReportRow, error) {
	_ = ctx
	_ = q
	return []domainreport.ReportRow{}, domainreport.ReportRow{}, nil
}

func (s *stubReportDataSource) QueryAuditTrail(ctx context.Context, q appreport.AuditQuery) ([]domainreport.ReportRow, domainreport.ReportRow, error) {
	_ = ctx
	_ = q
	return []domainreport.ReportRow{}, domainreport.ReportRow{}, nil
}

func (s *stubReportDataSource) QueryDemandSupply(ctx context.Context, from, to time.Time, zoneIDs []uuid.UUID) ([]domainreport.ReportRow, domainreport.ReportRow, error) {
	_ = ctx
	_ = from
	_ = to
	_ = zoneIDs
	return []domainreport.ReportRow{}, domainreport.ReportRow{}, nil
}
