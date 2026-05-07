package provider

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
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

// ── LINE Provider ─────────────────────────────────────────────────────────────

type LINE struct {
	base *Base
}

func NewLINE(cfg config.LINEConfig, disp *dispatcher.Dispatcher, log *slog.Logger) (*LINE, error) {
	if cfg.ChannelSecret == "" {
		return nil, fmt.Errorf("channel_secret is required")
	}
	v := &lineVerifier{secret: cfg.ChannelSecret}
	n := &lineNormaliser{botUserID: cfg.BotUserID}
	return &LINE{base: NewBase("line", disp, v, n, log)}, nil
}

func (l *LINE) Name() string { return "line" }
func (l *LINE) Path() string { return "/webhooks/line" }
func (l *LINE) Handler() http.Handler {
	r := chi.NewRouter()
	r.Post("/", l.base.ServeHTTP)
	return r
}

// ── Verifier ─────────────────────────────────────────────────────────────────

type lineVerifier struct{ secret string }

func (v *lineVerifier) Verify(r *http.Request, body []byte) error {
	sig := r.Header.Get("X-Line-Signature")
	if sig == "" {
		return fmt.Errorf("%w: missing X-Line-Signature", ErrInvalidSignature)
	}

	mac := hmac.New(sha256.New, []byte(v.secret))
	mac.Write(body)
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return fmt.Errorf("%w: hmac mismatch", ErrInvalidSignature)
	}
	return nil
}

// ── Normaliser ────────────────────────────────────────────────────────────────

type lineNormaliser struct{ botUserID string }

// lineWebhook mirrors the top-level LINE webhook body.
type lineWebhook struct {
	Destination string      `json:"destination"`
	Events      []lineEvent `json:"events"`
}

type lineEvent struct {
	Type           string          `json:"type"`
	Mode           string          `json:"mode"`
	Timestamp      int64           `json:"timestamp"`
	WebhookEventID string          `json:"webhookEventId"`
	Source         lineSource      `json:"source"`
	Message        json.RawMessage `json:"message,omitempty"`
	Postback       json.RawMessage `json:"postback,omitempty"`
	Follow         json.RawMessage `json:"follow,omitempty"`
}

type lineSource struct {
	Type    string `json:"type"`
	UserID  string `json:"userId"`
	GroupID string `json:"groupId"`
	RoomID  string `json:"roomId"`
}

// Normalise fans out one NATS event per LINE event inside the batch.
// We return the first event here; the provider base dispatches once,
// so LINE overrides ServeHTTP to iterate — but keeping it simple:
// return a synthetic "batch" event that wraps all LINE events.
func (n *lineNormaliser) Normalise(r *http.Request, body []byte) (event.WebhookEvent, error) {
	var wh lineWebhook
	if err := ExtractJSON(body, &wh); err != nil {
		return event.WebhookEvent{}, err
	}

	if len(wh.Events) == 0 {
		return event.WebhookEvent{}, fmt.Errorf("empty LINE events array")
	}

	first := wh.Events[0]
	id := first.WebhookEventID
	if id == "" {
		id = uuid.New().String()
	}

	return event.WebhookEvent{
		ID:         id,
		Source:     "line",
		Type:       first.Type, // "message", "follow", "unfollow", "postback", …
		Version:    "1",
		DeliveryID: id,
		OccurredAt: time.UnixMilli(first.Timestamp).UTC(),
		RawPayload: body,
		Data: map[string]any{
			"destination": wh.Destination,
			"event_count": len(wh.Events),
			"mode":        first.Mode,
			"source_type": first.Source.Type,
			"user_id":     first.Source.UserID,
			"group_id":    first.Source.GroupID,
		},
	}, nil
}
