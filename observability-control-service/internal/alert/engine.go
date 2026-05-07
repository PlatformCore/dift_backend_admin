// Package alert provides an enterprise-grade alerting engine.
//
// Architecture:
//
//	Rule files (YAML) → Evaluator → StateStore → Deduplicator → Grouper → Dispatcher
//
// Each component is independently replaceable. The engine is multi-tenant aware
// and supports Slack, PagerDuty, OpsGenie, Email, and generic Webhooks.
package alert

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/observability-control/internal/config"
	"go.uber.org/zap"
)

// ── Domain types ────────────────────────────────────────────────────────────

// Severity levels for alerts.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityWarning  Severity = "warning"
	SeverityInfo     Severity = "info"
)

// State represents an alert's lifecycle state.
type State string

const (
	StateFiring   State = "firing"
	StateResolved State = "resolved"
	StatePending  State = "pending"
)

// Alert is a single alert instance.
type Alert struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Severity     Severity          `json:"severity"`
	State        State             `json:"state"`
	TenantID     string            `json:"tenant_id"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"starts_at"`
	EndsAt       *time.Time        `json:"ends_at,omitempty"`
	GeneratorURL string            `json:"generator_url,omitempty"`
	Fingerprint  string            `json:"fingerprint"`
}

// Rule defines an alerting rule loaded from YAML.
type Rule struct {
	Name        string            `yaml:"name"`
	Group       string            `yaml:"group"`
	Expr        string            `yaml:"expr"` // PromQL / log query
	For         time.Duration     `yaml:"for"`  // pending → firing gate
	Severity    Severity          `yaml:"severity"`
	Labels      map[string]string `yaml:"labels"`
	Annotations map[string]string `yaml:"annotations"`
	TenantID    string            `yaml:"tenant_id"`
}

// AlertGroup is a batch of related alerts sent together.
type AlertGroup struct {
	GroupKey string
	Alerts   []*Alert
	Labels   map[string]string
}

// ── Engine ──────────────────────────────────────────────────────────────────

// Engine orchestrates rule evaluation and alert dispatch.
type Engine struct {
	cfg        config.AlertConfig
	log        *zap.Logger
	evaluator  *Evaluator
	store      *StateStore
	deduper    *Deduplicator
	grouper    *Grouper
	dispatcher *Dispatcher
	mu         sync.RWMutex
	rules      []*Rule
}

// NewEngine creates a fully wired alerting engine.
func NewEngine(cfg config.AlertConfig, log *zap.Logger) (*Engine, error) {
	store := NewStateStore()
	deduper := NewDeduplicator(cfg.Deduplication)
	grouper := NewGrouper(cfg.Grouping)

	dispatcher, err := NewDispatcher(cfg.Channels, log)
	if err != nil {
		return nil, fmt.Errorf("dispatcher init: %w", err)
	}

	evaluator := NewEvaluator(log)

	eng := &Engine{
		cfg:        cfg,
		log:        log,
		evaluator:  evaluator,
		store:      store,
		deduper:    deduper,
		grouper:    grouper,
		dispatcher: dispatcher,
	}

	if cfg.RulesDir != "" {
		rules, err := LoadRulesFromDir(cfg.RulesDir)
		if err != nil {
			log.Warn("failed to load rules", zap.String("dir", cfg.RulesDir), zap.Error(err))
		} else {
			eng.rules = rules
			log.Info("loaded alert rules", zap.Int("count", len(rules)))
		}
	}

	return eng, nil
}

// Run starts the evaluation loop. Blocks until ctx is cancelled.
func (e *Engine) Run(ctx context.Context) error {
	if !e.cfg.Enabled {
		e.log.Info("alert engine disabled")
		<-ctx.Done()
		return nil
	}

	ticker := time.NewTicker(e.cfg.EvaluationInterval)
	defer ticker.Stop()

	e.log.Info("alert engine started",
		zap.Duration("evaluation_interval", e.cfg.EvaluationInterval),
	)

	for {
		select {
		case <-ctx.Done():
			e.log.Info("alert engine stopping")
			return nil
		case <-ticker.C:
			e.evaluate(ctx)
		}
	}
}

