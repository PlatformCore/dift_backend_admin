package app

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"

	appconfig "github.com/yourorg/ride-admin-service/config/appconfig"
	httpserver "github.com/yourorg/ride-admin-service/internal/adapter/inbound/http"
	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/handler"
	httpadapter "github.com/yourorg/ride-admin-service/internal/adapter/inbound/runtime"
	grpcoutbound "github.com/yourorg/ride-admin-service/internal/adapter/outbound/grpc"
	httpoutbound "github.com/yourorg/ride-admin-service/internal/adapter/outbound/http"
	appcoupon "github.com/yourorg/ride-admin-service/internal/application/coupon"
	appmember "github.com/yourorg/ride-admin-service/internal/application/member"
	apppricing "github.com/yourorg/ride-admin-service/internal/application/pricing"
	apppromo "github.com/yourorg/ride-admin-service/internal/application/promotion"
	appreport "github.com/yourorg/ride-admin-service/internal/application/report"
	"github.com/yourorg/ride-admin-service/internal/integration/broker"
	"github.com/yourorg/ride-admin-service/internal/integration/cache"
	infragrpc "github.com/yourorg/ride-admin-service/internal/integration/grpc"
	"github.com/yourorg/ride-admin-service/internal/integration/storage"
	adminruntime "github.com/yourorg/ride-admin-service/internal/service_logic/service/admin"
	"github.com/yourorg/ride-admin-service/pkg/health"
	"github.com/yourorg/ride-admin-service/pkg/logger"
	"github.com/yourorg/ride-admin-service/pkg/metrics"
)

