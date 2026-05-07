package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"analytics/internal/app"
	"analytics/pkg/logger"
)

func main() {
	log := logger.New("analytics-platform")
	slog.SetDefault(log)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	application, err := app.Bootstrap(ctx)
	if err != nil {
		log.Error("bootstrap failed", "err", err)
		os.Exit(1)
	}

	if err := application.Start(ctx); err != nil {
		log.Error("app failed", "err", err)
		os.Exit(1)
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	if err := application.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown failed", "err", err)
	}
}
