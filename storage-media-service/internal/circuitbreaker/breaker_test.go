package circuitbreaker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yourorg/storage-media-service/internal/circuitbreaker"
)

var errTransient = errors.New("transient error")

func TestBreakerClosedToOpen(t *testing.T) {
	cfg := circuitbreaker.Config{
		FailureThreshold:         3,
		OpenTimeout:              100 * time.Millisecond,
		HalfOpenSuccessThreshold: 1,
	}
	b := circuitbreaker.New("test", cfg)

	for i := 0; i < 3; i++ {
		_ = b.Execute(func() error { return errTransient })
	}

	if b.State() != circuitbreaker.StateOpen {
		t.Fatalf("expected StateOpen after 3 failures, got %s", b.State())
	}
}

func TestBreakerOpenFastFail(t *testing.T) {
	cfg := circuitbreaker.Config{
		FailureThreshold:         1,
		OpenTimeout:              200 * time.Millisecond,
		HalfOpenSuccessThreshold: 1,
	}
	b := circuitbreaker.New("test", cfg)
	_ = b.Execute(func() error { return errTransient })

	err := b.Execute(func() error { return nil })
	if err == nil {
		t.Fatal("expected fast-fail error in open state")
	}
}

func TestBreakerHalfOpenRecovery(t *testing.T) {
	cfg := circuitbreaker.Config{
		FailureThreshold:         1,
		OpenTimeout:              50 * time.Millisecond,
		HalfOpenSuccessThreshold: 1,
	}
	b := circuitbreaker.New("test", cfg)
	_ = b.Execute(func() error { return errTransient })

	time.Sleep(60 * time.Millisecond) // wait for open timeout

	err := b.Execute(func() error { return nil }) // probe succeeds
	if err != nil {
		t.Fatalf("expected nil in half-open probe, got %v", err)
	}
	if b.State() != circuitbreaker.StateClosed {
		t.Fatalf("expected StateClosed after successful probe, got %s", b.State())
	}
}

func TestBreakerSuccessKeepsClosed(t *testing.T) {
	b := circuitbreaker.New("test", circuitbreaker.DefaultConfig())
	for i := 0; i < 10; i++ {
		if err := b.Execute(func() error { return nil }); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if b.State() != circuitbreaker.StateClosed {
		t.Fatalf("expected StateClosed, got %s", b.State())
	}
}

func TestWrapAdapter(t *testing.T) {
	from circuitbreaker import WrapAdapter
	// Compile-only check that WrapAdapter returns an Adapter
	_ = context.Background()
	_ = WrapAdapter
}