func Run() {
	log, err := logger.NewProduction("ride-admin-service")
	if err != nil {
		panic(err)
	}
	defer log.Sync()
	adminMetrics := metrics.New("ride-admin-service")

	log.Info("ride-admin-service starting")

	cfg, cfgErr := appconfig.LoadConfig("./configs/config.yaml")
	if cfgErr != nil {
		log.Warn("failed to load app config, using env fallback", zap.Error(cfgErr))
	}
	version := "v1"
	if cfg != nil && cfg.App.Version != "" {
		version = cfg.App.Version
	}
	health := health.HealthController("ride-admin-service", version)
	log.Info("service health",
		zap.String("service", health.Service),
		zap.String("version", health.Version),
		zap.String("status", health.Status),
	)

	kafkaBrokers := []string{getenv("KAFKA_BROKERS", "localhost:9092")}
	redisCfg := cache.RedisConfig{
		Addrs:        []string{getenv("REDIS_ADDR", "localhost:6379")},
		Password:     getenv("REDIS_PASSWORD", ""),
		DB:           0,
		PoolSize:     20,
		MaxRetries:   3,
		DialTimeout:  5 * time.Second,
		ReadTimeout:  3 * time.Second,
		WriteTimeout: 3 * time.Second,
	}

	redisStore, err := cache.NewStore(redisCfg, log)
	if err != nil {
		log.Fatal("failed to connect to redis", zap.Error(err))
	}
	defer redisStore.Close()

	kafkaPublisher := broker.NewPublisher(broker.PublisherConfig{
		Brokers:      kafkaBrokers,
		MaxRetries:   3,
		RetryBackoff: 500 * time.Millisecond,
		BatchSize:    100,
		BatchTimeout: 10 * time.Millisecond,
		RequiredAcks: -1,
	}, log)
	defer kafkaPublisher.Close()

	natsPublisher, err := broker.NewNATSProtoPublisher(broker.NATSPublisherConfig{
		URL:       getenv("NATS_URL", "nats://localhost:4222"),
		ClientID:  "ride-admin-service",
		Stream:    getenv("NATS_STREAM", "ADMIN_EVENTS"),
		Subjects:  []string{getenv("NATS_SUBJECT_WILDCARD", "admin.>")},
		PublishTO: 3 * time.Second,
	}, log)
	if err != nil {
		log.Warn("failed to init nats publisher, fallback to kafka only", zap.Error(err))
	}
	if natsPublisher != nil {
		defer natsPublisher.Close()
	}
	eventPublisher := broker.NewCompositePublisher(kafkaPublisher, natsPublisher)

	grpcPool := infragrpc.NewClientPool(log)
	defer grpcPool.Close()

	serviceEndpoints := []infragrpc.ServiceEndpoint{
		{Name: "coupon-service", Address: serviceAddr(cfg, "COUPON_SVC_ADDR", "localhost:9001", func(c *appconfig.Config) string { return c.Services.CouponService })},
		{Name: "promotion-service", Address: serviceAddr(cfg, "PROMOTION_SVC_ADDR", "localhost:9002", func(c *appconfig.Config) string { return c.Services.PromotionService })},
		{Name: "member-service", Address: serviceAddr(cfg, "MEMBER_SVC_ADDR", "localhost:9003", func(c *appconfig.Config) string { return c.Services.MemberService })},
		{Name: "pricing-signals-service", Address: serviceAddr(cfg, "PRICING_SIGNALS_SVC_ADDR", "localhost:9014", func(c *appconfig.Config) string { return c.Services.PricingSignalsService })},
		{Name: "partner-service", Address: serviceAddr(cfg, "PARTNER_SVC_ADDR", "localhost:9005", func(c *appconfig.Config) string { return c.Services.PartnerService })},
		{Name: "notification-service", Address: serviceAddr(cfg, "NOTIFICATION_SVC_ADDR", "localhost:9006", func(c *appconfig.Config) string { return c.Services.NotifService })},
	}
	for _, ep := range serviceEndpoints {
		if _, err := grpcPool.Connect(ep); err != nil {
			log.Warn("failed to connect to service, will retry on first call", zap.String("service", ep.Name), zap.Error(err))
		}
	}

	s3Store := storage.NewS3Store(nil, storage.S3Config{
		Bucket:     getenv("S3_BUCKET", "ride-admin-media"),
		Region:     getenv("AWS_REGION", "ap-southeast-1"),
		CDNBaseURL: getenv("CDN_BASE_URL", ""),
	}, log)

	couponAuditLogger := &couponAuditLoggerAdapter{publisher: eventPublisher}
	memberAuditLogger := &memberAuditLoggerAdapter{publisher: eventPublisher}

	couponRepo := &stubCouponRepo{}
	couponClient := grpcoutbound.NewCouponAdapter(getConn(grpcPool, "coupon-service", log), log)
	couponSvc := appcoupon.NewService(couponRepo, couponClient, eventPublisher, couponAuditLogger, log)

	promoRepo := &stubPromoRepo{}
	promoClient := grpcoutbound.NewPromotionAdapter(getConn(grpcPool, "promotion-service", log), log)
	promoSvc := apppromo.NewService(promoRepo, s3Store, promoClient, eventPublisher, log)

	userRepo := &stubUserRepo{}
	driverRepo := &stubDriverRepo{}
	memberClient := &stubMemberClient{}
	memberSvc := appmember.NewService(userRepo, driverRepo, memberClient, eventPublisher, memberAuditLogger, log)

	pricingRepo := &stubPricingRepo{}
	zoneRepo := &stubZoneRepo{}
	pricingClient := grpcoutbound.NewPricingSignalsAdapter(getConn(grpcPool, "pricing-signals-service", log), log)
	pricingSvc := apppricing.NewService(pricingRepo, zoneRepo, &pricingCacheAdapter{store: redisStore}, eventPublisher, pricingClient, log)

	reportDataSrc := &stubReportDataSource{}
	reportSvc := appreport.NewService(&stubReportRepo{}, reportDataSrc, s3Store, log)

	couponH := handler.NewCouponHandler(couponSvc, log)
	promoH := handler.NewPromotionHandler(promoSvc, log)
	memberH := handler.NewMemberHandler(memberSvc, log)
	pricingH := handler.NewPricingHandler(pricingSvc, log)
	reportH := handler.NewReportHandler(reportSvc, log)
	notifDispatcher := grpcoutbound.NewNotificationAdapter(getConn(grpcPool, "notification-service", log), log)
	notifH := handler.NewNotificationHandler(eventPublisher, notifDispatcher, log)
	controlPlaneAdapter := httpoutbound.NewControlPlaneAdapter(getenv("ADMIN_CONTROL_SHARED_SECRET", "change-this-enterprise-secret"))
	controlPlaneServices := map[string]string{
		"analys-service":           serviceAddr(cfg, "ANALYS_HTTP_ADDR", "http://localhost:9020", func(c *appconfig.Config) string { return c.Services.AnalysService }),
		"user-trip-history":        serviceAddr(cfg, "USER_TRIP_HISTORY_HTTP_ADDR", "http://localhost:8083", func(c *appconfig.Config) string { return c.Services.UserTripHistory }),
		"user-transaction-history": serviceAddr(cfg, "USER_TRANSACTION_HISTORY_HTTP_ADDR", "http://localhost:8084", func(c *appconfig.Config) string { return c.Services.UserTransactionHistory }),
		"user-profile-service":     serviceAddr(cfg, "USER_PROFILE_HTTP_ADDR", "http://localhost:8085", func(c *appconfig.Config) string { return c.Services.UserProfileService }),
		"user-order-history":       serviceAddr(cfg, "USER_ORDER_HISTORY_HTTP_ADDR", "http://localhost:8086", func(c *appconfig.Config) string { return c.Services.UserOrderHistory }),
		"user-member-service":      serviceAddr(cfg, "USER_MEMBER_HTTP_ADDR", "http://localhost:8087", func(c *appconfig.Config) string { return c.Services.UserMemberService }),
		"user-insentive-history":   serviceAddr(cfg, "USER_INSENTIVE_HISTORY_HTTP_ADDR", "http://localhost:8088", func(c *appconfig.Config) string { return c.Services.UserInsentiveHistory }),
		"driver-rewards-service":   serviceAddr(cfg, "DRIVER_REWARDS_HTTP_ADDR", "http://localhost:8092", func(c *appconfig.Config) string { return c.Services.DriverRewardsService }),
		"driver-profile-service":   serviceAddr(cfg, "DRIVER_PROFILE_HTTP_ADDR", "http://localhost:8093", func(c *appconfig.Config) string { return c.Services.DriverProfileService }),
		"driver-history-service":   serviceAddr(cfg, "DRIVER_HISTORY_HTTP_ADDR", "http://localhost:8094", func(c *appconfig.Config) string { return c.Services.DriverHistoryService }),
		"pricing-service":          serviceAddr(cfg, "PRICING_HTTP_ADDR", "http://localhost:19101", func(c *appconfig.Config) string { return c.Services.PricingService }),
		"pricing-policy-service":   serviceAddr(cfg, "PRICING_POLICY_HTTP_ADDR", "http://localhost:19102", func(c *appconfig.Config) string { return c.Services.PricingPolicyService }),
		"pricing-signals-service":  serviceAddr(cfg, "PRICING_SIGNALS_HTTP_ADDR", "http://localhost:9014", func(c *appconfig.Config) string { return c.Services.PricingSignalsService }),
		"coupon-service":           serviceAddr(cfg, "COUPON_HTTP_ADDR", "http://localhost:9001", func(c *appconfig.Config) string { return c.Services.CouponService }),
		"promotion-service":        serviceAddr(cfg, "PROMOTION_HTTP_ADDR", "http://localhost:9002", func(c *appconfig.Config) string { return c.Services.PromotionService }),
		"user-coupon-service":      serviceAddr(cfg, "USER_COUPON_HTTP_ADDR", "http://localhost:9015", func(c *appconfig.Config) string { return c.Services.UserCouponService }),
		"user-reward-service":      serviceAddr(cfg, "USER_REWARD_HTTP_ADDR", "http://localhost:9016", func(c *appconfig.Config) string { return c.Services.UserRewardService }),
		"reward-service":           serviceAddr(cfg, "REWARD_HTTP_ADDR", "http://localhost:9017", func(c *appconfig.Config) string { return c.Services.RewardService }),
		"gateway-insentive":        serviceAddr(cfg, "GATEWAY_INSENTIVE_HTTP_ADDR", "http://localhost:9018", func(c *appconfig.Config) string { return c.Services.GatewayInsentive }),
		"notification-service":     serviceAddr(cfg, "NOTIFICATION_HTTP_ADDR", "http://localhost:2222", func(c *appconfig.Config) string { return c.Services.NotifService }),
		"massenger-service":        serviceAddr(cfg, "MASSENGER_HTTP_ADDR", "http://localhost:8089", func(c *appconfig.Config) string { return c.Services.MassengerService }),
		"dift_backend_elixir":      serviceAddr(cfg, "DIFT_BACKEND_ELIXIR_HTTP_ADDR", "http://localhost:4000", func(c *appconfig.Config) string { return c.Services.ElixirService }),
		"auth-service":             serviceAddr(cfg, "AUTH_HTTP_ADDR", "http://localhost:8081", func(c *appconfig.Config) string { return c.Services.AuthService }),
		"access-control-service":   serviceAddr(cfg, "ACCESS_CONTROL_HTTP_ADDR", "http://localhost:8082", func(c *appconfig.Config) string { return c.Services.AccessControlService }),
	}
	controlPlaneH := handler.NewControlPlaneHandler(controlPlaneAdapter, eventPublisher, controlPlaneServices, log)

	adminLoader := &redisAdminLoader{cache: redisStore}

	httpSrv := httpserver.NewServer(
		httpserver.ServerConfig{
			Addr:            getenv("HTTP_ADDR", ":8080"),
			ReadTimeout:     15 * time.Second,
			WriteTimeout:    30 * time.Second,
			ShutdownTimeout: 10 * time.Second,
			JWTSecret:       []byte(getenv("JWT_SECRET", "change-me-in-production")),
			JWTIssuer:       getenv("JWT_ISSUER", "ride-admin-service"),
			RateLimit:       100,
			RateLimitWindow: time.Minute,
		},
		httpserver.Dependencies{
			CouponHandler:       couponH,
			PromotionHandler:    promoH,
			MemberHandler:       memberH,
			PricingHandler:      pricingH,
			ReportHandler:       reportH,
			NotificationHandler: notifH,
			ControlPlaneHandler: controlPlaneH,
			AdminLoader:         adminLoader,
			RateLimiter:         redisStore,
			Publisher:           eventPublisher,
			Metrics:             adminMetrics,
		},
		log,
	)

	runCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	runtimeSvc := adminruntime.NewRuntimeService(httpadapter.NewServerAdapter(httpSrv))
	errCh := make(chan error, 1)
	go func() {
		errCh <- runtimeSvc.StartService(runCtx)
	}()

	log.Info("ride-admin-service ready")
	select {
	case <-runCtx.Done():
		log.Info("shutdown signal received")
	case err := <-errCh:
		if err != nil {
			log.Error("runtime service stopped", zap.Error(err))
		}
	}

	log.Info("shutdown complete")
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func serviceAddr(cfg *appconfig.Config, envKey, fallback string, cfgSelector func(*appconfig.Config) string) string {
	if v := os.Getenv(envKey); v != "" {
		return v
	}
	if cfg != nil {
		if v := cfgSelector(cfg); v != "" {
			return v
		}
	}
	return fallback
}

func getConn(pool *infragrpc.ClientPool, name string, log *zap.Logger) *grpc.ClientConn {
	conn, err := pool.Get(name)
	if err != nil {
		log.Warn("grpc connection not ready; adapter will run in degraded mode", zap.String("service", name), zap.Error(err))
		return nil
	}
	return conn
}

type (
	stubCouponRepo       struct{}
	stubCouponClient     struct{}
	stubPromoRepo        struct{}
	stubPromoClient      struct{}
	stubUserRepo         struct{}
	stubDriverRepo       struct{}
	stubMemberClient     struct{}
	stubPricingRepo      struct{}
	stubZoneRepo         struct{}
	stubPricingClient    struct{}
	stubReportRepo       struct{}
	stubReportDataSource struct{}
)
