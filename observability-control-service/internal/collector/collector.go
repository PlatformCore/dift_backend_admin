// Package collector implements the telemetry collection pipeline.
//
// Pipeline:
//
//	Sources (Kafka/HTTP/Syslog/File)
//	  → Processors (Redact · Enrich · TailSample)
//	    → Fan-out Exporters (Loki · Prometheus Remote Write · Tempo · ES · S3)
package collector

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/observability-control/internal/config"
	"github.com/observability-control/internal/metrics"
	"go.uber.org/zap"
)

// ── Domain types ─────────────────────────────────────────────────────────────

// LogEntry represents a single log line with metadata.
type LogEntry struct {
	Timestamp  time.Time         `json:"timestamp"`
	Level      string            `json:"level"`
	Message    string            `json:"message"`
	Source     string            `json:"source"`
	TenantID   string            `json:"tenant_id"`
	TraceID    string            `json:"trace_id,omitempty"`
	SpanID     string            `json:"span_id,omitempty"`
	Labels     map[string]string `json:"labels"`
	Attributes map[string]string `json:"attributes"`
	Raw        []byte            `json:"-"`
}

// MetricPoint represents a single time-series data point.
type MetricPoint struct {
	Name      string            `json:"name"`
	Value     float64           `json:"value"`
	Timestamp time.Time         `json:"timestamp"`
	Labels    map[string]string `json:"labels"`
	TenantID  string            `json:"tenant_id"`
}

// Span represents a distributed trace span.
type Span struct {
	TraceID    string            `json:"trace_id"`
	SpanID     string            `json:"span_id"`
	ParentID   string            `json:"parent_id,omitempty"`
	Name       string            `json:"name"`
	Service    string            `json:"service"`
	TenantID   string            `json:"tenant_id"`
	StartTime  time.Time         `json:"start_time"`
	EndTime    time.Time         `json:"end_time"`
	Attributes map[string]string `json:"attributes"`
	StatusCode int               `json:"status_code"`
	Error      string            `json:"error,omitempty"`
}

// ── Collector ─────────────────────────────────────────────────────────────────

// Collector is the telemetry pipeline manager.
type Collector struct {
	cfg     config.CollectorConfig
	metrics *metrics.Registry
	log     *zap.Logger

	logCh  chan *LogEntry
	spanCh chan *Span

	processors []Processor
	exporters  []Exporter
	mu         sync.RWMutex
}

// Processor transforms telemetry data in place.
type Processor interface {
	Name() string
	ProcessLog(entry *LogEntry) (*LogEntry, error)
	ProcessSpan(span *Span) (*Span, error)
}

// Exporter sends telemetry to an external backend.
type Exporter interface {
	Name() string
	ExportLogs(ctx context.Context, batch []*LogEntry) error
	ExportMetrics(ctx context.Context, batch []*MetricPoint) error
	ExportSpans(ctx context.Context, batch []*Span) error
}

// New creates a fully configured collector pipeline.
func New(cfg config.CollectorConfig, reg *metrics.Registry, log *zap.Logger) (*Collector, error) {
	c := &Collector{
		cfg:     cfg,
		metrics: reg,
		log:     log,
		logCh:   make(chan *LogEntry, cfg.BufferSize),
		spanCh:  make(chan *Span, cfg.BufferSize),
	}

	// ── Processors ───────────────────────────────────────────────
	if cfg.Processors.Redaction.Enabled {
		c.processors = append(c.processors, NewRedactionProcessor(cfg.Processors.Redaction))
	}
	if cfg.Processors.Enrichment.Enabled {
		c.processors = append(c.processors, NewEnrichmentProcessor(cfg.Processors.Enrichment))
	}

	// ── Exporters ────────────────────────────────────────────────
	if cfg.Exporters.Loki.Enabled {
		loki, err := NewLokiExporter(cfg.Exporters.Loki, log)
		if err != nil {
			return nil, fmt.Errorf("loki exporter: %w", err)
		}
		c.exporters = append(c.exporters, loki)
	}
	if cfg.Exporters.Tempo.Enabled {
		tempo, err := NewTempoExporter(cfg.Exporters.Tempo, log)
		if err != nil {
			return nil, fmt.Errorf("tempo exporter: %w", err)
		}
		c.exporters = append(c.exporters, tempo)
	}
	if cfg.Exporters.Elasticsearch.Enabled {
		es, err := NewElasticsearchExporter(cfg.Exporters.Elasticsearch, log)
		if err != nil {
			return nil, fmt.Errorf("elasticsearch exporter: %w", err)
		}
		c.exporters = append(c.exporters, es)
	}

	log.Info("collector pipeline ready",
		zap.Int("processors", len(c.processors)),
		zap.Int("exporters", len(c.exporters)),
	)
	return c, nil
}

// Run starts all ingestion sources and the flush loop.
func (c *Collector) Run(ctx context.Context) error {
	var wg sync.WaitGroup

	// Log ingestion source(s)
	if c.cfg.LogIngestion.Enabled {
		for _, src := range c.cfg.LogIngestion.Sources {
			wg.Add(1)
			go func(source string) {
				defer wg.Done()
				c.runSource(ctx, source)
			}(src)
		}
	}

	// Flush loop
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.flushLoop(ctx)
	}()

	wg.Wait()
	return nil
}

