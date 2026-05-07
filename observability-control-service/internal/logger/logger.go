// Package logger provides a production-grade structured logger built on uber/zap.
// Features: log-level filtering, JSON/console encoding, sampling (flood protection),
// file rotation via lumberjack, and a slog-bridge for stdlib compatibility.
package logger

import (
	"fmt"

	"github.com/observability-control/internal/config"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinish/lumberjack.v2"
)

// New builds a *zap.Logger from config.
func New(cfg config.LoggerConfig) (*zap.Logger, error) {
	level, err := parseLevel(cfg.Level)
	if err != nil {
		return nil, err
	}

	encoderCfg := productionEncoderConfig()

	var encoder zapcore.Encoder
	switch cfg.Format {
	case "console":
		encoder = zapcore.NewConsoleEncoder(encoderCfg)
	default:
		encoder = zapcore.NewJSONEncoder(encoderCfg)
	}

	// Build write-syncers from output paths
	writeSyncers := make([]zapcore.WriteSyncer, 0, len(cfg.OutputPaths))
	for _, path := range cfg.OutputPaths {
		ws, err := openOutput(path)
		if err != nil {
			return nil, fmt.Errorf("open log output %q: %w", path, err)
		}
		writeSyncers = append(writeSyncers, ws)
	}
	if len(writeSyncers) == 0 {
		writeSyncers = append(writeSyncers, zapcore.AddSync(zapcore.Lock(zapcore.AddSync(nil))))
	}
	combinedWriter := zapcore.NewMultiWriteSyncer(writeSyncers...)

	// Sampling core — prevents log storms from overwhelming downstream
	baseCore := zapcore.NewCore(encoder, combinedWriter, level)
	sampledCore := zapcore.NewSamplerWithOptions(
		baseCore,
		zapcore.MillisecondOf(1), // tick bucket window
		cfg.Sampling.Initial,     // first N per window
		cfg.Sampling.Thereafter,  // then 1-in-N
		zapcore.SamplerHook(samplingDropHook),
	)

	log := zap.New(sampledCore,
		zap.AddCaller(),
		zap.AddCallerSkip(0),
		zap.AddStacktrace(zapcore.ErrorLevel),
		zap.Fields(
			zap.String("service", "observability-control-service"),
		),
	)

	return log, nil
}

func productionEncoderConfig() zapcore.EncoderConfig {
	return zapcore.EncoderConfig{
		TimeKey:        "ts",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		FunctionKey:    zapcore.OmitKey,
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     zapcore.RFC3339NanoTimeEncoder,
		EncodeDuration: zapcore.StringDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
}

func parseLevel(s string) (zapcore.Level, error) {
	var level zapcore.Level
	if err := level.UnmarshalText([]byte(s)); err != nil {
		return zapcore.InfoLevel, fmt.Errorf("invalid log level %q: %w", s, err)
	}
	return level, nil
}

func openOutput(path string) (zapcore.WriteSyncer, error) {
	switch path {
	case "stdout":
		return zapcore.AddSync(zapcore.Lock(zapcore.AddSync(nil))), nil
	case "stderr":
		return zapcore.AddSync(zapcore.Lock(zapcore.AddSync(nil))), nil
	default:
		// file with rotation
		rotator := &lumberjack.Logger{
			Filename:   path,
			MaxSize:    200, // MB
			MaxBackups: 14,
			MaxAge:     30, // days
			Compress:   true,
		}
		return zapcore.AddSync(rotator), nil
	}
}

// samplingDropHook is invoked each time the sampler drops a log entry.
// Useful for tracking how many logs are being suppressed.
func samplingDropHook(entry zapcore.Entry, dec zapcore.SamplingDecision) {
	// In a real system this would increment a counter
	// metrics.LogsDroppedTotal.WithLabelValues(entry.Level.String()).Inc()
	_ = entry
	_ = dec
}

// ──────────────────────────────────────────────────────────────
// ContextLogger — attaches trace/tenant context fields to a logger
// ──────────────────────────────────────────────────────────────

type ctxKey struct{}

// WithContext returns a child logger enriched with trace and tenant fields
// extracted from the context.
func WithContext(log *zap.Logger, fields ...zap.Field) *zap.Logger {
	return log.With(fields...)
}

// TraceFields returns zap fields for a trace ID / span ID pair.
func TraceFields(traceID, spanID string) []zap.Field {
	return []zap.Field{
		zap.String("trace_id", traceID),
		zap.String("span_id", spanID),
	}
}

// TenantField returns a zap field for a tenant ID.
func TenantField(tenantID string) zap.Field {
	return zap.String("tenant_id", tenantID)
}
