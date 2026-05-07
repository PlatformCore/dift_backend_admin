// Package telemetry wires OpenTelemetry tracing and propagation.
package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/yourorg/storage-media-service/internal/config"
)

var tracer trace.Tracer

// Init sets up the global OpenTelemetry trace provider.
// Call Shutdown on the returned function during graceful shutdown.
func Init(cfg config.TelemetryConfig, serviceName, version string) (func(context.Context) error, error) {
	if !cfg.Enabled {
		// No-op provider
		otel.SetTracerProvider(trace.NewNoopTracerProvider())
		tracer = otel.Tracer(serviceName)
		return func(_ context.Context) error { return nil }, nil
	}

	// OTLP HTTP exporter (works with Jaeger, Tempo, Honeycomb, etc.)
	exporter, err := otlptracehttp.New(context.Background(),
		otlptracehttp.WithEndpoint(cfg.OTLPEndpoint),
		otlptracehttp.WithInsecure(),
	)
	if err != nil {
		return nil, fmt.Errorf("telemetry: create exporter: %w", err)
	}

	res, err := resource.New(context.Background(),
		resource.WithAttributes(
			semconv.ServiceName(serviceName),
			semconv.ServiceVersion(version),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("telemetry: create resource: %w", err)
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(resolveSampler(cfg)),
	)

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	tracer = otel.Tracer(serviceName)

	return tp.Shutdown, nil
}

// Tracer returns the global service tracer.
func Tracer() trace.Tracer {
	if tracer == nil {
		return otel.Tracer("storage-media-service")
	}
	return tracer
}

// Start is a convenience wrapper for beginning a span.
func Start(ctx context.Context, spanName string) (context.Context, trace.Span) {
	return Tracer().Start(ctx, spanName)
}

func resolveSampler(cfg config.TelemetryConfig) sdktrace.Sampler {
	switch cfg.SampleRate {
	case 0:
		return sdktrace.NeverSample()
	case 1:
		return sdktrace.AlwaysSample()
	default:
		return sdktrace.TraceIDRatioBased(cfg.SampleRate)
	}
}
