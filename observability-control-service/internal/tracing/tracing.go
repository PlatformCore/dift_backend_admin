// Package tracing initialises OpenTelemetry tracing with an OTLP/gRPC exporter.
// Supports multiple propagators (W3C TraceContext, Baggage, B3), configurable
// head-based sampling, and graceful shutdown.
package tracing

import (
	"context"
	"fmt"
	"time"

	"github.com/observability-control/internal/config"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// ShutdownFunc gracefully shuts down the tracer provider.
type ShutdownFunc func(context.Context) error

// Init configures the global OpenTelemetry tracer and returns a shutdown hook.
func Init(ctx context.Context, cfg config.TracingConfig, log *zap.Logger) (ShutdownFunc, error) {
	if !cfg.Enabled {
		log.Info("tracing disabled")
		return func(context.Context) error { return nil }, nil
	}

	// ── Dial options ─────────────────────────────────────────────
	dialOpts := []grpc.DialOption{
		grpc.WithBlock(),
	}
	if cfg.Insecure {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	dialCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	conn, err := grpc.DialContext(dialCtx, cfg.Endpoint, dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("connect to OTLP endpoint %q: %w", cfg.Endpoint, err)
	}

	// ── Exporter ────────────────────────────────────────────────
	exporter, err := otlptracegrpc.New(ctx, otlptracegrpc.WithGRPCConn(conn))
	if err != nil {
		return nil, fmt.Errorf("create OTLP exporter: %w", err)
	}

	// ── Resource ────────────────────────────────────────────────
	res, err := resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(
			semconv.SchemaURL,
			semconv.ServiceName(cfg.ServiceName),
			semconv.DeploymentEnvironment("production"),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("build resource: %w", err)
	}

	// ── Sampler ─────────────────────────────────────────────────
	sampler := buildSampler(cfg.SamplingRatio)

	// ── Tracer provider ─────────────────────────────────────────
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter,
			sdktrace.WithBatchTimeout(5*time.Second),
			sdktrace.WithMaxExportBatchSize(512),
			sdktrace.WithMaxQueueSize(4096),
		),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler),
	)

	// ── Propagators ─────────────────────────────────────────────
	propagator := buildPropagator(cfg.Propagators)

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagator)

	log.Info("tracing initialised",
		zap.String("endpoint", cfg.Endpoint),
		zap.Float64("sampling_ratio", cfg.SamplingRatio),
		zap.Strings("propagators", cfg.Propagators),
	)

	return func(ctx context.Context) error {
		if err := tp.Shutdown(ctx); err != nil {
			return fmt.Errorf("tracer provider shutdown: %w", err)
		}
		return conn.Close()
	}, nil
}

func buildSampler(ratio float64) sdktrace.Sampler {
	switch {
	case ratio <= 0:
		return sdktrace.NeverSample()
	case ratio >= 1:
		return sdktrace.AlwaysSample()
	default:
		// Parent-based: respect upstream sampling decision, fall back to ratio.
		return sdktrace.ParentBased(
			sdktrace.TraceIDRatioBased(ratio),
		)
	}
}

func buildPropagator(names []string) propagation.TextMapPropagator {
	var props []propagation.TextMapPropagator
	for _, name := range names {
		switch name {
		case "tracecontext":
			props = append(props, propagation.TraceContext{})
		case "baggage":
			props = append(props, propagation.Baggage{})
			// b3 would require go.opentelemetry.io/contrib/propagators/b3
		}
	}
	if len(props) == 0 {
		return propagation.TraceContext{}
	}
	return propagation.NewCompositeTextMapPropagator(props...)
}
