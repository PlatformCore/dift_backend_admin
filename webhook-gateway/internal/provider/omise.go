package provider

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Omise uses HMAC-SHA1 per their spec
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"webhook-gateway/internal/config"
	"webhook-gateway/internal/dispatcher"
	"webhook-gateway/internal/event"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// ── Omise Provider ────────────────────────────────────────────────────────────
// Omise signs with HMAC-SHA1 using the webhook secret as the key.
// Signature header: X-Omise-Webhook-Hmac-SHA1: <hex>

type Omise struct{ base *Base }

func NewOmise(cfg config.OmiseConfig, disp *dispatcher.Dispatcher, log *slog.Logger) (*Omise, error) {
	if cfg.WebhookSecret == "" {
		return nil, fmt.Errorf("webhook_secret is required")
	}
	v := &omiseVerifier{secret: cfg.WebhookSecret}
	n := &omiseNormaliser{}
	return &Omise{base: NewBase("omise", disp, v, n, log)}, nil
}

func (o *Omise) Name() string { return "omise" }
func (o *Omise) Path() string { return "/webhooks/omise" }
func (o *Omise) Handler() http.Handler {
	r := chi.NewRouter()
	r.Post("/", o.base.ServeHTTP)
	return r
}

// ── Verifier ──────────────────────────────────────────────────────────────────

type omiseVerifier struct{ secret string }

func (v *omiseVerifier) Verify(r *http.Request, body []byte) error {
	sig := r.Header.Get("X-Omise-Webhook-Hmac-SHA1")
	if sig == "" {
		return fmt.Errorf("%w: missing X-Omise-Webhook-Hmac-SHA1", ErrInvalidSignature)
	}

	//nolint:gosec // SHA1 required by Omise API specification
	mac := hmac.New(sha1.New, []byte(v.secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return fmt.Errorf("%w: hmac-sha1 mismatch", ErrInvalidSignature)
	}
	return nil
}

// ── Normaliser ────────────────────────────────────────────────────────────────

type omiseNormaliser struct{}

type omiseEvent struct {
	ID        string         `json:"id"`     // evt_*
	Object    string         `json:"object"` // "event"
	LiveMode  bool           `json:"livemode"`
	Location  string         `json:"location"`
	Key       string         `json:"key"`        // "charge.complete", "transfer.paid" etc.
	CreatedAt int64          `json:"created_at"` // unix seconds
	Data      map[string]any `json:"data"`
}

func (n *omiseNormaliser) Normalise(r *http.Request, body []byte) (event.WebhookEvent, error) {
	var p omiseEvent
	if err := ExtractJSON(body, &p); err != nil {
		return event.WebhookEvent{}, err
	}

	id := p.ID
	if id == "" {
		id = uuid.New().String()
	}

	occurredAt := time.Now().UTC()
	if p.CreatedAt > 0 {
		occurredAt = time.Unix(p.CreatedAt, 0).UTC()
	}

	return event.WebhookEvent{
		ID:         id,
		Source:     "omise",
		Type:       p.Key, // "charge.complete", "transfer.paid"
		Version:    "1",
		DeliveryID: id,
		OccurredAt: occurredAt,
		RawPayload: body,
		Data: map[string]any{
			"livemode": p.LiveMode,
			"key":      p.Key,
			"location": p.Location,
			"data":     p.Data,
		},
	}, nil
}
