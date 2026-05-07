// cmd/server/main.go
// Entry point — wires all dependencies and starts the server.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	appcoupon  "github.com/yourorg/ride-admin-service/internal/application/coupon"
	appmember  "github.com/yourorg/ride-admin-service/internal/application/member"
	apppricing "github.com/yourorg/ride-admin-service/internal/application/pricing"
	apppromo   "github.com/yourorg/ride-admin-service/internal/application/promotion"
	appreport  "github.com/yourorg/ride-admin-service/internal/application/report"

	"github.com/yourorg/ride-admin-service/internal/infrastructure/broker"
	"github.com/yourorg/ride-admin-service/internal/infrastructure/cache"
	infragrpc "github.com/yourorg/ride-admin-service/internal/infrastructure/grpc"
	"github.com/yourorg/ride-admin-service/internal/infrastructure/storage"

	"github.com/yourorg/ride-admin-service/internal/interface/http/handler"
	httpserver "github.com/yourorg/ride-admin-service/internal/interface/http"
	"github.com/yourorg/ride-admin-service/internal/interface/http/middleware"
)

func main() {
	// ─── Logger ───────────────────────────────────────────────────────────────

	logCfg := zap.NewProductionConfig()
	logCfg.EncoderConfig.TimeKey = "ts"
	logCfg.EncoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	log, _ := logCfg.Build()
	defer log.Sync()

	log.Info("ride-admin-service starting")

	// ─── Config (load from env / Viper) ──────────────────────────────────────
	// In production: use viper.ReadInConfig() + viper.Unmarshal(&cfg)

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

	// ─── Infrastructure ───────────────────────────────────────────────────────

	// Redis cache
	redisStore, err := cache.NewStore(redisCfg, log)
	if err != nil {
		log.Fatal("failed to connect to redis", zap.Error(err))
	}
	defer redisStore.Close()

	// Kafka publisher
	kafkaPublisher := broker.NewPublisher(broker.PublisherConfig{
		Brokers:      kafkaBrokers,
		MaxRetries:   3,
		RetryBackoff: 500 * time.Millisecond,
		BatchSize:    100,
		BatchTimeout: 10 * time.Millisecond,
		RequiredAcks: -1, // all replicas
	}, log)
	defer kafkaPublisher.Close()

	// gRPC client pool
	grpcPool := infragrpc.NewClientPool(log)
	defer grpcPool.Close()

	// Connect to downstream gRPC services
	serviceEndpoints := []infragrpc.ServiceEndpoint{
		{Name: "coupon-service", Address: getenv("COUPON_SVC_ADDR", "localhost:9001")},
		{Name: "promotion-service", Address: getenv("PROMOTION_SVC_ADDR", "localhost:9002")},
		{Name: "member-service", Address: getenv("MEMBER_SVC_ADDR", "localhost:9003")},
		{Name: "pricing-service", Address: getenv("PRICING_SVC_ADDR", "localhost:9004")},
		{Name: "partner-service", Address: getenv("PARTNER_SVC_ADDR", "localhost:9005")},
	}
	for _, ep := range serviceEndpoints {
		if _, err := grpcPool.Connect(ep); err != nil {
			log.Warn("failed to connect to service — will retry on first call",
				zap.String("service", ep.Name), zap.Error(err))
		}
	}

	// S3 storage
	// awsCfg, _ := awsconfig.LoadDefaultConfig(context.Background())
	// s3Client := s3.NewFromConfig(awsCfg)
	s3Store := storage.NewS3Store(nil /* s3Client */, storage.S3Config{
		Bucket:     getenv("S3_BUCKET", "ride-admin-media"),
		Region:     getenv("AWS_REGION", "ap-southeast-1"),
		CDNBaseURL: getenv("CDN_BASE_URL", ""),
	}, log)

	// Audit logger (wraps publisher)
	auditLogger := &auditLoggerAdapter{publisher: kafkaPublisher, log: log}

	// ─── Application Services ─────────────────────────────────────────────────
	// NOTE: In production, replace nil stubs with actual repository implementations
	// (PostgreSQL via pgx). Each repo implements the port interface defined in
	// the application layer.

	couponRepo := &stubCouponRepo{}      // → replace with postgres.NewCouponRepo(db)
	couponClient := &stubCouponClient{}  // → replace with grpcclients.NewCouponClient(grpcPool)

	couponSvc := appcoupon.NewService(couponRepo, couponClient, kafkaPublisher, auditLogger, log)

	promoRepo := &stubPromoRepo{}
	promoClient := &stubPromoClient{}
	promoSvc := apppromo.NewService(promoRepo, s3Store, promoClient, kafkaPublisher, log)

	userRepo := &stubUserRepo{}
	driverRepo := &stubDriverRepo{}
	memberClient := &stubMemberClient{}
	memberSvc := appmember.NewService(userRepo, driverRepo, memberClient, kafkaPublisher, auditLogger, log)

	pricingRepo := &stubPricingRepo{}
	zoneRepo := &stubZoneRepo{}
	pricingClient := &stubPricingClient{}
	pricingSvc := apppricing.NewService(pricingRepo, zoneRepo, redisStore, kafkaPublisher, pricingClient, log)

	reportDataSrc := &stubReportDataSource{}
	reportSvc := appreport.NewService(&stubReportRepo{}, reportDataSrc, s3Store, log)

	// ─── HTTP Handlers ────────────────────────────────────────────────────────

	couponH := handler.NewCouponHandler(couponSvc, log)
	promoH := handler.NewPromotionHandler(promoSvc, log)
	memberH := handler.NewMemberHandler(memberSvc, log)
	pricingH := handler.NewPricingHandler(pricingSvc, log)
	reportH := handler.NewReportHandler(reportSvc, log)
	notifH := handler.NewNotificationHandler(kafkaPublisher, log)

	adminLoader := &redisAdminLoader{cache: redisStore}

	// ─── HTTP Server ──────────────────────────────────────────────────────────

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
			AdminLoader:         adminLoader,
			RateLimiter:         redisStore,
			Publisher:           kafkaPublisher,
		},
		log,
	)

	// ─── Graceful Shutdown ────────────────────────────────────────────────────

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		if err := httpSrv.Start(); err != nil {
			log.Fatal("HTTP server error", zap.Error(err))
		}
	}()

	log.Info("ride-admin-service ready")
	<-quit
	log.Info("shutting down...")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		log.Error("shutdown error", zap.Error(err))
	}
	log.Info("shutdown complete")
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" { return v }
	return fallback
}