// IngestLog is called by HTTP endpoints or internal sources.
func (c *Collector) IngestLog(entry *LogEntry) {
	select {
	case c.logCh <- entry:
		c.metrics.LogsIngested.WithLabelValues(entry.Source, entry.TenantID, entry.Level).Inc()
		c.metrics.LogBytesIngested.WithLabelValues(entry.Source, entry.TenantID).Add(float64(len(entry.Raw)))
	default:
		c.metrics.LogsDropped.WithLabelValues("buffer_full", entry.TenantID).Inc()
		c.log.Warn("log buffer full, dropping entry",
			zap.String("source", entry.Source),
			zap.String("tenant", entry.TenantID),
		)
	}
}

// IngestSpan is called when trace spans arrive.
func (c *Collector) IngestSpan(span *Span) {
	select {
	case c.spanCh <- span:
		c.metrics.SpansReceived.WithLabelValues(span.Service, span.TenantID).Inc()
	default:
		c.metrics.SpansDropped.WithLabelValues("buffer_full").Inc()
	}
}

// flushLoop collects batches from channels and fans out to exporters.
func (c *Collector) flushLoop(ctx context.Context) {
	ticker := time.NewTicker(c.cfg.FlushInterval)
	defer ticker.Stop()

	var logBatch []*LogEntry
	var spanBatch []*Span

	flush := func() {
		if len(logBatch) > 0 {
			c.exportLogs(ctx, logBatch)
			logBatch = logBatch[:0]
		}
		if len(spanBatch) > 0 {
			c.exportSpans(ctx, spanBatch)
			spanBatch = spanBatch[:0]
		}
	}

	for {
		select {
		case <-ctx.Done():
			flush()
			return

		case <-ticker.C:
			flush()

		case entry := <-c.logCh:
			processed := c.processLog(entry)
			if processed != nil {
				logBatch = append(logBatch, processed)
			}
			if len(logBatch) >= c.cfg.LogIngestion.MaxBatchSize {
				c.exportLogs(ctx, logBatch)
				logBatch = logBatch[:0]
			}

		case span := <-c.spanCh:
			processed := c.processSpan(span)
			if processed != nil {
				spanBatch = append(spanBatch, processed)
			}
			if len(spanBatch) >= 1000 {
				c.exportSpans(ctx, spanBatch)
				spanBatch = spanBatch[:0]
			}
		}
	}
}

func (c *Collector) processLog(entry *LogEntry) *LogEntry {
	for _, p := range c.processors {
		var err error
		entry, err = p.ProcessLog(entry)
		if err != nil {
			c.log.Warn("processor error", zap.String("processor", p.Name()), zap.Error(err))
			return nil
		}
		if entry == nil {
			return nil
		}
	}
	return entry
}

func (c *Collector) processSpan(span *Span) *Span {
	for _, p := range c.processors {
		var err error
		span, err = p.ProcessSpan(span)
		if err != nil {
			return nil
		}
		if span == nil {
			return nil
		}
	}
	return span
}

func (c *Collector) exportLogs(ctx context.Context, batch []*LogEntry) {
	for _, exp := range c.exporters {
		start := time.Now()
		if err := exp.ExportLogs(ctx, batch); err != nil {
			c.metrics.ExportBatchErrors.WithLabelValues(exp.Name(), "export_error").Inc()
			c.log.Error("log export failed", zap.String("exporter", exp.Name()), zap.Error(err))
		} else {
			c.metrics.ExportBatchTotal.WithLabelValues(exp.Name(), "").Inc()
		}
		c.metrics.ExportBatchLatency.WithLabelValues(exp.Name()).Observe(time.Since(start).Seconds())
	}
}

func (c *Collector) exportSpans(ctx context.Context, batch []*Span) {
	for _, exp := range c.exporters {
		if err := exp.ExportSpans(ctx, batch); err != nil {
			c.log.Error("span export failed", zap.String("exporter", exp.Name()), zap.Error(err))
		}
	}
}

// runSource handles a named ingestion source. Real implementations would start
// a Kafka consumer, syslog listener, etc.
func (c *Collector) runSource(ctx context.Context, source string) {
	c.log.Info("starting log source", zap.String("source", source))
	switch source {
	case "kafka":
		c.runKafkaSource(ctx)
	case "http":
		// HTTP sources come in via the router
	case "syslog":
		c.runSyslogSource(ctx)
	default:
		c.log.Warn("unknown source", zap.String("source", source))
	}
}

func (c *Collector) runKafkaSource(ctx context.Context) {
	// Kafka consumer loop — production would use segmentio/kafka-go or confluent-kafka-go
	c.log.Info("kafka source running",
		zap.Strings("brokers", c.cfg.LogIngestion.KafkaBrokers),
		zap.Strings("topics", c.cfg.LogIngestion.KafkaTopics),
	)
	<-ctx.Done()
}

func (c *Collector) runSyslogSource(ctx context.Context) {
	c.log.Info("syslog source running")
	<-ctx.Done()
}
