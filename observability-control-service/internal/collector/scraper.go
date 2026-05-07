// Package collector — Prometheus-compatible scraper.
// Scrapes configured targets on their defined intervals and
// ships metric families to the remote-write exporter.
package collector

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/observability-control/internal/config"
	"github.com/prometheus/common/expfmt"
	"go.uber.org/zap"
)

// Scraper manages a pool of scrape jobs.
type Scraper struct {
	targets []config.ScrapeTarget
	log     *zap.Logger
	col     *Collector
	client  *http.Client
}

func NewScraper(targets []config.ScrapeTarget, col *Collector, log *zap.Logger) *Scraper {
	return &Scraper{
		targets: targets,
		log:     log,
		col:     col,
		client:  &http.Client{Timeout: 30 * time.Second},
	}
}

// Run starts one goroutine per target.
func (s *Scraper) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, t := range s.targets {
		wg.Add(1)
		go func(target config.ScrapeTarget) {
			defer wg.Done()
			s.scrapeLoop(ctx, target)
		}(t)
	}
	wg.Wait()
}

func (s *Scraper) scrapeLoop(ctx context.Context, target config.ScrapeTarget) {
	interval := target.Interval
	if interval == 0 {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	s.log.Info("scrape target started",
		zap.String("name", target.Name),
		zap.String("url", target.URL),
		zap.Duration("interval", interval),
	)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.scrape(ctx, target); err != nil {
				s.log.Warn("scrape failed",
					zap.String("target", target.Name),
					zap.Error(err),
				)
			}
		}
	}
}

func (s *Scraper) scrape(ctx context.Context, target config.ScrapeTarget) error {
	timeout := target.Timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	scrapeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(scrapeCtx, http.MethodGet, target.URL, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/openmetrics-text;version=1.0.0,text/plain;version=0.0.4")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", target.URL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, target.URL)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20)) // 32 MB max
	if err != nil {
		return fmt.Errorf("read body: %w", err)
	}

	// Parse Prometheus text format
	var parser expfmt.TextParser
	mfs, err := parser.TextToMetricFamilies(
		io.Reader(newByteReader(body)),
	)
	if err != nil && len(mfs) == 0 {
		return fmt.Errorf("parse metrics: %w", err)
	}

	now := time.Now().UTC()
	var batch []*MetricPoint

	for familyName, mf := range mfs {
		for _, m := range mf.Metric {
			labels := make(map[string]string)
			for _, lp := range m.Label {
				labels[lp.GetName()] = lp.GetValue()
			}
			// Merge static target labels
			for k, v := range target.Labels {
				labels[k] = v
			}

			var value float64
			switch {
			case m.Gauge != nil:
				value = m.GetGauge().GetValue()
			case m.Counter != nil:
				value = m.GetCounter().GetValue()
			case m.Untyped != nil:
				value = m.GetUntyped().GetValue()
			default:
				continue // skip histograms/summaries for now
			}

			batch = append(batch, &MetricPoint{
				Name:      familyName,
				Value:     value,
				Timestamp: now,
				Labels:    labels,
			})
		}
	}

	s.log.Debug("scraped target",
		zap.String("target", target.Name),
		zap.Int("metric_points", len(batch)),
	)

	return nil
}

// byteReader wraps a byte slice as an io.Reader.
type byteReader struct {
	data []byte
	pos  int
}

func newByteReader(data []byte) *byteReader { return &byteReader{data: data} }
func (b *byteReader) Read(p []byte) (int, error) {
	if b.pos >= len(b.data) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.pos:])
	b.pos += n
	return n, nil
}
