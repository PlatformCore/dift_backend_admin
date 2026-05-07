// Package provider defines the Provider interface and a shared base HTTP handler
// that every webhook source (Cloudflare, Payment, LINE, GitHub) embeds.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"webhook-gateway/internal/dispatcher"
	"webhook-gateway/internal/event"

	"github.com/google/uuid"
)

const maxBodyBytes = 5 << 20 // 5 MB

// Provider is implemented by each webhook source.
type Provider interface {
	Name() string
	Path() string          // HTTP mount path, e.g. "/webhooks/github"
	Handler() http.Handler // chi sub-router or single handler
}

// Verifier validates the authenticity of an incoming request.
// Each source implements its own signature scheme.
type Verifier interface {
	Verify(r *http.Request, body []byte) error
}

// Normaliser converts a raw body + request into a canonical WebhookEvent.
type Normaliser interface {
	Normalise(r *http.Request, body []byte) (event.WebhookEvent, error)
}

// Base is the shared HTTP handler logic used by all providers.
// It handles: body limiting → body buffering → verification → normalisation → dispatch.
type Base struct {
	name       string
	disp       *dispatcher.Dispatcher
	verifier   Verifier
	normaliser Normaliser
	log        *slog.Logger
}

func NewBase(
	name string,
	disp *dispatcher.Dispatcher,
	verifier Verifier,
	normaliser Normaliser,
	log *slog.Logger,
) *Base {
	return &Base{
		name:       name,
		disp:       disp,
		verifier:   verifier,
		normaliser: normaliser,
		log:        log.With("provider", name),
	}
}

// ServeHTTP is the single entry-point for all webhook deliveries.
func (b *Base) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	// ── 1. Read & buffer body (needed for both sig verification and storage) ──
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		b.writeError(w, http.StatusBadRequest, "cannot read body")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body)) // restore for normaliser

	// ── 2. Verify signature ─────────────────────────────────────────────────
	if err := b.verifier.Verify(r, body); err != nil {
		b.log.Warn("signature verification failed",
			"error", err, "remote", r.RemoteAddr)
		b.writeError(w, http.StatusUnauthorized, "invalid signature")
		return
	}

	// ── 3. Normalise into canonical event ───────────────────────────────────
	evt, err := b.normaliser.Normalise(r, body)
	if err != nil {
		b.log.Error("normalisation failed", "error", err)
		b.writeError(w, http.StatusUnprocessableEntity, "cannot parse event")
		return
	}

	// Ensure ID
	if evt.ID == "" {
		evt.ID = uuid.New().String()
	}

	// Propagate trace context if present
	if tid := r.Header.Get("X-Trace-ID"); tid != "" {
		evt.TraceID = tid
	}

	// ── 4. Dispatch to NATS ─────────────────────────────────────────────────
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	if err := b.disp.Dispatch(ctx, evt); err != nil {
		b.log.Error("dispatch failed", "error", err, "id", evt.ID)
		b.writeError(w, http.StatusServiceUnavailable, "dispatch failed")
		return
	}

	b.log.Info("webhook accepted",
		"id", evt.ID,
		"type", evt.Type,
		"latency_ms", time.Since(start).Milliseconds(),
	)

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"id": evt.ID, "status": "accepted"})
}

func (b *Base) writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// ── Helpers ──────────────────────────────────────────────────────────────────

// ExtractJSON is a convenience helper for normalisers.
func ExtractJSON(body []byte, dst any) error {
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("json unmarshal: %w", err)
	}
	return nil
}

// ErrInvalidSignature is returned by Verifiers on mismatch.
var ErrInvalidSignature = errors.New("invalid signature")
