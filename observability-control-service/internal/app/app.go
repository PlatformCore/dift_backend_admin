package app

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/observability-control/internal/adapter/inbound/http/router"
	"github.com/observability-control/internal/alert"
	"github.com/observability-control/internal/collector"
	"github.com/observability-control/internal/config"
	"github.com/observability-control/internal/logger"
	"github.com/observability-control/internal/metrics"
	"github.com/observability-control/internal/tracing"
	"go.uber.org/zap"
)

const banner = `
╔═══════════════════════════════════════════════════════════╗
║   ██████╗  ██████╗███████╗    ██████╗ ██████╗ ███████╗   ║
║  ██╔═══██╗██╔════╝██╔════╝   ██╔════╝██╔════╝ ██╔════╝   ║
║  ██║   ██║██║     ███████╗   ██║     ███████╗ ███████╗   ║
║  ██║   ██║██║          ██║   ██║     ██╔════╝ ╚════██║   ║
║  ╚██████╔╝╚██████╗███████║   ╚██████╗███████╗ ███████║   ║
║   ╚═════╝  ╚═════╝╚══════╝    ╚═════╝╚══════╝ ╚══════╝   ║
║                                                           ║
║         Observability Control Service  v1.0.0             ║
║         Enterprise-Grade · Multi-Tenant · HA              ║
╚═══════════════════════════════════════════════════════════╝
`

func Run() {
	fmt.Print(banner)

	// ─── Bootstrap config ───────────────────────────────────────
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: config load: %v\n", err)
		os.Exit(1)
	}

	// ─── Structured logger (zap) ────────────────────────────────
	log, err := logger.New(cfg.Logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: logger init: %v\n", err)
		os.Exit(1)
	}
	defer log.Sync()

	log.Info("starting observability-control-service",
		zap.String("env", cfg.Env),
		zap.String("version", cfg.Version),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// ─── Tracing (OTLP → Jaeger / Tempo) ───────────────────────
	tracerShutdown, err := tracing.Init(ctx, cfg.Tracing, log)
	if err != nil {
		log.Fatal("tracing init failed", zap.Error(err))
	}
	defer tracerShutdown(ctx)

	// ─── Metrics (Prometheus + push-gateway) ───────────────────
	metricsRegistry := metrics.NewRegistry(cfg.Metrics, log)

	// ─── Collector pipeline (logs/metrics/traces ingestion) ────
	collectorSvc, err := collector.New(cfg.Collector, metricsRegistry, log)
	if err != nil {
		log.Fatal("collector init failed", zap.Error(err))
	}

	// ─── Alerting engine ────────────────────────────────────────
	alertEngine, err := alert.NewEngine(cfg.Alert, log)
	if err != nil {
		log.Fatal("alert engine init failed", zap.Error(err))
	}

	// ─── HTTP / gRPC router ─────────────────────────────────────
	srv, err := router.New(router.Options{
		Config:    cfg,
		Log:       log,
		Metrics:   metricsRegistry,
		Collector: collectorSvc,
		Alert:     alertEngine,
	})
	if err != nil {
		log.Fatal("router init failed", zap.Error(err))
	}

	// ─── Start all subsystems ───────────────────────────────────
	go func() {
		if err := collectorSvc.Run(ctx); err != nil {
			log.Error("collector stopped", zap.Error(err))
			cancel()
		}
	}()

	go func() {
		if err := alertEngine.Run(ctx); err != nil {
			log.Error("alert engine stopped", zap.Error(err))
			cancel()
		}
	}()

	go func() {
		log.Info("HTTP server listening", zap.String("addr", cfg.Server.Addr))
		if err := srv.ListenAndServe(); err != nil {
			log.Error("HTTP server stopped", zap.Error(err))
			cancel()
		}
	}()

	// ─── Graceful shutdown ──────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-quit:
		log.Info("received signal", zap.String("signal", sig.String()))
	case <-ctx.Done():
		log.Info("context cancelled")
	}

	log.Info("shutting down gracefully…")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("HTTP server shutdown error", zap.Error(err))
	}

	cancel()
	log.Info("shutdown complete")
}
