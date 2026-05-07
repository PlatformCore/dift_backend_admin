// Package gateway is the heart of the webhook gateway service.
// It wires together:
//
//	HTTP server → middleware → provider.Base → Verifier → Normaliser
//	→ Idempotency check → Dispatcher → NATS JetStream
//	→ Circuit Breaker → DLQ fallback
//
// Observability: Prometheus /metrics + OpenTelemetry OTLP traces.
// Admin plane: separate port with DLQ management + replay API.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"webhook-gateway/internal/adapter/inbound/http/middleware"
	"webhook-gateway/internal/admin"
	"webhook-gateway/internal/circuitbreaker"
	"webhook-gateway/internal/config"
	"webhook-gateway/internal/dispatcher"
	"webhook-gateway/internal/dlq"
	"webhook-gateway/internal/health"
	"webhook-gateway/internal/idempotency"
	"webhook-gateway/internal/metrics"
	"webhook-gateway/internal/provider"
	"webhook-gateway/internal/publisher"
	"webhook-gateway/internal/tracing"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/redis/go-redis/v9"
)

// Gateway is the top-level orchestrator.
type Gateway struct {
	cfg        *config.Config
	log        *slog.Logger
	server     *http.Server
	adminSrv   *admin.Server
	pub        publisher.Publisher
	idem       *idempotency.Store
	tracingPrv *tracing.Provider
}

func New(cfg *config.Config, log *slog.Logger) (*Gateway, error) {
	// ── OpenTelemetry Tracing ───────────────────────────────────────────────
	tp, err := tracing.Init(context.Background(), cfg.Tracing.OTLPEndpoint, log)
	if err != nil {
		return nil, fmt.Errorf("tracing: %w", err)
	}

	// ── Publisher (NATS JetStream + Circuit Breaker) ────────────────────────
	natsPub, err := publisher.NewNATS(cfg.NATS, log)
	if err != nil {
		return nil, fmt.Errorf("publisher: %w", err)
	}
	pub := circuitbreaker.Wrap(natsPub, circuitbreaker.DefaultConfig(), log)

	// ── Redis (idempotency + DLQ) ───────────────────────────────────────────
	var idemStore *idempotency.Store
	var dlqQueue *dlq.Queue

	if cfg.Redis.Addr != "" {
		idemStore, err = idempotency.New(
			cfg.Redis.Addr, cfg.Redis.Password, cfg.Redis.DB,
			cfg.Redis.IdempotencyWindow, log,
		)
		if err != nil {
			log.Warn("idempotency store unavailable, skipping dedup", "error", err)
		}

		rdb := redis.NewClient(&redis.Options{
			Addr:     cfg.Redis.Addr,
			Password: cfg.Redis.Password,
			DB:       cfg.Redis.DB,
		})
		dlqQueue = dlq.New(rdb, log)
	}

	// ── Dispatcher ──────────────────────────────────────────────────────────
	disp := dispatcher.New(pub, log)
	if dlqQueue != nil {
		disp = disp.WithDLQ(dlqQueue)
	}

	// ── Providers ───────────────────────────────────────────────────────────
	providers, err := buildProviders(cfg, disp, log)
	if err != nil {
		return nil, fmt.Errorf("providers: %w", err)
	}

	// ── Main HTTP Router ────────────────────────────────────────────────────
	r := chi.NewRouter()
	r.Use(chimiddleware.RealIP)
	r.Use(chimiddleware.RequestID)
	r.Use(middleware.StructuredLogger(log))
	r.Use(middleware.Recoverer(log))
	r.Use(middleware.RateLimit(cfg.RateLimit))
	r.Use(middleware.MetricsMiddleware())
	r.Use(middleware.TracingMiddleware())
	r.Use(chimiddleware.Timeout(30 * time.Second))

	r.Get("/healthz", health.LiveHandler())
	r.Get("/readyz", health.ReadyHandler(pub))
	r.Handle("/metrics", metrics.Handler())

	for _, p := range providers {
		r.Mount(p.Path(), p.Handler())
		log.Info("provider mounted", "path", p.Path(), "name", p.Name())
	}

	srv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// ── Admin Server (separate port) ────────────────────────────────────────
	var adminServer *admin.Server
	if cfg.Server.AdminAddr != "" && dlqQueue != nil {
		adminServer = admin.New(cfg.Server.AdminAddr, dlqQueue, disp, log)
	}

	return &Gateway{
		cfg:        cfg,
		log:        log,
		server:     srv,
		adminSrv:   adminServer,
		pub:        pub,
		idem:       idemStore,
		tracingPrv: tp,
	}, nil
}

