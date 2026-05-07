package alert_test

import (
	"context"
	"testing"
	"time"

	"github.com/observability-control/internal/alert"
	"github.com/observability-control/internal/config"
	"go.uber.org/zap"
)

func testLogger() *zap.Logger {
	l, _ := zap.NewDevelopment()
	return l
}

func testAlertConfig() config.AlertConfig {
	return config.AlertConfig{
		Enabled:            true,
		EvaluationInterval: 1 * time.Second,
		RulesDir:           "",
		Deduplication: config.DedupConfig{
			Enabled: true,
			Window:  5 * time.Minute,
		},
		Grouping: config.GroupingConfig{
			Enabled:  false, // disable for test predictability
			Wait:     0,
			Interval: 0,
			By:       []string{"alertname"},
		},
		Channels: config.AlertChannelsConfig{}, // no channels in tests
	}
}

// ── StateStore ────────────────────────────────────────────────────────────────

func TestStateStore_SetNew(t *testing.T) {
	store := alert.NewStateStore()
	a := &alert.Alert{
		Name: "TestAlert", State: alert.StateFiring,
		Fingerprint: "fp1", TenantID: "t1",
	}
	changed := store.Set(a)
	if !changed {
		t.Fatal("expected changed=true for new alert")
	}
}

func TestStateStore_SetSameState(t *testing.T) {
	store := alert.NewStateStore()
	a := &alert.Alert{Name: "X", State: alert.StateFiring, Fingerprint: "fp2"}
	store.Set(a)
	changed := store.Set(a) // same state → no change
	if changed {
		t.Fatal("expected changed=false for same state")
	}
}

func TestStateStore_SetStateChange(t *testing.T) {
	store := alert.NewStateStore()
	a := &alert.Alert{Name: "X", State: alert.StateFiring, Fingerprint: "fp3"}
	store.Set(a)
	a2 := &alert.Alert{Name: "X", State: alert.StateResolved, Fingerprint: "fp3"}
	changed := store.Set(a2)
	if !changed {
		t.Fatal("expected changed=true when state changes firing→resolved")
	}
}

func TestStateStore_GetAll(t *testing.T) {
	store := alert.NewStateStore()
	for i := 0; i < 5; i++ {
		store.Set(&alert.Alert{
			Name: "Alert", State: alert.StateFiring,
			Fingerprint: string(rune('a' + i)),
		})
	}
	all := store.GetAll()
	if len(all) != 5 {
		t.Fatalf("expected 5 alerts, got %d", len(all))
	}
}

// ── Deduplicator ─────────────────────────────────────────────────────────────

func TestDeduplicator_NotDuplicate(t *testing.T) {
	d := alert.NewDeduplicator(config.DedupConfig{Enabled: true, Window: time.Minute})
	a := &alert.Alert{Name: "A", State: alert.StateFiring, Fingerprint: "fp-new"}
	if d.IsDuplicate(a) {
		t.Fatal("fresh alert should not be duplicate")
	}
}

func TestDeduplicator_Duplicate(t *testing.T) {
	d := alert.NewDeduplicator(config.DedupConfig{Enabled: true, Window: time.Minute})
	a := &alert.Alert{Name: "A", State: alert.StateFiring, Fingerprint: "fp-dup"}
	d.IsDuplicate(a) // first call registers it
	if !d.IsDuplicate(a) {
		t.Fatal("second call within window should be duplicate")
	}
}

func TestDeduplicator_Disabled(t *testing.T) {
	d := alert.NewDeduplicator(config.DedupConfig{Enabled: false})
	a := &alert.Alert{Fingerprint: "x", State: alert.StateFiring}
	d.IsDuplicate(a)
	if d.IsDuplicate(a) {
		t.Fatal("disabled deduplicator should never return true")
	}
}

// ── Grouper ───────────────────────────────────────────────────────────────────

func TestGrouper_FlushDisabled(t *testing.T) {
	g := alert.NewGrouper(config.GroupingConfig{Enabled: false})
	for i := 0; i < 3; i++ {
		g.Add(&alert.Alert{Name: "A", State: alert.StateFiring, Fingerprint: string(rune('a' + i))})
	}
	groups := g.Flush()
	total := 0
	for _, gr := range groups {
		total += len(gr.Alerts)
	}
	if total != 3 {
		t.Fatalf("expected 3 alerts across groups, got %d", total)
	}
}

func TestGrouper_GroupsByAlertName(t *testing.T) {
	g := alert.NewGrouper(config.GroupingConfig{
		Enabled: false,
		By:      []string{"alertname"},
	})
	g.Add(&alert.Alert{Name: "CPU", Fingerprint: "1"})
	g.Add(&alert.Alert{Name: "CPU", Fingerprint: "2"})
	g.Add(&alert.Alert{Name: "Mem", Fingerprint: "3"})
	groups := g.Flush()
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups (CPU, Mem), got %d", len(groups))
	}
}

// ── Engine.FireRaw ────────────────────────────────────────────────────────────

func TestEngine_FireRaw_NoChannels(t *testing.T) {
	eng, err := alert.NewEngine(testAlertConfig(), testLogger())
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	a := &alert.Alert{
		Name: "ManualAlert", Severity: alert.SeverityWarning,
		State: alert.StateFiring, TenantID: "default",
		StartsAt: time.Now(), Labels: map[string]string{"env": "test"},
	}
	if err := eng.FireRaw(context.Background(), a); err != nil {
		t.Fatalf("FireRaw: %v", err)
	}
}

func TestEngine_FireRaw_Dedup(t *testing.T) {
	eng, err := alert.NewEngine(testAlertConfig(), testLogger())
	if err != nil {
		t.Fatal(err)
	}
	a := &alert.Alert{
		Name: "DedupTest", State: alert.StateFiring,
		TenantID: "t1", Labels: map[string]string{},
		Annotations: map[string]string{},
		StartsAt:    time.Now(),
	}
	// First fire
	_ = eng.FireRaw(context.Background(), a)
	// Second fire with same fingerprint — should be deduped, no error
	if err := eng.FireRaw(context.Background(), a); err != nil {
		t.Fatalf("second FireRaw should not error: %v", err)
	}
}

// ── Severity helpers ──────────────────────────────────────────────────────────

func TestSeverityValues(t *testing.T) {
	cases := map[alert.Severity]string{
		alert.SeverityCritical: "critical",
		alert.SeverityWarning:  "warning",
		alert.SeverityInfo:     "info",
	}
	for sev, want := range cases {
		if string(sev) != want {
			t.Errorf("Severity %v = %q, want %q", sev, sev, want)
		}
	}
}
