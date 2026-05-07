// Package logger provides a pre-configured slog.Logger.
package logger

import (
	"log/slog"
	"os"
)

// New returns a JSON structured logger writing to stdout.
// Set LOG_LEVEL=debug for verbose output.
func New() *slog.Logger {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}

	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level:     level,
		AddSource: level == slog.LevelDebug,
	})

	return slog.New(h).With("service", "webhook-gateway")
}
