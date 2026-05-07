// internal/interface/http/server.go
// HTTP server setup — router, middleware stack, route registration.
package http

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/handler"
	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/middleware"
	"github.com/yourorg/ride-admin-service/internal/domain/admin"
	"github.com/yourorg/ride-admin-service/pkg/metrics"
)

// ServerConfig holds HTTP server settings.
type ServerConfig struct {
	Addr            string
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	ShutdownTimeout time.Duration
	JWTSecret       []byte
	JWTIssuer       string
	RateLimit       int // requests per window
	RateLimitWindow time.Duration
}

// Dependencies bundles all handler + middleware dependencies.
type Dependencies struct {
	// Handlers
	AdminHandler        *handler.AdminHandler
	CouponHandler       *handler.CouponHandler
	PromotionHandler    *handler.PromotionHandler
	MemberHandler       *handler.MemberHandler
	PricingHandler      *handler.PricingHandler
	ReportHandler       *handler.ReportHandler
	NotificationHandler *handler.NotificationHandler
	PartnerHandler      *handler.PartnerHandler
	SupportHandler      *handler.SupportHandler
	ControlPlaneHandler *handler.ControlPlaneHandler

	// Middleware
	AdminLoader middleware.AdminLoader
	RateLimiter middleware.RateLimiter
	Publisher   middleware.AuditPublisher
	Metrics     *metrics.BusinessMetrics
}

// Server is the HTTP server.
type Server struct {
	engine *gin.Engine
	srv    *http.Server
	cfg    ServerConfig
	log    *zap.Logger
}

func NewServer(cfg ServerConfig, deps Dependencies, log *zap.Logger) *Server {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()

	// ─── Global Middleware ────────────────────────────────────────────────────

	engine.Use(gin.Recovery())
	engine.Use(middleware.CorrelationID())
	engine.Use(middleware.AuditLog(deps.Publisher, log))
	engine.Use(middleware.ErrorHandler(log))

	// Prometheus metrics
	// engine.Use(ginprometheus.NewPrometheus("gin").Use(engine))

	// ─── Health / Readiness ───────────────────────────────────────────────────

	engine.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "ride-admin-service"})
	})
	engine.GET("/ready", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	engine.GET("/metrics/business", func(c *gin.Context) {
		if deps.Metrics == nil {
			c.JSON(http.StatusOK, gin.H{"status": "metrics_not_configured"})
			return
		}
		c.JSON(http.StatusOK, deps.Metrics.Snapshot())
	})

	// ─── API v1 ───────────────────────────────────────────────────────────────

	authMiddleware := middleware.Auth(middleware.AuthConfig{
		JWTSecret: cfg.JWTSecret,
		JWTIssuer: cfg.JWTIssuer,
	}, log)

	rateLimiter := middleware.RateLimit(deps.RateLimiter, cfg.RateLimit, cfg.RateLimitWindow, log)

	v1 := engine.Group("/api/v1")
	v1.Use(authMiddleware, rateLimiter)

	// Coupon routes — require coupon permissions
	couponGroup := v1.Group("")
	couponGroup.Use(middleware.RequirePermission(admin.PermCouponView, deps.AdminLoader, log))
	deps.CouponHandler.RegisterRoutes(couponGroup)

	// Promotion routes
	promoGroup := v1.Group("")
	promoGroup.Use(middleware.RequirePermission(admin.PermPromoView, deps.AdminLoader, log))
	deps.PromotionHandler.RegisterRoutes(promoGroup)

	// Member routes
	memberGroup := v1.Group("")
	memberGroup.Use(middleware.RequirePermission(admin.PermMemberView, deps.AdminLoader, log))
	deps.MemberHandler.RegisterRoutes(memberGroup)

	// Pricing routes
	pricingGroup := v1.Group("")
	pricingGroup.Use(middleware.RequirePermission(admin.PermPricingView, deps.AdminLoader, log))
	deps.PricingHandler.RegisterRoutes(pricingGroup)

	// Report routes
	reportGroup := v1.Group("")
	reportGroup.Use(middleware.RequirePermission(admin.PermReportView, deps.AdminLoader, log))
	deps.ReportHandler.RegisterRoutes(reportGroup)

	// Notification routes
	notifGroup := v1.Group("")
	notifGroup.Use(middleware.RequirePermission(admin.PermNotifSend, deps.AdminLoader, log))
	deps.NotificationHandler.RegisterRoutes(notifGroup)

	// Control plane routes (super-admin backoffice automation)
	if deps.ControlPlaneHandler != nil {
		controlGroup := v1.Group("")
		controlGroup.Use(middleware.RequirePermission(admin.PermSuperAdmin, deps.AdminLoader, log))
		deps.ControlPlaneHandler.RegisterRoutes(controlGroup)
	}

	srv := &http.Server{
		Addr:         cfg.Addr,
		Handler:      engine,
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
		IdleTimeout:  60 * time.Second,
	}

	return &Server{engine: engine, srv: srv, cfg: cfg, log: log}
}

// Start begins listening for requests.
func (s *Server) Start() error {
	s.log.Info("HTTP server starting", zap.String("addr", s.cfg.Addr))
	if err := s.srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	s.log.Info("HTTP server shutting down")
	return s.srv.Shutdown(ctx)
}
