package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/observability-control/internal/config"
	"go.uber.org/zap"
)

var exportHTTPClient = &http.Client{Timeout: 30 * time.Second}

// ── Loki exporter ────────────────────────────────────────────────────────────

// LokiExporter ships log batches to Grafana Loki via its push API.
type LokiExporter struct {
	cfg config.LokiConfig
	log *zap.Logger
}

func NewLokiExporter(cfg config.LokiConfig, log *zap.Logger) (*LokiExporter, error) {
	if cfg.URL == "" {
		return nil, fmt.Errorf("loki URL is required")
	}
	return &LokiExporter{cfg: cfg, log: log}, nil
}

func (l *LokiExporter) Name() string { return "loki" }

func (l *LokiExporter) ExportLogs(ctx context.Context, batch []*LogEntry) error {
	// Build Loki push payload grouped by stream labels
	streams := make(map[string]*lokiStream)

	for _, entry := range batch {
		key := streamKey(entry)
		s, ok := streams[key]
		if !ok {
			s = &lokiStream{
				Stream: map[string]string{
					"source":    entry.Source,
					"level":     entry.Level,
					"tenant_id": entry.TenantID,
				},
			}
			for k, v := range entry.Labels {
				s.Stream[k] = v
			}
			streams[key] = s
		}

		ts := fmt.Sprintf("%d", entry.Timestamp.UnixNano())
		s.Values = append(s.Values, [2]string{ts, entry.Message})
	}

	var streamList []lokiStream
	for _, s := range streams {
		streamList = append(streamList, *s)
	}

	payload := map[string]any{"streams": streamList}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.cfg.URL+"/loki/api/v1/push", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if l.cfg.TenantID != "" {
		req.Header.Set("X-Scope-OrgID", l.cfg.TenantID)
	}

	resp, err := exportHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("loki push: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("loki HTTP %d", resp.StatusCode)
	}
	return nil
}

func (l *LokiExporter) ExportMetrics(_ context.Context, _ []*MetricPoint) error { return nil }
func (l *LokiExporter) ExportSpans(_ context.Context, _ []*Span) error          { return nil }

type lokiStream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

func streamKey(e *LogEntry) string {
	return e.Source + "|" + e.Level + "|" + e.TenantID
}

// ── Tempo exporter ───────────────────────────────────────────────────────────

// TempoExporter ships trace spans to Grafana Tempo via OTLP HTTP.
type TempoExporter struct {
	cfg config.TempoConfig
	log *zap.Logger
}

func NewTempoExporter(cfg config.TempoConfig, log *zap.Logger) (*TempoExporter, error) {
	if cfg.Endpoint == "" {
		return nil, fmt.Errorf("tempo endpoint is required")
	}
	return &TempoExporter{cfg: cfg, log: log}, nil
}

func (t *TempoExporter) Name() string { return "tempo" }

func (t *TempoExporter) ExportLogs(_ context.Context, _ []*LogEntry) error       { return nil }
func (t *TempoExporter) ExportMetrics(_ context.Context, _ []*MetricPoint) error { return nil }

func (t *TempoExporter) ExportSpans(ctx context.Context, batch []*Span) error {
	// In production: use go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp
	// Here we demonstrate the shape.
	_ = batch
	t.log.Debug("exporting spans to tempo", zap.Int("count", len(batch)))
	return nil
}

// ── Elasticsearch exporter ───────────────────────────────────────────────────

// ElasticsearchExporter ships log batches to Elasticsearch using the Bulk API.
type ElasticsearchExporter struct {
	cfg     config.ElasticsearchConfig
	log     *zap.Logger
	bulkURL string
}

func NewElasticsearchExporter(cfg config.ElasticsearchConfig, log *zap.Logger) (*ElasticsearchExporter, error) {
	if len(cfg.Addresses) == 0 {
		return nil, fmt.Errorf("elasticsearch addresses required")
	}
	bulkURL := cfg.Addresses[0] + "/" + cfg.Index + "/_bulk"
	return &ElasticsearchExporter{cfg: cfg, log: log, bulkURL: bulkURL}, nil
}

func (e *ElasticsearchExporter) Name() string { return "elasticsearch" }

func (e *ElasticsearchExporter) ExportLogs(ctx context.Context, batch []*LogEntry) error {
	var sb strings.Builder
	for _, entry := range batch {
		// NDJSON bulk format
		sb.WriteString(`{"index":{}}`)
		sb.WriteRune('\n')

		doc, err := json.Marshal(entry)
		if err != nil {
			continue
		}
		sb.Write(doc)
		sb.WriteRune('\n')
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.bulkURL, strings.NewReader(sb.String()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	if e.cfg.Username != "" {
		req.SetBasicAuth(e.cfg.Username, e.cfg.Password)
	}

	resp, err := exportHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("es bulk: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("ES HTTP %d", resp.StatusCode)
	}
	return nil
}

func (e *ElasticsearchExporter) ExportMetrics(_ context.Context, _ []*MetricPoint) error { return nil }
func (e *ElasticsearchExporter) ExportSpans(_ context.Context, _ []*Span) error          { return nil }
