//go:build nats
// +build nats

package ingestion

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/nats-io/nats.go"
)

type AdminCommand struct {
	Action         string         `json:"action"`
	Payload        map[string]any `json:"payload"`
	IdempotencyKey string         `json:"idempotency_key"`
}

func SubscribeAdminCommands(ctx context.Context, nc *nats.Conn, subject string, pipeline *Pipeline) error {
	_, err := nc.Subscribe(subject, func(msg *nats.Msg) {
		var cmd AdminCommand
		if err := json.Unmarshal(msg.Data, &cmd); err != nil {
			slog.Warn("admin nats invalid payload", "err", err)
			return
		}
		if err := executeAdminCommand(ctx, pipeline, cmd); err != nil {
			slog.Warn("admin nats command failed", "action", cmd.Action, "err", err)
			return
		}
		slog.Info("admin nats command applied", "action", cmd.Action, "idempotency_key", cmd.IdempotencyKey)
	})
	return err
}

func executeAdminCommand(ctx context.Context, pipeline *Pipeline, cmd AdminCommand) error {
	switch cmd.Action {
	case "ping":
		return nil
	case "ingest_event":
		raw, ok := cmd.Payload["event"]
		if !ok {
			return fmt.Errorf("payload.event required")
		}
		b, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		return pipeline.Ingest(ctx, b)
	default:
		return nil
	}
}
