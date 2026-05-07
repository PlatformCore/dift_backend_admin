package provider

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"webhook-gateway/internal/config"
	"webhook-gateway/internal/dispatcher"
	"webhook-gateway/internal/event"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// ════════════════════════════════════════════════════════════════════════════
// Cloudflare Provider
// Cloudflare signs with webhook_secret using HMAC-SHA256 on:
//   timestamp + "." + body
// and sends the result as "X-CF-Webhook-Auth: <sig>"
// ════════════════════════════════════════════════════════════════════════════

type Cloudflare struct{ base *Base }

func NewCloudflare(cfg config.CloudflareConfig, disp *dispatcher.Dispatcher, log *slog.Logger) (*Cloudflare, error) {
	if cfg.WebhookSecret == "" {
		return nil, fmt.Errorf("webhook_secret is required")
	}
	v := &cfVerifier{secret: cfg.WebhookSecret}
	n := &cfNormaliser{accountID: cfg.AccountID}
	return &Cloudflare{base: NewBase("cloudflare", disp, v, n, log)}, nil
}

func (c *Cloudflare) Name() string { return "cloudflare" }
func (c *Cloudflare) Path() string { return "/webhooks/cloudflare" }
func (c *Cloudflare) Handler() http.Handler {
	r := chi.NewRouter()
	r.Post("/", c.base.ServeHTTP)
	return r
}

type cfVerifier struct{ secret string }

func (v *cfVerifier) Verify(r *http.Request, body []byte) error {
	sig := r.Header.Get("X-CF-Webhook-Auth")
	if sig == "" {
		return fmt.Errorf("%w: missing X-CF-Webhook-Auth", ErrInvalidSignature)
	}
	ts := r.Header.Get("X-CF-Webhook-Ts")
	if ts == "" {
		return fmt.Errorf("%w: missing X-CF-Webhook-Ts", ErrInvalidSignature)
	}

	mac := hmac.New(sha256.New, []byte(v.secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return fmt.Errorf("%w: hmac mismatch", ErrInvalidSignature)
	}
	return nil
}

type cfNormaliser struct{ accountID string }

type cfPayload struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Category   string         `json:"category"`
	OccurredAt string         `json:"occurred_at"`
	Data       map[string]any `json:"data"`
}

func (n *cfNormaliser) Normalise(r *http.Request, body []byte) (event.WebhookEvent, error) {
	var p cfPayload
	if err := ExtractJSON(body, &p); err != nil {
		return event.WebhookEvent{}, err
	}

	id := p.ID
	if id == "" {
		id = uuid.New().String()
	}

	occurredAt := time.Now().UTC()
	if p.OccurredAt != "" {
		if t, err := time.Parse(time.RFC3339, p.OccurredAt); err == nil {
			occurredAt = t
		}
	}

	return event.WebhookEvent{
		ID:         id,
		Source:     "cloudflare",
		Type:       p.Name, // e.g. "workers.script.deployed"
		Version:    "1",
		DeliveryID: r.Header.Get("X-CF-Webhook-ID"),
		OccurredAt: occurredAt,
		RawPayload: body,
		Data: map[string]any{
			"account_id": n.accountID,
			"category":   p.Category,
			"name":       p.Name,
			"data":       p.Data,
		},
	}, nil
}

// ════════════════════════════════════════════════════════════════════════════
// Payment Provider (generic; adaptable to Stripe / Omise / 2C2P etc.)
// Signature: X-Payment-Signature: sha256=<hmac>
// ════════════════════════════════════════════════════════════════════════════

type Payment struct{ base *Base }

func NewPayment(cfg config.PaymentConfig, disp *dispatcher.Dispatcher, log *slog.Logger) (*Payment, error) {
	if cfg.SigningKey == "" {
		return nil, fmt.Errorf("signing_key is required")
	}
	v := &paymentVerifier{key: cfg.SigningKey}
	n := &paymentNormaliser{gateway: cfg.Gateway}
	return &Payment{base: NewBase("payment", disp, v, n, log)}, nil
}

func (p *Payment) Name() string { return "payment" }
func (p *Payment) Path() string { return "/webhooks/payment" }
func (p *Payment) Handler() http.Handler {
	r := chi.NewRouter()
	r.Post("/", p.base.ServeHTTP)
	return r
}

type paymentVerifier struct{ key string }

func (v *paymentVerifier) Verify(r *http.Request, body []byte) error {
	raw := r.Header.Get("X-Payment-Signature")
	if raw == "" {
		return fmt.Errorf("%w: missing X-Payment-Signature", ErrInvalidSignature)
	}
	sig := strings.TrimPrefix(raw, "sha256=")

	mac := hmac.New(sha256.New, []byte(v.key))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return fmt.Errorf("%w: hmac mismatch", ErrInvalidSignature)
	}
	return nil
}

type paymentNormaliser struct{ gateway string }

type paymentPayload struct {
	ID        string         `json:"id"`
	Event     string         `json:"event"`      // "payment.succeeded", "payment.failed"
	CreatedAt int64          `json:"created_at"` // unix seconds
	Data      map[string]any `json:"data"`
}

func (n *paymentNormaliser) Normalise(r *http.Request, body []byte) (event.WebhookEvent, error) {
	var p paymentPayload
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
		Source:     "payment",
		Type:       p.Event, // "payment.succeeded"
		Version:    "1",
		DeliveryID: r.Header.Get("X-Payment-Delivery-ID"),
		OccurredAt: occurredAt,
		RawPayload: body,
		Data: map[string]any{
			"gateway": n.gateway,
			"data":    p.Data,
		},
	}, nil
}
