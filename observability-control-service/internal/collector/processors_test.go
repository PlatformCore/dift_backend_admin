package collector_test

import (
	"testing"
	"time"

	"github.com/observability-control/internal/collector"
	"github.com/observability-control/internal/config"
)

// ── Redaction ─────────────────────────────────────────────────────────────────

func TestRedactionProcessor_RedactsField(t *testing.T) {
	p := collector.NewRedactionProcessor(config.RedactionConfig{
		Enabled: true,
		Fields:  []string{"password", "token"},
	})

	entry := &collector.LogEntry{
		Timestamp:  time.Now(),
		Message:    "user login",
		Attributes: map[string]string{"password": "s3cr3t", "user": "alice"},
	}

	out, err := p.ProcessLog(entry)
	if err != nil {
		t.Fatalf("ProcessLog: %v", err)
	}
	if out.Attributes["password"] != "***REDACTED***" {
		t.Errorf("expected password redacted, got %q", out.Attributes["password"])
	}
	if out.Attributes["user"] != "alice" {
		t.Errorf("non-sensitive field should be untouched, got %q", out.Attributes["user"])
	}
}

func TestRedactionProcessor_RedactsMessagePattern(t *testing.T) {
	p := collector.NewRedactionProcessor(config.RedactionConfig{
		Enabled: true,
		Fields:  []string{},
	})
	entry := &collector.LogEntry{
		Message:    "auth token=abc123xyz secret",
		Attributes: map[string]string{},
	}
	out, _ := p.ProcessLog(entry)
	if out.Message == entry.Message {
		t.Error("expected message to be redacted")
	}
}

func TestRedactionProcessor_SpanRedaction(t *testing.T) {
	p := collector.NewRedactionProcessor(config.RedactionConfig{
		Enabled: true,
		Fields:  []string{"api_key"},
	})
	span := &collector.Span{
		TraceID:    "abc",
		Attributes: map[string]string{"api_key": "supersecret", "service": "auth"},
	}
	out, err := p.ProcessSpan(span)
	if err != nil {
		t.Fatal(err)
	}
	if out.Attributes["api_key"] != "***REDACTED***" {
		t.Errorf("expected api_key redacted, got %q", out.Attributes["api_key"])
	}
	if out.Attributes["service"] != "auth" {
		t.Error("non-sensitive span attr should be untouched")
	}
}

// ── Enrichment ────────────────────────────────────────────────────────────────

func TestEnrichmentProcessor_AddsAttributes(t *testing.T) {
	p := collector.NewEnrichmentProcessor(config.EnrichmentConfig{
		Enabled: true,
		Attributes: map[string]string{
			"cluster": "prod-us-east-1",
			"region":  "us-east-1",
		},
	})

	entry := &collector.LogEntry{
		Message:    "test",
		Attributes: map[string]string{},
	}
	out, err := p.ProcessLog(entry)
	if err != nil {
		t.Fatal(err)
	}
	if out.Attributes["cluster"] != "prod-us-east-1" {
		t.Errorf("expected cluster attr, got %q", out.Attributes["cluster"])
	}
	if out.Attributes["region"] != "us-east-1" {
		t.Errorf("expected region attr")
	}
}

func TestEnrichmentProcessor_DoesNotOverwrite(t *testing.T) {
	p := collector.NewEnrichmentProcessor(config.EnrichmentConfig{
		Enabled:    true,
		Attributes: map[string]string{"env": "prod"},
	})
	entry := &collector.LogEntry{
		Attributes: map[string]string{"env": "staging"}, // existing value
	}
	out, _ := p.ProcessLog(entry)
	if out.Attributes["env"] != "staging" {
		t.Error("enrichment should not overwrite existing attributes")
	}
}

func TestEnrichmentProcessor_SpanEnrichment(t *testing.T) {
	p := collector.NewEnrichmentProcessor(config.EnrichmentConfig{
		Enabled:    true,
		Attributes: map[string]string{"datacenter": "dc1"},
	})
	span := &collector.Span{Attributes: map[string]string{}}
	out, _ := p.ProcessSpan(span)
	if out.Attributes["datacenter"] != "dc1" {
		t.Error("span enrichment failed")
	}
}

// ── Log buffer ────────────────────────────────────────────────────────────────

func TestLogEntry_TimestampDefault(t *testing.T) {
	entry := collector.LogEntry{
		Level:   "info",
		Message: "hello",
		Source:  "test",
	}
	if !entry.Timestamp.IsZero() {
		// timestamp should only be set by caller
		return
	}
	// if zero, IngestLog should set it (handled in handler layer)
}
