// Package replay provides an HTTP API to re-publish stored webhook events
// from JetStream history — for debugging, recovery, and backfill scenarios.
package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/nats-io/nats.go/jetstream"
)

// Handler mounts the replay API on the provided router.
func Handler(js jetstream.JetStream, streamName string, log *slog.Logger) http.Handler {
	h := &replayHandler{js: js, stream: streamName, log: log}
	r := chi.NewRouter()

	// POST /replay/sequence       — replay a single message by seq number
	// POST /replay/range          — replay a time range
	// POST /replay/delivery/:id   — replay by Webhook-Delivery-ID header
	r.Post("/sequence", h.bySequence)
	r.Post("/range", h.byRange)
	r.Post("/delivery/{id}", h.byDeliveryID)
	r.Get("/stream/info", h.streamInfo)

	return r
}

type replayHandler struct {
	js     jetstream.JetStream
	stream string
	log    *slog.Logger
}

// ── POST /replay/sequence ─────────────────────────────────────────────────────

type sequenceRequest struct {
	Sequence uint64 `json:"sequence"`
	Subject  string `json:"subject,omitempty"` // override destination subject
}

func (h *replayHandler) bySequence(w http.ResponseWriter, r *http.Request) {
	var req sequenceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Sequence == 0 {
		writeErr(w, http.StatusBadRequest, "sequence must be > 0")
		return
	}

	ctx := r.Context()
	stream, err := h.js.Stream(ctx, h.stream)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("stream: %v", err))
		return
	}

	msg, err := stream.GetMsg(ctx, req.Sequence)
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("seq %d not found: %v", req.Sequence, err))
		return
	}

	dest := msg.Subject
	if req.Subject != "" {
		dest = req.Subject
	}

	if err := h.republish(ctx, stream, msg, dest); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeOK(w, map[string]any{
		"replayed": 1,
		"sequence": req.Sequence,
		"subject":  dest,
	})
}

// ── POST /replay/range ────────────────────────────────────────────────────────

type rangeRequest struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Source  string    `json:"source,omitempty"`   // filter by Webhook-Source header
	MaxMsgs int       `json:"max_msgs,omitempty"` // safety cap
}

func (h *replayHandler) byRange(w http.ResponseWriter, r *http.Request) {
	var req rangeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.MaxMsgs <= 0 || req.MaxMsgs > 10_000 {
		req.MaxMsgs = 1_000
	}

	ctx := r.Context()
	stream, err := h.js.Stream(ctx, h.stream)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("stream: %v", err))
		return
	}

	cons, err := stream.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{
		DeliverPolicy: jetstream.DeliverByStartTimePolicy,
		OptStartTime:  &req.From,
		FilterSubjects: func() []string {
			if req.Source != "" {
				return []string{"webhooks." + req.Source + ".>"}
			}
			return []string{"webhooks.>"}
		}(),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("consumer: %v", err))
		return
	}

	var (
		count  int
		errors int
	)

	msgCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	for count < req.MaxMsgs {
		msg, err := cons.Next(jetstream.FetchMaxWait(2 * time.Second))
		if err != nil {
			break // timeout or end of stream
		}

		// Stop once we've passed the requested time window
		if msg.Metadata() != nil {
			meta, _ := msg.Metadata()
			if meta.Timestamp.After(req.To) {
				break
			}
		}

		if err := h.republish(msgCtx, stream, toRawMsg(msg), msg.Subject()); err != nil {
			h.log.Error("replay republish failed", "error", err)
			errors++
		} else {
			count++
		}
	}

	writeOK(w, map[string]any{
		"replayed": count,
		"errors":   errors,
		"from":     req.From,
		"to":       req.To,
	})
}

// ── POST /replay/delivery/:id ─────────────────────────────────────────────────

func (h *replayHandler) byDeliveryID(w http.ResponseWriter, r *http.Request) {
	deliveryID := chi.URLParam(r, "id")
	if deliveryID == "" {
		writeErr(w, http.StatusBadRequest, "delivery id required")
		return
	}

	// JetStream doesn't have header-based lookup natively;
	// we use a targeted ordered consumer on webhooks.all and scan.
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	stream, err := h.js.Stream(ctx, h.stream)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("stream: %v", err))
		return
	}

	cons, err := stream.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{"webhooks.all"},
		DeliverPolicy:  jetstream.DeliverAllPolicy,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("consumer: %v", err))
		return
	}

	for {
		msg, err := cons.Next(jetstream.FetchMaxWait(2 * time.Second))
		if err != nil {
			writeErr(w, http.StatusNotFound, fmt.Sprintf("delivery id %q not found", deliveryID))
			return
		}

		if msg.Headers().Get("Webhook-Delivery-ID") == deliveryID {
			if err := h.republish(ctx, stream, toRawMsg(msg), msg.Subject()); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeOK(w, map[string]any{"replayed": 1, "delivery_id": deliveryID})
			return
		}
	}
}

// ── GET /replay/stream/info ───────────────────────────────────────────────────

func (h *replayHandler) streamInfo(w http.ResponseWriter, r *http.Request) {
	stream, err := h.js.Stream(r.Context(), h.stream)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	info, err := stream.Info(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, map[string]any{
		"stream":    info.Config.Name,
		"messages":  info.State.Msgs,
		"bytes":     info.State.Bytes,
		"first_seq": info.State.FirstSeq,
		"last_seq":  info.State.LastSeq,
		"subjects":  info.State.NumSubjects,
	})
}

// ── Internals ────────────────────────────────────────────────────────────────

func (h *replayHandler) republish(ctx context.Context, stream jetstream.Stream, msg *jetstream.RawStreamMsg, subject string) error {
	// Mark as replay so consumers can distinguish original vs replayed events
	if msg.Header == nil {
		msg.Header = make(map[string][]string)
	}
	msg.Header.Set("Webhook-Replay", "true")
	msg.Header.Set("Webhook-Replay-At", time.Now().UTC().Format(time.RFC3339Nano))
	msg.Header.Set("Webhook-Original-Seq", strconv.FormatUint(msg.Sequence, 10))

	_, err := h.js.PublishMsg(ctx, &natsMsg{
		Subject: subject,
		Header:  msg.Header,
		Data:    msg.Data,
	})
	return err
}

// toRawMsg converts a jetstream.Msg to RawStreamMsg for uniform handling.
func toRawMsg(msg jetstream.Msg) *jetstream.RawStreamMsg {
	return &jetstream.RawStreamMsg{
		Subject: msg.Subject(),
		Header:  msg.Headers(),
		Data:    msg.Data(),
	}
}

// ── HTTP helpers ──────────────────────────────────────────────────────────────

func writeOK(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// natsMsg is a minimal nats.Msg-like struct for JetStream publishing.
// We avoid importing the top-level nats package here to keep the dependency clean.
type natsMsg struct {
	Subject string
	Header  map[string][]string
	Data    []byte
}
