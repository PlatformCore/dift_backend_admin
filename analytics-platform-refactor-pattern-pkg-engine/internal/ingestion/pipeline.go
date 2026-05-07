package ingestion

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"analytics/internal/domain"
)

// ─────────────────────────────────────────────
//  Parsed Event — normalized after ingestion
// ─────────────────────────────────────────────

type ParsedEvent struct {
	Raw        *domain.RawEvent
	ParsedAt   time.Time
	DomainType string // "payment" | "billing" | "order" ...

	// Exactly one of these will be non-nil
	Payment *domain.PaymentPayload
	Billing *domain.BillingPayload
	Order   *domain.OrderPayload
	Routing *domain.RoutingPayload
	User    *domain.UserPayload
	Driver  *domain.DriverPayload
	Coupon  *domain.CouponPayload
	Reward  *domain.RewardPayload
}

// ─────────────────────────────────────────────
//  Ingestion Pipeline
// ─────────────────────────────────────────────

type Pipeline struct {
	parsedCh chan *ParsedEvent
	errCh    chan IngestionError
	handlers []EventHandler
	workers  int
	mu       sync.RWMutex
	metrics  *IngestionMetrics
}

type IngestionError struct {
	EventID string
	Source  domain.EventSource
	Type    domain.EventType
	Err     error
	At      time.Time
}

type IngestionMetrics struct {
	mu            sync.Mutex
	TotalReceived int64
	TotalParsed   int64
	TotalFailed   int64
	BySource      map[domain.EventSource]int64
	ByType        map[domain.EventType]int64
}

func NewIngestionMetrics() *IngestionMetrics {
	return &IngestionMetrics{
		BySource: make(map[domain.EventSource]int64),
		ByType:   make(map[domain.EventType]int64),
	}
}

func (m *IngestionMetrics) Record(e *ParsedEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.TotalParsed++
	m.BySource[e.Raw.Source]++
	m.ByType[e.Raw.Type]++
}

func (m *IngestionMetrics) RecordFail() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.TotalFailed++
}

func (m *IngestionMetrics) Snapshot() map[string]interface{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	bySource := make(map[string]int64, len(m.BySource))
	for k, v := range m.BySource {
		bySource[string(k)] = v
	}
	byType := make(map[string]int64, len(m.ByType))
	for k, v := range m.ByType {
		byType[string(k)] = v
	}
	return map[string]interface{}{
		"total_received": m.TotalReceived,
		"total_parsed":   m.TotalParsed,
		"total_failed":   m.TotalFailed,
		"by_source":      bySource,
		"by_type":        byType,
	}
}

// EventHandler receives parsed events for downstream processing
type EventHandler func(ctx context.Context, e *ParsedEvent) error

func NewPipeline(workers int) *Pipeline {
	return &Pipeline{
		parsedCh: make(chan *ParsedEvent, 10_000),
		errCh:    make(chan IngestionError, 1_000),
		workers:  workers,
		metrics:  NewIngestionMetrics(),
	}
}

func (p *Pipeline) RegisterHandler(h EventHandler) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.handlers = append(p.handlers, h)
}

// Start launches worker goroutines
func (p *Pipeline) Start(ctx context.Context) {
	for i := 0; i < p.workers; i++ {
		go p.worker(ctx)
	}
	slog.Info("ingestion pipeline started", "workers", p.workers)
}

func (p *Pipeline) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-p.parsedCh:
			if !ok {
				return
			}
			p.dispatch(ctx, evt)
		}
	}
}

func (p *Pipeline) dispatch(ctx context.Context, e *ParsedEvent) {
	p.mu.RLock()
	handlers := p.handlers
	p.mu.RUnlock()

	for _, h := range handlers {
		if err := h(ctx, e); err != nil {
			slog.Error("handler error", "event_id", e.Raw.EventID, "err", err)
		}
	}
}

// Ingest accepts a raw JSON bytes from message bus (Kafka / RabbitMQ / Pub/Sub)
func (p *Pipeline) Ingest(ctx context.Context, data []byte) error {
	p.metrics.mu.Lock()
	p.metrics.TotalReceived++
	p.metrics.mu.Unlock()

	var raw domain.RawEvent
	if err := json.Unmarshal(data, &raw); err != nil {
		p.metrics.RecordFail()
		return fmt.Errorf("unmarshal raw event: %w", err)
	}
	raw.ReceivedAt = time.Now()

	parsed, err := parse(&raw)
	if err != nil {
		p.metrics.RecordFail()
		select {
		case p.errCh <- IngestionError{EventID: raw.EventID, Source: raw.Source, Type: raw.Type, Err: err, At: time.Now()}:
		default:
		}
		return fmt.Errorf("parse event %s: %w", raw.EventID, err)
	}

	p.metrics.Record(parsed)

	select {
	case p.parsedCh <- parsed:
	case <-ctx.Done():
		return ctx.Err()
	default:
		// back-pressure: drop with metric (could also block or use overflow store)
		slog.Warn("ingestion channel full, dropping event", "event_id", raw.EventID)
	}
	return nil
}

func (p *Pipeline) Errors() <-chan IngestionError { return p.errCh }
func (p *Pipeline) Metrics() *IngestionMetrics    { return p.metrics }

// ─────────────────────────────────────────────
//  Parser — raw payload → typed struct
// ─────────────────────────────────────────────

func parse(raw *domain.RawEvent) (*ParsedEvent, error) {
	pe := &ParsedEvent{Raw: raw, ParsedAt: time.Now()}
	b, err := json.Marshal(raw.Payload)
	if err != nil {
		return nil, fmt.Errorf("re-marshal payload: %w", err)
	}

	switch raw.Source {
	case domain.SourcePayment:
		pe.DomainType = "payment"
		var p domain.PaymentPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		pe.Payment = &p

	case domain.SourceBilling:
		pe.DomainType = "billing"
		var p domain.BillingPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		pe.Billing = &p

	case domain.SourceOrder, domain.SourceOrderHist:
		pe.DomainType = "order"
		var p domain.OrderPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		pe.Order = &p

	case domain.SourceRouting, domain.SourceTripHist:
		pe.DomainType = "routing"
		var p domain.RoutingPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		pe.Routing = &p

	case domain.SourceUser:
		pe.DomainType = "user"
		var p domain.UserPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		pe.User = &p

	case domain.SourceUserDriver:
		pe.DomainType = "driver"
		var p domain.DriverPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		pe.Driver = &p

	case domain.SourceCoupon, domain.SourcePromotion, domain.SourceUserCoupon:
		pe.DomainType = "coupon"
		var p domain.CouponPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		pe.Coupon = &p

	case domain.SourceReward, domain.SourceUserReward:
		pe.DomainType = "reward"
		var p domain.RewardPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		pe.Reward = &p

	default:
		return nil, fmt.Errorf("unknown source: %s", raw.Source)
	}

	return pe, nil
}
