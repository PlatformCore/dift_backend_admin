package app

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormLogger "gorm.io/gorm/logger"

	"github.com/org/cloudflare-control-service/config"
	cfc "github.com/org/cloudflare-control-service/integration/cloudflare"
	"github.com/org/cloudflare-control-service/internal/adapter/inbound/http"
	"github.com/org/cloudflare-control-service/internal/adapter/outbound/repository"
	"github.com/org/cloudflare-control-service/internal/models"
	"github.com/org/cloudflare-control-service/internal/service"
	"github.com/org/cloudflare-control-service/pkg/logger"
)

var (
	cfgFile = flag.String("config", "", "path to config file")
	version = "dev"
)

func Run() {
	flag.Parse()

	// ── Config ─────────────────────────────────────────────────────────────────
	cfg, err := config.Load(*cfgFile)
	must(err, "load config")

	// ── Logger ─────────────────────────────────────────────────────────────────
	pretty := cfg.Server.Mode != "release"
	logger.Init("info", pretty)
	log.Info().Str("version", version).Msg("cloudflare-control-service starting")

	// ── Database ───────────────────────────────────────────────────────────────
	db, err := gorm.Open(postgres.Open(cfg.Database.DSN), &gorm.Config{
		Logger: gormLogger.Default.LogMode(gormLogger.Silent),
	})
	must(err, "open database")

	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(cfg.Database.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.Database.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.Database.ConnMaxLifetime)

	// Auto-migrate models
	must(db.AutoMigrate(
		&models.DNSRecord{},
		&models.CacheRule{},
		&models.WAFRule{},
		&models.RateLimitRule{},
		&models.Worker{},
		&models.WorkerRoute{},
		&models.PagesProject{},
		&models.PagesDeployment{},
		&models.R2Bucket{},
		&models.Tunnel{},
		&models.AccessApplication{},
		&models.AccessPolicy{},
		&models.AuditLog{},
		&models.SSLCertificate{},
		&models.PurgeRequest{},
	), "auto migrate")

	log.Info().Msg("database connected and migrated")

	// ── Redis ──────────────────────────────────────────────────────────────────
	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.Redis.Addr,
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
		PoolSize: cfg.Redis.PoolSize,
	})

	ctx := context.Background()
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Warn().Err(err).Msg("redis not available, cache disabled")
	} else {
		log.Info().Msg("redis connected")
	}

	// ── Cloudflare Client ──────────────────────────────────────────────────────
	cfClient, err := cfc.NewClient(&cfg.Cloudflare)
	must(err, "init cloudflare client")
	log.Info().Msg("cloudflare client initialized")

	// ── Repositories ──────────────────────────────────────────────────────────
	cache := repository.NewRedisCache(rdb, cfg.Redis.CacheTTL)
	dnsRepo := repository.NewDNSRepository()

	// ── Services ───────────────────────────────────────────────────────────────
	auditSvc := service.NewAuditService(db, cfg.Audit.AsyncWrite, cfg.Audit.Enabled)
	dnsSvc := service.NewDNSService(cfClient, dnsRepo, cache, auditSvc)
	cacheSvc := service.NewCacheService(cfClient, auditSvc, cache)
	wafSvc := service.NewWAFService(cfClient, auditSvc)
	rlSvc := service.NewRateLimitService(cfClient, auditSvc)
	workersSvc := service.NewWorkersService(cfClient, auditSvc)
	pagesSvc := service.NewPagesService(cfClient, auditSvc)
	r2Svc := service.NewR2Service(cfClient, auditSvc)
	tunnelSvc := service.NewTunnelService(cfClient, auditSvc)

	// ── Handlers ───────────────────────────────────────────────────────────────
	svcs := &api.Services{
		DNS:       api.NewDNSHandler(dnsSvc),
		Cache:     api.NewCacheHandler(cacheSvc),
		WAF:       api.NewWAFHandler(wafSvc),
		RateLimit: api.NewRateLimitHandler(rlSvc),
		Workers:   api.NewWorkersHandler(workersSvc),
		Pages:     api.NewPagesHandler(pagesSvc),
		R2:        api.NewR2Handler(r2Svc),
		Tunnel:    api.NewTunnelHandler(tunnelSvc),
		Audit:     api.NewAuditHandler(auditSvc),
	}

	// ── Router ─────────────────────────────────────────────────────────────────
	router := api.NewRouter(cfg, rdb, svcs)

	// ── HTTP Server ────────────────────────────────────────────────────────────
	srv := &http.Server{
		Addr:         fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port),
		Handler:      router,
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
		IdleTimeout:  120 * time.Second,
	}

	// Start server in goroutine
	go func() {
		log.Info().Str("addr", srv.Addr).Msg("server listening")
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal().Err(err).Msg("server failed")
		}
	}()

	// ── Audit Purge Job ────────────────────────────────────────────────────────
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			n, err := auditSvc.Purge(context.Background(), cfg.Audit.RetainDays)
			if err != nil {
				log.Error().Err(err).Msg("audit purge failed")
			} else {
				log.Info().Int64("deleted", n).Msg("audit logs purged")
			}
		}
	}()

	// ── Graceful Shutdown ──────────────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Info().Msg("shutting down...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error().Err(err).Msg("server shutdown error")
	}

	rdb.Close()
	sqlDB.Close()

	log.Info().Msg("server stopped")
}

func must(err error, msg string) {
	if err != nil {
		log.Fatal().Err(err).Msg(msg)
		os.Exit(1)
	}
}
