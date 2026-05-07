package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

type NATSPublisherConfig struct {
	URL       string
	ClientID  string
	Stream    string
	Subjects  []string
	PublishTO time.Duration
}

type NATSProtoPublisher struct {
	nc  *nats.Conn
	js  nats.JetStreamContext
	cfg NATSPublisherConfig
	log *zap.Logger
}

func NewNATSProtoPublisher(cfg NATSPublisherConfig, log *zap.Logger) (*NATSProtoPublisher, error) {
	nc, err := nats.Connect(
		cfg.URL,
		nats.Name(cfg.ClientID),
		nats.MaxReconnects(10),
		nats.ReconnectWait(2*time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("connect nats: %w", err)
	}

	js, err := nc.JetStream()
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("init jetstream: %w", err)
	}

	if len(cfg.Subjects) == 0 {
		cfg.Subjects = []string{"admin.>"}
	}
	if cfg.Stream != "" {
		if _, err := js.AddStream(&nats.StreamConfig{
			Name:     cfg.Stream,
			Subjects: cfg.Subjects,
			Storage:  nats.FileStorage,
			Replicas: 1,
		}); err != nil && err != nats.ErrStreamNameAlreadyInUse {
			nc.Close()
			return nil, fmt.Errorf("add stream: %w", err)
		}
	}

	return &NATSProtoPublisher{
		nc:  nc,
		js:  js,
		cfg: cfg,
		log: log,
	}, nil
}

func (p *NATSProtoPublisher) Publish(ctx context.Context, topic string, event any) error {
	payloadMap, err := eventToMap(event)
	if err != nil {
		return fmt.Errorf("event to map: %w", err)
	}

	msg, err := structpb.NewStruct(payloadMap)
	if err != nil {
		return fmt.Errorf("build proto struct: %w", err)
	}
	wire, err := proto.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal proto: %w", err)
	}

	pubCtx := ctx
	if p.cfg.PublishTO > 0 {
		var cancel context.CancelFunc
		pubCtx, cancel = context.WithTimeout(ctx, p.cfg.PublishTO)
		defer cancel()
	}

	_, err = p.js.PublishMsg(&nats.Msg{
		Subject: topic,
		Data:    wire,
		Header: nats.Header{
			"content-type": []string{"application/x-protobuf;message=google.protobuf.Struct"},
			"producer":     []string{"ride-admin-service"},
		},
	}, nats.Context(pubCtx))
	if err != nil {
		return fmt.Errorf("publish nats topic=%s: %w", topic, err)
	}
	return nil
}

func (p *NATSProtoPublisher) Close() error {
	if p.nc != nil {
		p.nc.Close()
	}
	return nil
}

func eventToMap(event any) (map[string]any, error) {
	if event == nil {
		return map[string]any{}, nil
	}

	if m, ok := event.(map[string]any); ok {
		return m, nil
	}
	if m, ok := event.(map[string]interface{}); ok {
		return m, nil
	}

	raw, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