// ─── Stub Adapters (replace with real implementations) ───────────────────────
// These satisfy the port interfaces defined in each application service.
// In production, each stub is replaced by a concrete PostgreSQL/gRPC implementation.

type auditLoggerAdapter struct {
	publisher *broker.Publisher
	log       *zap.Logger
}

func (a *auditLoggerAdapter) Log(ctx context.Context, entry any) error {
	return a.publisher.Publish(ctx, "admin.audit.log", entry)
}

type redisAdminLoader struct{ cache *cache.Store }

func (r *redisAdminLoader) LoadAdmin(ctx context.Context, id interface{ String() string }) (any, error) {
	// In production: check cache first, fall back to DB, re-cache for 5 minutes
	return nil, nil
}

// The following stubs compile but do nothing.
// Replace each with a real implementation in internal/infrastructure/repository/
type (
	stubCouponRepo        struct{}
	stubCouponClient      struct{}
	stubPromoRepo         struct{}
	stubPromoClient       struct{}
	stubUserRepo          struct{}
	stubDriverRepo        struct{}
	stubMemberClient      struct{}
	stubPricingRepo       struct{}
	stubZoneRepo          struct{}
	stubPricingClient     struct{}
	stubReportRepo        struct{}
	stubReportDataSource  struct{}
)
