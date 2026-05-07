package logger

import (
	_ "github.com/PlatformCore/libpackage/observability/logging"
	"log/slog"
	"os"
)

func New(service string) *slog.Logger {
	if service == "" {
		service = "webhook-service"
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", service)
}
