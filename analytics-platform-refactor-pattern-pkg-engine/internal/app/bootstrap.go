package app

import (
	"context"
	"log/slog"

	"analytics/internal/analytics"
	"analytics/internal/ingestion"
	"analytics/pkg/logger"
)

func Bootstrap(ctx context.Context) (*App, error) {
	_ = ctx
	cfg := LoadConfig()
	log := logger.New("analytics-platform")
	slog.SetDefault(log)

	pipeline := wirePipeline(cfg)
	engine := wireEngine()
	pipeline.RegisterHandler(engine.EventHandler)

	publicHandler := wirePublicHTTP(pipeline)
	adminHandler := wireAdminHTTP(engine, pipeline, cfg)

	return &App{
		Pipeline:     pipeline,
		Engine:       engine,
		publicServer: wireHTTPServer(cfg.ListenAddr, publicHandler, false),
		adminServer:  wireHTTPServer(cfg.AdminAddr, adminHandler, true),
		log:          log,
	}, nil
}

func wirePipeline(cfg Config) *ingestion.Pipeline { return ingestion.NewPipeline(cfg.Workers) }
func wireEngine() *analytics.EngineObservability  { return analytics.NewEngineObservability() }
