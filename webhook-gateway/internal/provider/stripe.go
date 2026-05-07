package provider

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"webhook-gateway/internal/config"
	"webhook-gateway/internal/dispatcher"
	"webhook-gateway/internal/event"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// ── Stripe Provider ───────────────────────────────────────────────────────────
// Stripe-Signature: t=<unix>,v1=<hmac-sha256>
// Signed payload: "<timestamp>.<body>"
// Replay protection: reject if |now - timestamp| > tolerance (default 5m)

const stripeSigTolerance = 5 * time.Minute

type Stripe struct{ base *Base }

func NewStripe(cfg config.StripeConfig, disp *dispatcher.Dispatcher, log *slog.Logger) (*Stripe, error) {
	if cfg.WebhookSecret == "" {
		return nil, fmt.Errorf("webhook_secret (whsec_...) is required")
	}
	v := &stripeVerifier{secret: cfg.WebhookSecret}
	n := &stripeNormaliser{}
	return &Stripe{base: NewBase("stripe", disp, v, n, log)}, nil
}

func (s *Stripe) Name() string { return "stripe" }
func (s *Stripe) Path() string { return "/webhooks/stripe" }
func (s *Stripe) Handler() http.Handler {
	r := chi.NewRouter()
	r.Post("/", s.base.ServeHTTP)
	return r
}

// ── Verifier ──────────────────────────────────────────────────────────────────

type stripeVerifier struct{ secret string }

// Stripe-Signature: t=1492774577,v1=5257a869e7ecebeda32affa62cdca3fa51cad7e6cdc09d4...,v0=...
func (v *stripeVerifier) Verify(r *http.Request, body []byte) error {
	header := r.Header.Get("Stripe-Signature")
	if header == "" {
		return fmt.Errorf("%w: missing Stripe-Signature", ErrInvalidSignature)
	}

	parts := parseSigHeader(header)

	tsStr, ok := parts["t"]
	if !ok {
		return fmt.Errorf("%w: missing timestamp in Stripe-Signature", ErrInvalidSignature)
	}

	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid timestamp", ErrInvalidSignature)
	}

	// Replay protection
	age := time.Since(time.Unix(ts, 0))
	if age > stripeSigTolerance || age < -stripeSigTolerance {
		return fmt.Errorf("%w: timestamp outside tolerance (%s)", ErrInvalidSignature, age)
	}

	// Compute expected signature: HMAC-SHA256("<ts>.<body>")
	signed := fmt.Sprintf("%d.%s", ts, body)
	mac := hmac.New(sha256.New, []byte(v.secret))
	mac.Write([]byte(signed))
	expected := hex.EncodeToString(mac.Sum(nil))

	v1sigs, ok := parts["v1"]
	if !ok {
		return fmt.Errorf("%w: no v1 signatures in header", ErrInvalidSignature)
	}

	for _, sig := range strings.Split(v1sigs, ",") {
		if hmac.Equal([]byte(sig), []byte(expected)) {
			return nil
		}
	}
	return fmt.Errorf("%w: no matching v1 signature", ErrInvalidSignature)
}

// parseSigHeader parses "t=123,v1=abc,v1=def" → {"t":"123","v1":"abc,def"}
func parseSigHeader(header string) map[string]string {
	result := make(map[string]string)
	for _, pair := range strings.Split(header, ",") {
		kv := strings.SplitN(pair, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k, v := strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
		if existing, ok := result[k]; ok {
			result[k] = existing + "," + v
		} else {
			result[k] = v
		}
	}
	return result
}

// ── Normaliser ────────────────────────────────────────────────────────────────

type stripeNormaliser struct{}

type stripeEvent struct {
	ID       string `json:"id"`   // evt_*
	Type     string `json:"type"` // "payment_intent.succeeded"
	Created  int64  `json:"created"`
	Livemode bool   `json:"livemode"`
	Data     struct {
		Object map[string]any `json:"object"`
	} `json:"data"`
	Request *struct {
		ID             string `json:"id"`
		IdempotencyKey string `json:"idempotency_key"`
	} `json:"request"`
}

func (n *stripeNormaliser) Normalise(r *http.Request, body []byte) (event.WebhookEvent, error) {
	var p stripeEvent
	if err := ExtractJSON(body, &p); err != nil {
		return event.WebhookEvent{}, err
	}

	id := p.ID
	if id == "" {
		id = uuid.New().String()
	}

	occurredAt := time.Now().UTC()
	if p.Created > 0 {
		occurredAt = time.Unix(p.Created, 0).UTC()
	}

	var reqID, idempKey string
	if p.Request != nil {
		reqID = p.Request.ID
		idempKey = p.Request.IdempotencyKey
	}

	return event.WebhookEvent{
		ID:         id,
		Source:     "stripe",
		Type:       p.Type, // "payment_intent.succeeded"
		Version:    "1",
		DeliveryID: id,
		OccurredAt: occurredAt,
		RawPayload: body,
		Data: map[string]any{
			"livemode":        p.Livemode,
			"request_id":      reqID,
			"idempotency_key": idempKey,
			"object":          p.Data.Object,
		},
	}, nil
}
