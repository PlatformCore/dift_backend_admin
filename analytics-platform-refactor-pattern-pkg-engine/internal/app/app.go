package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"analytics/internal/analytics"
	"analytics/internal/ingestion"
)

type App struct {
	Pipeline *ingestion.Pipeline
	Engine   *analytics.EngineObservability

	publicServer *http.Server
	adminServer  *http.Server
	log          *slog.Logger
	cancel       context.CancelFunc
}

func (a *App) Start(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	a.Pipeline.Start(runCtx)

	go a.logIngestionErrors(runCtx)
	go serve(a.log, "public API", a.publicServer)
	go serve(a.log, "admin API", a.adminServer)

	<-ctx.Done()
	return nil
}

func (a *App) Shutdown(ctx context.Context) error {
	if a.cancel != nil {
		a.cancel()
	}
	if a.Engine != nil {
		a.Engine.Stop()
	}
	var err error
	if a.publicServer != nil {
		err = errors.Join(err, a.publicServer.Shutdown(ctx))
	}
	if a.adminServer != nil {
		err = errors.Join(err, a.adminServer.Shutdown(ctx))
	}
	return err
}

func serve(log *slog.Logger, name string, srv *http.Server) {
	if srv == nil {
		return
	}
	log.Info(name+" started", "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error(name+" server error", "err", err)
	}
}

func (a *App) logIngestionErrors(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ie, ok := <-a.Pipeline.Errors():
			if !ok {
				return
			}
			a.log.Error("ingestion error", "event_id", ie.EventID, "err", ie.Err)
		}
	}
}

var defaultTimeouts = struct{ Read, Write time.Duration }{10 * time.Second, 60 * time.Second}