// Start runs the HTTP server(s) and blocks until ctx is cancelled.
func (g *Gateway) Start(ctx context.Context) error {
	errCh := make(chan error, 2)

	go func() {
		g.log.Info("gateway starting", "addr", g.server.Addr)
		if err := g.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	if g.adminSrv != nil {
		go func() {
			if err := g.adminSrv.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				g.log.Error("admin server error", "error", err)
			}
		}()
	}

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		return g.shutdown()
	}
}

func (g *Gateway) shutdown() error {
	g.log.Info("gateway shutting down…")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := g.server.Shutdown(ctx); err != nil {
		g.log.Error("http shutdown error", "error", err)
	}
	if g.adminSrv != nil {
		if err := g.adminSrv.Shutdown(ctx); err != nil {
			g.log.Error("admin shutdown error", "error", err)
		}
	}
	if err := g.pub.Close(); err != nil {
		g.log.Error("publisher close error", "error", err)
	}
	if g.idem != nil {
		if err := g.idem.Close(); err != nil {
			g.log.Error("idempotency store close error", "error", err)
		}
	}
	if err := g.tracingPrv.Shutdown(ctx); err != nil {
		g.log.Error("tracing shutdown error", "error", err)
	}

	g.log.Info("gateway stopped cleanly")
	return nil
}

func buildProviders(
	cfg *config.Config,
	disp *dispatcher.Dispatcher,
	log *slog.Logger,
) ([]provider.Provider, error) {
	var providers []provider.Provider

	if cfg.Providers.Cloudflare.Enabled {
		p, err := provider.NewCloudflare(cfg.Providers.Cloudflare, disp, log)
		if err != nil {
			return nil, fmt.Errorf("cloudflare: %w", err)
		}
		providers = append(providers, p)
	}
	if cfg.Providers.Payment.Enabled {
		p, err := provider.NewPayment(cfg.Providers.Payment, disp, log)
		if err != nil {
			return nil, fmt.Errorf("payment: %w", err)
		}
		providers = append(providers, p)
	}
	if cfg.Providers.Stripe.Enabled {
		p, err := provider.NewStripe(cfg.Providers.Stripe, disp, log)
		if err != nil {
			return nil, fmt.Errorf("stripe: %w", err)
		}
		providers = append(providers, p)
	}
	if cfg.Providers.Omise.Enabled {
		p, err := provider.NewOmise(cfg.Providers.Omise, disp, log)
		if err != nil {
			return nil, fmt.Errorf("omise: %w", err)
		}
		providers = append(providers, p)
	}
	if cfg.Providers.LINE.Enabled {
		p, err := provider.NewLINE(cfg.Providers.LINE, disp, log)
		if err != nil {
			return nil, fmt.Errorf("line: %w", err)
		}
		providers = append(providers, p)
	}
	if cfg.Providers.GitHub.Enabled {
		p, err := provider.NewGitHub(cfg.Providers.GitHub, disp, log)
		if err != nil {
			return nil, fmt.Errorf("github: %w", err)
		}
		providers = append(providers, p)
	}

	if len(providers) == 0 {
		return nil, errors.New("no providers enabled")
	}
	return providers, nil
}
