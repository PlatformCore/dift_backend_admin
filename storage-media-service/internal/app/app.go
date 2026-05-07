package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/yourorg/storage-media-service/internal/adapter/inbound/http/middleware"
	"github.com/yourorg/storage-media-service/internal/adapter/outbound/repository"
	"github.com/yourorg/storage-media-service/internal/circuitbreaker"
	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/health"
	"github.com/yourorg/storage-media-service/internal/metrics"
	"github.com/yourorg/storage-media-service/internal/queue"
	"github.com/yourorg/storage-media-service/internal/retry"
	"github.com/yourorg/storage-media-service/internal/storage"
	"github.com/yourorg/storage-media-service/internal/telemetry"
	"github.com/yourorg/storage-media-service/internal/upload"
	"github.com/yourorg/storage-media-service/pkg/logger"
)

var version = "dev"

func Run() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(1)
	}

	log := logger.New(cfg.Log.Level, cfg.Log.Format)
	log.Info().
		Str("env", cfg.Env).
		Str("version", version).
		Str("storage_provider", cfg.Storage.Provider).
		Msg("starting storage-media-service")

	shutdownTracing, err := telemetry.Init(cfg.Telemetry, "storage-media-service", version)
	if err != nil {
		log.Warn().Err(err).Msg("telemetry init failed — continuing without tracing")
	}

	rawAdapter, err := storage.NewAdapter(cfg.Storage)
	if err != nil {
		log.Fatal().Err(err).Msg("storage adapter init failed")
	}

	retryCfg := retry.Config{
		MaxAttempts:     cfg.Retry.MaxAttempts,
		InitialInterval: cfg.Retry.InitialInterval,
		MaxInterval:     cfg.Retry.MaxInterval,
		Multiplier:      cfg.Retry.Multiplier,
		JitterFraction:  0.3,
	}
	var storageAdapter storage.Adapter = retry.WrapAdapter(rawAdapter, retryCfg)

	if cfg.Breaker.Enabled {
		breakerCfg := circuitbreaker.Config{
			FailureThreshold:         cfg.Breaker.FailureThreshold,
			OpenTimeout:              cfg.Breaker.OpenTimeout,
			HalfOpenSuccessThreshold: cfg.Breaker.HalfOpenSuccessThreshold,
		}
		storageAdapter = circuitbreaker.WrapAdapter(storageAdapter, breakerCfg)
		log.Info().Msg("circuit breaker enabled")
	}

	jobQueue, err := queue.NewRedisQueue(cfg.Redis, log)
	if err != nil {
		log.Fatal().Err(err).Msg("queue init failed")
	}
	defer jobQueue.Close()

	mediaRepo := repository.NewInMemoryMediaRepository()
	uploadRepo := repository.NewInMemoryUploadRepository()
	metricsCollector := metrics.New()

	healthRegistry := health.NewRegistry(version, log)
	healthRegistry.RegisterStorage(rawAdapter)
	healthRegistry.RegisterRedis(func(ctx context.Context) error {
		return jobQueue.Ping(ctx)
	})

	engine := upload.NewEngine(upload.EngineConfig{
		Storage:    storageAdapter,
		Queue:      jobQueue,
		Metrics:    metricsCollector,
		Config:     cfg,
		Log:        log,
		MediaRepo:  mediaRepo,
		UploadRepo: uploadRepo,
	})

	workerCtx, workerCancel := context.WithCancel(context.Background())
	go engine.StartWorkers(workerCtx, cfg.Worker.Concurrency)

	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-workerCtx.Done():
				return
			case <-ticker.C:
				n, _ := uploadRepo.PurgeStaleSessions(workerCtx, 24*time.Hour)
				if n > 0 {
					log.Info().Int("purged", n).Msg("stale upload sessions purged")
				}
			}
		}
	}()

	r := chi.NewRouter()
	r.Use(chimw.RequestID)
	r.Use(chimw.RealIP)
	r.Use(middleware.RequestLogger(log))
	r.Use(middleware.Recover(log))
	r.Use(middleware.CORS(cfg.CORS))
	r.Use(middleware.RateLimit(cfg.RateLimit))

	engine.RegisterRoutes(r)
	metricsCollector.RegisterRoutes(r)

	r.Get("/healthz", health.LivenessHandler())
	r.Get("/readyz", healthRegistry.ReadinessHandler())
	r.Get("/health/deep", healthRegistry.DeepCheckHandler())

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.Server.Port),
		Handler:      r,
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
		IdleTimeout:  cfg.Server.IdleTimeout,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Info().Int("port", cfg.Server.Port).Msg("listening")
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			serverErr <- err
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-serverErr:
		log.Error().Err(err).Msg("server error")
	case sig := <-quit:
		log.Info().Str("signal", sig.String()).Msg("shutting down")
	}

	workerCancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()
	_ = srv.Shutdown(shutdownCtx)
	if shutdownTracing != nil {
		_ = shutdownTracing(shutdownCtx)
	}
	log.Info().Msg("stopped")
}
