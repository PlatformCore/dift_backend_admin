package app

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"webhook-gateway/internal/config"
	"webhook-gateway/internal/gateway"
	"webhook-gateway/internal/logger"
)

func Run() {
	log := logger.New()

	cfg, err := config.Load()
	if err != nil {
		log.Fatal("failed to load config", "error", err)
	}

	gw, err := gateway.New(cfg, log)
	if err != nil {
		log.Fatal("failed to create gateway", "error", err)
	}

	ctx, cancel := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM, syscall.SIGHUP,
	)
	defer cancel()

	if err := gw.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "gateway error: %v\n", err)
		os.Exit(1)
	}
}
