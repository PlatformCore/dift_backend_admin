// Package event defines the canonical internal event envelope that flows
// through the entire pipeline regardless of webhook source.
package event

import (
	"time"

	"github.com/nats-io/nats.go"
)

// WebhookEvent is the normalised representation of any inbound webhook.
// Every provider transforms its raw payload into this struct before dispatch.
type WebhookEvent struct {
	// Identity
	ID      string `json:"id"`      // provider-assigned or gateway-generated UUID
	Source  string `json:"source"`  // "cloudflare" | "payment" | "line" | "github"
	Type    string `json:"type"`    // provider-specific event type, e.g. "push", "payment.succeeded"
	Version string `json:"version"` // schema version, e.g. "1"

	// Timing
	ReceivedAt time.Time `json:"received_at"` // stamped by dispatcher
	OccurredAt time.Time `json:"occurred_at"` // from provider payload when available
	DeliveryID string    `json:"delivery_id"` // X-Delivery-ID or equivalent

	// Raw payload kept for downstream consumers that need the original
	RawPayload []byte `json:"raw_payload"`

	// Structured data extracted from the raw payload (provider-specific)
	Data map[string]any `json:"data,omitempty"`

	// Tracing
	TraceID string `json:"trace_id,omitempty"`
	SpanID  string `json:"span_id,omitempty"`
}

// Headers returns NATS message headers derived from the event metadata.
// Consumers can filter / route without deserialising the full payload.
func (e WebhookEvent) Headers() nats.Header {
	h := nats.Header{}
	h.Set("Webhook-Source", e.Source)
	h.Set("Webhook-Type", e.Type)
	h.Set("Webhook-ID", e.ID)
	h.Set("Webhook-Delivery-ID", e.DeliveryID)
	h.Set("Webhook-Version", e.Version)
	if e.TraceID != "" {
		h.Set("X-Trace-ID", e.TraceID)
	}
	return h
}
