package collector

import (
	"regexp"
	"strings"

	"github.com/observability-control/internal/config"
)

// ── Redaction processor ──────────────────────────────────────────────────────

// RedactionProcessor removes or masks sensitive fields from log entries and spans.
type RedactionProcessor struct {
	fields map[string]struct{}
	mask   string
}

// Patterns for common sensitive data
var sensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(password|passwd|pwd)\s*[:=]\s*\S+`),
	regexp.MustCompile(`(?i)(token|api_key|apikey|secret)\s*[:=]\s*\S+`),
	regexp.MustCompile(`\b(?:\d[ -]?){13,16}\b`),                               // credit card
	regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`), // email
}

func NewRedactionProcessor(cfg config.RedactionConfig) *RedactionProcessor {
	fields := make(map[string]struct{})
	for _, f := range cfg.Fields {
		fields[strings.ToLower(f)] = struct{}{}
	}
	return &RedactionProcessor{fields: fields, mask: "***REDACTED***"}
}

func (r *RedactionProcessor) Name() string { return "redaction" }

func (r *RedactionProcessor) ProcessLog(entry *LogEntry) (*LogEntry, error) {
	// Redact known sensitive attribute keys
	for k := range entry.Attributes {
		if _, ok := r.fields[strings.ToLower(k)]; ok {
			entry.Attributes[k] = r.mask
		}
	}
	// Redact from message body using regex
	entry.Message = r.redactString(entry.Message)
	return entry, nil
}

func (r *RedactionProcessor) ProcessSpan(span *Span) (*Span, error) {
	for k := range span.Attributes {
		if _, ok := r.fields[strings.ToLower(k)]; ok {
			span.Attributes[k] = r.mask
		}
	}
	return span, nil
}

func (r *RedactionProcessor) redactString(s string) string {
	for _, re := range sensitivePatterns {
		s = re.ReplaceAllStringFunc(s, func(match string) string {
			// Keep the key name, redact the value
			parts := regexp.MustCompile(`[:=]`).Split(match, 2)
			if len(parts) == 2 {
				return parts[0] + "=" + r.mask
			}
			return r.mask
		})
	}
	return s
}

// ── Enrichment processor ─────────────────────────────────────────────────────

// EnrichmentProcessor adds static attributes to every entry/span.
type EnrichmentProcessor struct {
	attrs map[string]string
}

func NewEnrichmentProcessor(cfg config.EnrichmentConfig) *EnrichmentProcessor {
	return &EnrichmentProcessor{attrs: cfg.Attributes}
}

func (e *EnrichmentProcessor) Name() string { return "enrichment" }

func (e *EnrichmentProcessor) ProcessLog(entry *LogEntry) (*LogEntry, error) {
	if entry.Attributes == nil {
		entry.Attributes = make(map[string]string)
	}
	for k, v := range e.attrs {
		if _, exists := entry.Attributes[k]; !exists {
			entry.Attributes[k] = v
		}
	}
	return entry, nil
}

func (e *EnrichmentProcessor) ProcessSpan(span *Span) (*Span, error) {
	if span.Attributes == nil {
		span.Attributes = make(map[string]string)
	}
	for k, v := range e.attrs {
		if _, exists := span.Attributes[k]; !exists {
			span.Attributes[k] = v
		}
	}
	return span, nil
}
