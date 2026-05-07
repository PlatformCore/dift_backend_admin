// Package publisher abstracts the NATS JetStream publishing layer.
package publisher

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"webhook-gateway/internal/config"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Publisher is the outbound transport abstraction.
// Swap for Kafka, Pub/Sub, etc. without touching the rest of the codebase.
type Publisher interface {
	Publish(ctx context.Context, subject string, payload []byte, headers nats.Header) error
	Close() error
	Ready() bool
}

// NATSPublisher publishes to NATS JetStream with per-message headers.
type NATSPublisher struct {
	nc  *nats.Conn
	js  jetstream.JetStream
	log *slog.Logger
}

func NewNATS(cfg config.NATSConfig, log *slog.Logger) (*NATSPublisher, error) {
	opts := []nats.Option{
		nats.Name("webhook-gateway"),
		nats.MaxReconnects(cfg.MaxReconnects),
		nats.ReconnectWait(cfg.ReconnectWait),
		nats.Timeout(cfg.ConnectTimeout),
		nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
			log.Warn("nats disconnected", "error", err)
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			log.Info("nats reconnected", "url", nc.ConnectedUrl())
		}),
		nats.ClosedHandler(func(nc *nats.Conn) {
			log.Warn("nats connection closed")
		}),
		nats.ErrorHandler(func(nc *nats.Conn, sub *nats.Subscription, err error) {
			log.Error("nats async error", "error", err)
		}),
	}

	if cfg.CredFile != "" {
		opts = append(opts, nats.UserCredentials(cfg.CredFile))
	}
	if cfg.TLSCert != "" && cfg.TLSKey != "" {
		opts = append(opts, nats.ClientCert(cfg.TLSCert, cfg.TLSKey))
	}
	if cfg.TLSCA != "" {
		opts = append(opts, nats.RootCAs(cfg.TLSCA))
	}

	nc, err := nats.Connect(cfg.URL, opts...)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("jetstream init: %w", err)
	}

	// Ensure the stream exists (idempotent).
	if err := ensureStream(context.Background(), js, cfg); err != nil {
		nc.Close()
		return nil, fmt.Errorf("stream setup: %w", err)
	}

	log.Info("nats connected", "url", nc.ConnectedUrl())
	return &NATSPublisher{nc: nc, js: js, log: log}, nil
}

// Publish sends a message to the given subject with NATS headers attached.
func (p *NATSPublisher) Publish(ctx context.Context, subject string, payload []byte, headers nats.Header) error {
	msg := &nats.Msg{
		Subject: subject,
		Header:  headers,
		Data:    payload,
	}

	// Timestamp header for consumers
	msg.Header.Set("Nats-Msg-Timestamp", time.Now().UTC().Format(time.RFC3339Nano))

	ack, err := p.js.PublishMsg(ctx, msg)
	if err != nil {
		return fmt.Errorf("jetstream publish to %q: %w", subject, err)
	}

	p.log.Debug("nats ack",
		"subject", subject,
		"stream", ack.Stream,
		"seq", ack.Sequence,
		"duplicate", ack.Duplicate,
	)
	return nil
}

func (p *NATSPublisher) Close() error {
	p.nc.Close()
	return nil
}

func (p *NATSPublisher) Ready() bool {
	return p.nc.IsConnected()
}

// ensureStream creates the JetStream stream if it doesn't exist.
// Subject pattern: webhooks.>  (covers all sub-subjects)
func ensureStream(ctx context.Context, js jetstream.JetStream, cfg config.NATSConfig) error {
	streamName := cfg.StreamName
	if streamName == "" {
		streamName = "WEBHOOKS"
	}

	_, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:        streamName,
		Description: "Inbound webhooks from all providers",
		Subjects:    []string{"webhooks.>"},
		Retention:   jetstream.LimitsPolicy,
		MaxAge:      7 * 24 * time.Hour, // retain 7 days
		MaxBytes:    cfg.MaxStreamBytes,
		Storage:     jetstream.FileStorage,
		Replicas:    cfg.Replicas,
		Discard:     jetstream.DiscardOld,
		Compression: jetstream.S2Compression,
		// Duplicate window to deduplicate events by Nats-Msg-Id header
		Duplicates: 1 * time.Hour,
	})
	return err
}