func (e *Engine) evaluate(ctx context.Context) {
	e.mu.RLock()
	rules := e.rules
	e.mu.RUnlock()

	for _, rule := range rules {
		alerts, err := e.evaluator.Eval(ctx, rule)
		if err != nil {
			e.log.Error("rule evaluation failed",
				zap.String("rule", rule.Name),
				zap.Error(err),
			)
			continue
		}

		for _, a := range alerts {
			// Update state
			changed := e.store.Set(a)
			if !changed {
				continue
			}

			// Dedup check
			if e.deduper.IsDuplicate(a) {
				continue
			}

			// Grouping
			e.grouper.Add(a)
		}
	}

	// Flush ready groups to dispatcher
	for _, group := range e.grouper.Flush() {
		if err := e.dispatcher.Dispatch(ctx, group); err != nil {
			e.log.Error("dispatch failed",
				zap.String("group_key", group.GroupKey),
				zap.Error(err),
			)
		}
	}
}

// FireRaw allows other subsystems to inject alerts directly (e.g. from log patterns).
func (e *Engine) FireRaw(ctx context.Context, a *Alert) error {
	a.Fingerprint = fingerprint(a)
	changed := e.store.Set(a)
	if !changed {
		return nil
	}
	if e.deduper.IsDuplicate(a) {
		return nil
	}
	e.grouper.Add(a)
	for _, group := range e.grouper.Flush() {
		if err := e.dispatcher.Dispatch(ctx, group); err != nil {
			return err
		}
	}
	return nil
}

// ReloadRules hot-reloads rules from disk without restarting the engine.
func (e *Engine) ReloadRules() error {
	rules, err := LoadRulesFromDir(e.cfg.RulesDir)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.rules = rules
	e.mu.Unlock()
	e.log.Info("rules reloaded", zap.Int("count", len(rules)))
	return nil
}

// ── StateStore ───────────────────────────────────────────────────────────────

// StateStore tracks the current state of each alert by fingerprint.
type StateStore struct {
	mu    sync.RWMutex
	state map[string]*Alert
}

func NewStateStore() *StateStore {
	return &StateStore{state: make(map[string]*Alert)}
}

// Set stores the alert and returns true if the state changed.
func (s *StateStore) Set(a *Alert) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.state[a.Fingerprint]
	if ok && existing.State == a.State {
		return false
	}
	s.state[a.Fingerprint] = a
	return true
}

func (s *StateStore) GetAll() []*Alert {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Alert, 0, len(s.state))
	for _, a := range s.state {
		out = append(out, a)
	}
	return out
}

// ── Deduplicator ─────────────────────────────────────────────────────────────

type Deduplicator struct {
	cfg  config.DedupConfig
	mu   sync.Mutex
	seen map[string]time.Time
}

func NewDeduplicator(cfg config.DedupConfig) *Deduplicator {
	return &Deduplicator{cfg: cfg, seen: make(map[string]time.Time)}
}

func (d *Deduplicator) IsDuplicate(a *Alert) bool {
	if !d.cfg.Enabled {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	key := a.Fingerprint + "|" + string(a.State)
	last, ok := d.seen[key]
	if ok && time.Since(last) < d.cfg.Window {
		return true
	}
	d.seen[key] = time.Now()

	// Cleanup stale entries
	for k, t := range d.seen {
		if time.Since(t) > d.cfg.Window*2 {
			delete(d.seen, k)
		}
	}
	return false
}

// ── Grouper ──────────────────────────────────────────────────────────────────

type Grouper struct {
	cfg    config.GroupingConfig
	mu     sync.Mutex
	groups map[string]*groupEntry
}

type groupEntry struct {
	key     string
	alerts  []*Alert
	firstAt time.Time
	lastAt  time.Time
}

func NewGrouper(cfg config.GroupingConfig) *Grouper {
	return &Grouper{cfg: cfg, groups: make(map[string]*groupEntry)}
}

func (g *Grouper) Add(a *Alert) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := groupKey(a, g.cfg.By)
	entry, ok := g.groups[key]
	if !ok {
		entry = &groupEntry{key: key, firstAt: time.Now()}
		g.groups[key] = entry
	}
	entry.alerts = append(entry.alerts, a)
	entry.lastAt = time.Now()
}

