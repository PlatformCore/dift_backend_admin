package provider

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"

	"webhook-gateway/internal/config"
	"webhook-gateway/internal/dispatcher"
	"webhook-gateway/internal/event"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"log/slog"
)

// ── GitHub Provider ───────────────────────────────────────────────────────────

type GitHub struct {
	base *Base
}

func NewGitHub(cfg config.GitHubConfig, disp *dispatcher.Dispatcher, log *slog.Logger) (*GitHub, error) {
	if cfg.WebhookSecret == "" {
		return nil, fmt.Errorf("webhook_secret is required")
	}
	v := &githubVerifier{secret: cfg.WebhookSecret}
	n := &githubNormaliser{}
	return &GitHub{base: NewBase("github", disp, v, n, log)}, nil
}

func (g *GitHub) Name() string { return "github" }
func (g *GitHub) Path() string { return "/webhooks/github" }
func (g *GitHub) Handler() http.Handler {
	r := chi.NewRouter()
	r.Post("/", g.base.ServeHTTP)
	return r
}

// ── Verifier ─────────────────────────────────────────────────────────────────

type githubVerifier struct{ secret string }

func (v *githubVerifier) Verify(r *http.Request, body []byte) error {
	sig := r.Header.Get("X-Hub-Signature-256")
	if sig == "" {
		return fmt.Errorf("%w: missing X-Hub-Signature-256", ErrInvalidSignature)
	}
	sig = strings.TrimPrefix(sig, "sha256=")

	mac := hmac.New(sha256.New, []byte(v.secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return fmt.Errorf("%w: hmac mismatch", ErrInvalidSignature)
	}
	return nil
}

// ── Normaliser ───────────────────────────────────────────────────────────────

type githubNormaliser struct{}

type githubPayload struct {
	Action     string `json:"action"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Sender struct {
		Login string `json:"login"`
	} `json:"sender"`
	// push-specific
	Ref     string `json:"ref"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Compare string `json:"compare"`
	// pr-specific
	Number      int `json:"number"`
	PullRequest struct {
		Title  string `json:"title"`
		State  string `json:"state"`
		Draft  bool   `json:"draft"`
		Merged bool   `json:"merged"`
	} `json:"pull_request"`
}

func (n *githubNormaliser) Normalise(r *http.Request, body []byte) (event.WebhookEvent, error) {
	eventType := r.Header.Get("X-GitHub-Event")
	if eventType == "" {
		return event.WebhookEvent{}, fmt.Errorf("missing X-GitHub-Event header")
	}
	deliveryID := r.Header.Get("X-GitHub-Delivery")
	if deliveryID == "" {
		deliveryID = uuid.New().String()
	}

	var p githubPayload
	if err := ExtractJSON(body, &p); err != nil {
		return event.WebhookEvent{}, err
	}

	evtType := eventType
	if p.Action != "" {
		evtType = eventType + "." + p.Action // e.g. "pull_request.opened"
	}

	return event.WebhookEvent{
		ID:         deliveryID,
		Source:     "github",
		Type:       evtType,
		Version:    "1",
		DeliveryID: deliveryID,
		OccurredAt: time.Now().UTC(),
		RawPayload: body,
		Data: map[string]any{
			"event":     eventType,
			"action":    p.Action,
			"repo":      p.Repository.FullName,
			"sender":    p.Sender.Login,
			"ref":       p.Ref,
			"before":    p.Before,
			"after":     p.After,
			"compare":   p.Compare,
			"pr_number": p.Number,
			"pr_title":  p.PullRequest.Title,
			"pr_state":  p.PullRequest.State,
			"pr_draft":  p.PullRequest.Draft,
			"pr_merged": p.PullRequest.Merged,
		},
	}, nil
}
