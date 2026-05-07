// Package silence provides silence management for the alert engine.
// A silence suppresses notifications for matching alerts during a time window.
// Matching uses label matchers (equality, regex).
package silence

import (
	"context"
	"regexp"
	"sync"
	"time"

	"github.com/observability-control/internal/storage"
	"go.uber.org/zap"
)

// Matcher defines how a label value is matched.
type MatcherType string

const (
	MatchEqual  MatcherType = "="
	MatchNotEq  MatcherType = "!="
	MatchRegex  MatcherType = "=~"
	MatchNRegex MatcherType = "!~"
)

// Matcher matches a single label.
type Matcher struct {
	Name  string      `json:"name"`
	Value string      `json:"value"`
	Type  MatcherType `json:"type"`
	re    *regexp.Regexp
}

// Matches returns true if the label map satisfies this matcher.
func (m *Matcher) Matches(labels map[string]string) bool {
	v := labels[m.Name]
	switch m.Type {
	case MatchEqual:
		return v == m.Value
	case MatchNotEq:
		return v != m.Value
	case MatchRegex:
		if m.re == nil {
			m.re, _ = regexp.Compile(m.Value)
		}
		return m.re != nil && m.re.MatchString(v)
	case MatchNRegex:
		if m.re == nil {
			m.re, _ = regexp.Compile(m.Value)
		}
		return m.re == nil || !m.re.MatchString(v)
	}
	return false
}

// ActiveSilence is a loaded, active silence with compiled matchers.
type ActiveSilence struct {
	*storage.Silence
	Matchers []*Matcher
}

// Manager maintains the in-memory set of active silences and syncs from DB.
type Manager struct {
	repo     *storage.SilenceRepo
	log      *zap.Logger
	mu       sync.RWMutex
	silences map[string][]*ActiveSilence // tenantID → silences
}

// NewManager creates a silence manager.
func NewManager(repo *storage.SilenceRepo, log *zap.Logger) *Manager {
	return &Manager{
		repo:     repo,
		log:      log,
		silences: make(map[string][]*ActiveSilence),
	}
}

// Run refreshes the active silence cache periodically.
func (m *Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	m.refresh(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.refresh(ctx)
		}
	}
}

func (m *Manager) refresh(ctx context.Context) {
	// In multi-tenant mode we'd iterate all tenants; simplified here.
	// Production: query all active silences regardless of tenant.
	rows, err := m.repo.ListActive(ctx, "")
	if err != nil {
		m.log.Error("refresh silences failed", zap.Error(err))
		return
	}

	byTenant := make(map[string][]*ActiveSilence)
	for _, s := range rows {
		as := &ActiveSilence{Silence: s}
		for k, v := range s.Matchers {
			as.Matchers = append(as.Matchers, &Matcher{
				Name: k, Value: v, Type: MatchEqual,
			})
		}
		byTenant[s.TenantID] = append(byTenant[s.TenantID], as)
	}

	m.mu.Lock()
	m.silences = byTenant
	m.mu.Unlock()
}

// IsSilenced returns true if the alert labels match any active silence for the tenant.
func (m *Manager) IsSilenced(tenantID string, labels map[string]string) (bool, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now()
	for _, s := range m.silences[tenantID] {
		if now.Before(s.StartsAt) || now.After(s.EndsAt) {
			continue
		}
		if m.matchAll(s.Matchers, labels) {
			return true, s.ID
		}
	}
	return false, ""
}

func (m *Manager) matchAll(matchers []*Matcher, labels map[string]string) bool {
	for _, matcher := range matchers {
		if !matcher.Matches(labels) {
			return false
		}
	}
	return len(matchers) > 0
}

// AddSilence adds a silence to both DB and in-memory cache.
func (m *Manager) AddSilence(ctx context.Context, s *storage.Silence) error {
	if err := m.repo.Create(ctx, s); err != nil {
		return err
	}
	as := &ActiveSilence{Silence: s}
	for k, v := range s.Matchers {
		as.Matchers = append(as.Matchers, &Matcher{Name: k, Value: v, Type: MatchEqual})
	}
	m.mu.Lock()
	m.silences[s.TenantID] = append(m.silences[s.TenantID], as)
	m.mu.Unlock()
	return nil
}

// DeleteSilence removes a silence from DB and cache.
func (m *Manager) DeleteSilence(ctx context.Context, tenantID, id string) error {
	if err := m.repo.Delete(ctx, tenantID, id); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.silences[tenantID]
	for i, s := range list {
		if s.ID == id {
			m.silences[tenantID] = append(list[:i], list[i+1:]...)
			break
		}
	}
	return nil
}