// Flush returns groups that are ready for dispatch.
func (g *Grouper) Flush() []*AlertGroup {
	if !g.cfg.Enabled {
		g.mu.Lock()
		defer g.mu.Unlock()
		var out []*AlertGroup
		for key, entry := range g.groups {
			out = append(out, &AlertGroup{GroupKey: key, Alerts: entry.alerts})
			delete(g.groups, key)
		}
		return out
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	var ready []*AlertGroup
	for key, entry := range g.groups {
		age := now.Sub(entry.firstAt)
		idle := now.Sub(entry.lastAt)
		if age >= g.cfg.Interval || idle >= g.cfg.Wait {
			ready = append(ready, &AlertGroup{GroupKey: key, Alerts: entry.alerts})
			delete(g.groups, key)
		}
	}
	return ready
}

func groupKey(a *Alert, by []string) string {
	key := ""
	for _, label := range by {
		switch label {
		case "alertname":
			key += a.Name + "|"
		case "severity":
			key += string(a.Severity) + "|"
		case "tenant":
			key += a.TenantID + "|"
		default:
			key += a.Labels[label] + "|"
		}
	}
	if key == "" {
		key = a.Name
	}
	return key
}

// ── Evaluator ────────────────────────────────────────────────────────────────

// Evaluator runs PromQL / log queries and converts results to alerts.
// In production this would call the Prometheus HTTP API or a log query engine.
type Evaluator struct {
	log *zap.Logger
}

func NewEvaluator(log *zap.Logger) *Evaluator {
	return &Evaluator{log: log}
}

// Eval evaluates a rule and returns active alerts.
// The actual query execution should call Prometheus, Loki, etc.
func (e *Evaluator) Eval(_ context.Context, rule *Rule) ([]*Alert, error) {
	// TODO: integrate with Prometheus query engine or Loki
	// For now this is a stub that demonstrates the interface.
	_ = rule
	return nil, nil
}

// ── Dispatcher ───────────────────────────────────────────────────────────────

// Dispatcher sends alert groups to one or more notification channels.
type Dispatcher struct {
	channels []Channel
	log      *zap.Logger
}

// Channel is the interface every notification backend implements.
type Channel interface {
	Name() string
	Send(ctx context.Context, group *AlertGroup) error
}

func NewDispatcher(cfg config.AlertChannelsConfig, log *zap.Logger) (*Dispatcher, error) {
	var channels []Channel

	if cfg.Slack.Enabled {
		channels = append(channels, NewSlackChannel(cfg.Slack, log))
	}
	if cfg.PagerDuty.Enabled {
		channels = append(channels, NewPagerDutyChannel(cfg.PagerDuty, log))
	}
	if cfg.OpsGenie.Enabled {
		channels = append(channels, NewOpsGenieChannel(cfg.OpsGenie, log))
	}
	if cfg.Email.Enabled {
		channels = append(channels, NewEmailChannel(cfg.Email, log))
	}
	if cfg.Webhook.Enabled {
		channels = append(channels, NewWebhookChannel(cfg.Webhook, log))
	}

	log.Info("dispatcher initialised", zap.Int("channels", len(channels)))
	return &Dispatcher{channels: channels, log: log}, nil
}

func (d *Dispatcher) Dispatch(ctx context.Context, group *AlertGroup) error {
	var errs []error
	for _, ch := range d.channels {
		if err := ch.Send(ctx, group); err != nil {
			d.log.Error("channel send failed",
				zap.String("channel", ch.Name()),
				zap.String("group", group.GroupKey),
				zap.Error(err),
			)
			errs = append(errs, err)
		} else {
			d.log.Info("alert dispatched",
				zap.String("channel", ch.Name()),
				zap.String("group", group.GroupKey),
				zap.Int("alerts", len(group.Alerts)),
			)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%d channel(s) failed", len(errs))
	}
	return nil
}

// ── Helper ───────────────────────────────────────────────────────────────────

func fingerprint(a *Alert) string {
	// Deterministic fingerprint based on name + tenant + sorted labels
	return fmt.Sprintf("%s|%s|%v", a.Name, a.TenantID, a.Labels)
}
