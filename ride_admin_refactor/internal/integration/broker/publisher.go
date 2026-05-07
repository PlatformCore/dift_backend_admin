// internal/infrastructure/broker/publisher.go
// Kafka-based event publisher with retry, batching, and tracing.
package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/segmentio/kafka-go"
	"go.uber.org/zap"
)

// PublisherConfig holds Kafka publisher settings.
type PublisherConfig struct {
	Brokers      []string
	Topic        string // default topic; can be overridden per Publish call
	MaxRetries   int
	RetryBackoff time.Duration
	BatchSize    int
	BatchTimeout time.Duration
	Compression  kafka.Compression
	RequiredAcks kafka.RequiredAcks
}

// Publisher wraps kafka-go writer with retry logic.
type Publisher struct {
	writers map[string]*kafka.Writer // topic → writer
	cfg     PublisherConfig
	log     *zap.Logger
}

func NewPublisher(cfg PublisherConfig, log *zap.Logger) *Publisher {
	return &Publisher{
		writers: make(map[string]*kafka.Writer),
		cfg:     cfg,
		log:     log,
	}
}

// getWriter returns a cached writer for a topic, creating one if needed.
func (p *Publisher) getWriter(topic string) *kafka.Writer {
	if w, ok := p.writers[topic]; ok {
		return w
	}
	w := &kafka.Writer{
		Addr:         kafka.TCP(p.cfg.Brokers...),
		Topic:        topic,
		Balancer:     &kafka.LeastBytes{},
		MaxAttempts:  p.cfg.MaxRetries,
		BatchSize:    p.cfg.BatchSize,
		BatchTimeout: p.cfg.BatchTimeout,
		Compression:  p.cfg.Compression,
		RequiredAcks: p.cfg.RequiredAcks,
		Async:        false, // synchronous for guaranteed delivery
		Logger: kafka.LoggerFunc(func(msg string, args ...interface{}) {
			p.log.Debug(fmt.Sprintf(msg, args...))
		}),
		ErrorLogger: kafka.LoggerFunc(func(msg string, args ...interface{}) {
			p.log.Error(fmt.Sprintf(msg, args...))
		}),
	}
	p.writers[topic] = w
	return w
}

// Publish serializes and publishes an event to a Kafka topic.
func (p *Publisher) Publish(ctx context.Context, topic string, event any) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal event: %w", err)
	}

	// Extract correlation ID from context for Kafka header
	correlationID, _ := ctx.Value("correlation_id").(string)

	msg := kafka.Message{
		Key:   []byte(topic + ":" + fmt.Sprintf("%d", time.Now().UnixNano())),
		Value: payload,
		Headers: []kafka.Header{
			{Key: "correlation_id", Value: []byte(correlationID)},
			{Key: "published_at", Value: []byte(time.Now().UTC().Format(time.RFC3339))},
			{Key: "service", Value: []byte("ride-admin-service")},
		},
		Time: time.Now().UTC(),
	}

	writer := p.getWriter(topic)
	start := time.Now()

	if err := writer.WriteMessages(ctx, msg); err != nil {
		p.log.Error("kafka publish failed",
			zap.String("topic", topic),
			zap.Error(err),
			zap.Duration("elapsed", time.Since(start)),
		)
		return fmt.Errorf("publish to topic %s: %w", topic, err)
	}

	p.log.Debug("kafka message published",
		zap.String("topic", topic),
		zap.Int("bytes", len(payload)),
		zap.Duration("elapsed", time.Since(start)),
	)
	return nil
}

// PublishBatch sends multiple events to a topic atomically.
func (p *Publisher) PublishBatch(ctx context.Context, topic string, events []any) error {
	msgs := make([]kafka.Message, 0, len(events))
	for _, evt := range events {
		payload, err := json.Marshal(evt)
		if err != nil {
			return fmt.Errorf("marshal event: %w", err)
		}
		msgs = append(msgs, kafka.Message{
			Value: payload,
			Time:  time.Now().UTC(),
		})
	}
	return p.getWriter(topic).WriteMessages(ctx, msgs...)
}

// Close gracefully shuts down all writers.
func (p *Publisher) Close() error {
	for topic, w := range p.writers {
		if err := w.Close(); err != nil {
			p.log.Error("failed to close kafka writer", zap.String("topic", topic), zap.Error(err))
		}
	}
	return nil
}

// ─── Consumer ─────────────────────────────────────────────────────────────────

// HandlerFunc is a callback for processing a consumed message.
type HandlerFunc func(ctx context.Context, msg kafka.Message) error

// Consumer reads from Kafka topics and dispatches to handlers.
type Consumer struct {
	readers  map[string]*kafka.Reader
	handlers map[string]HandlerFunc
	log      *zap.Logger
}

type ConsumerConfig struct {
	Brokers     []string
	GroupID     string
	MinBytes    int
	MaxBytes    int
	MaxWait     time.Duration
	StartOffset int64
}

func NewConsumer(cfg ConsumerConfig, log *zap.Logger) *Consumer {
	return &Consumer{
		readers:  make(map[string]*kafka.Reader),
		handlers: make(map[string]HandlerFunc),
		log:      log,
	}
}

// Subscribe registers a handler for a topic.
func (c *Consumer) Subscribe(cfg ConsumerConfig, topic string, handler HandlerFunc) {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:     cfg.Brokers,
		GroupID:     cfg.GroupID,
		Topic:       topic,
		MinBytes:    cfg.MinBytes,
		MaxBytes:    cfg.MaxBytes,
		MaxWait:     cfg.MaxWait,
		StartOffset: cfg.StartOffset,
		Logger: kafka.LoggerFunc(func(msg string, args ...interface{}) {
			c.log.Debug(fmt.Sprintf(msg, args...))
		}),
	})
	c.readers[topic] = reader
	c.handlers[topic] = handler
}

// Start begins consuming all subscribed topics concurrently.
func (c *Consumer) Start(ctx context.Context) {
	for topic, reader := range c.readers {
		go c.consume(ctx, topic, reader, c.handlers[topic])
	}
}

func (c *Consumer) consume(ctx context.Context, topic string, reader *kafka.Reader, handler HandlerFunc) {
	c.log.Info("starting kafka consumer", zap.String("topic", topic))
	for {
		msg, err := reader.ReadMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				c.log.Info("consumer stopped", zap.String("topic", topic))
				return
			}
			c.log.Error("kafka read error", zap.String("topic", topic), zap.Error(err))
			time.Sleep(time.Second) // back-off
			continue
		}

		start := time.Now()
		if err := handler(ctx, msg); err != nil {
			c.log.Error("message handler failed",
				zap.String("topic", topic),
				zap.String("offset", fmt.Sprintf("%d", msg.Offset)),
				zap.Error(err),
			)
			// TODO: route to dead letter queue
		} else {
			c.log.Debug("message processed",
				zap.String("topic", topic),
				zap.Duration("elapsed", time.Since(start)),
			)
		}
	}
}

func (c *Consumer) Close() {
	for topic, r := range c.readers {
		if err := r.Close(); err != nil {
			c.log.Error("failed to close reader", zap.String("topic", topic), zap.Error(err))
		}
	}
}
