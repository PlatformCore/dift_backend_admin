package logger

import (
	"log/slog"
	"os"
)

func New(service string) *slog.Logger {
	if service == "" {
		service = "analytics-platform"
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})).With("service", service)
}
