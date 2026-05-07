// Package dispatcher routes a verified WebhookEvent to the correct NATS subjects
// and enriches it with metadata before publishing.
// This version adds: OpenTelemetry spans, Prometheus metrics, DLQ fallback.
package dispatcher

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"webhook-gateway/internal/dlq"
	"webhook-gateway/internal/event"
	"webhook-gateway/internal/metrics"
	"webhook-gateway/internal/publisher"
	"webhook-gateway/internal/tracing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

const subjectPrefix = "webhooks"

// Dispatcher takes a verified event and fans it out to NATS.
type Dispatcher struct {
	pub publisher.Publisher
	dlq *dlq.Queue // may be nil if DLQ not configured
	log *slog.Logger
}

func New(pub publisher.Publisher, log *slog.Logger) *Dispatcher {
	return &Dispatcher{pub: pub, log: log}
}

// WithDLQ enables dead letter queue fallback for publish failures.
func (d *Dispatcher) WithDLQ(q *dlq.Queue) *Dispatcher {
	d.dlq = q
	return d
}

// Dispatch publishes the event to three subjects simultaneously.
// On any publish failure the event is parked in the DLQ (if configured).
func (d *Dispatcher) Dispatch(ctx context.Context, evt event.WebhookEvent) error {
	tracer := tracing.Tracer("dispatcher")
	ctx, span := tracer.Start(ctx, "dispatcher.Dispatch")
	defer span.End()

	span.SetAttributes(
		attribute.String("webhook.source", evt.Source),
		attribute.String("webhook.type", evt.Type),
		attribute.String("webhook.id", evt.ID),
	)

	evt.ReceivedAt = time.Now().UTC()

	payload, err := json.Marshal(evt)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "marshal failed")
		return fmt.Errorf("marshal event: %w", err)
	}

	subjects := []string{
		fmt.Sprintf("%s.%s.%s", subjectPrefix, evt.Source, evt.Type),
		fmt.Sprintf("%s.%s.all", subjectPrefix, evt.Source),
		fmt.Sprintf("%s.all", subjectPrefix),
	}

	var lastErr error
	for _, subject := range subjects {
		start := time.Now()
		pubErr := d.pub.Publish(ctx, subject, payload, evt.Headers())
		elapsed := time.Since(start)

		metrics.ObserveDispatch(evt.Source, evt.Type, subject, elapsed, pubErr)
		metrics.NATSPublishBytes.WithLabelValues(subject).Add(float64(len(payload)))

		if pubErr != nil {
			d.log.Error("publish failed",
				"subject", subject, "error", pubErr,
				"source", evt.Source, "type", evt.Type, "id", evt.ID)
			lastErr = pubErr
			continue
		}
		d.log.Debug("published",
			"subject", subject, "id", evt.ID, "bytes", len(payload))
	}

	if lastErr != nil {
		span.RecordError(lastErr)
		span.SetStatus(codes.Error, "publish failed")

		if d.dlq != nil {
			if dlqErr := d.dlq.Push(ctx, evt, lastErr.Error()); dlqErr != nil {
				d.log.Error("dlq push failed", "error", dlqErr)
			}
		}
		return lastErr
	}

	span.SetStatus(codes.Ok, "")
	return nil
}
