package retry_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yourorg/storage-media-service/internal/retry"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

func fastConfig() retry.Config {
	return retry.Config{
		MaxAttempts:     4,
		InitialInterval: 1 * time.Millisecond,
		MaxInterval:     5 * time.Millisecond,
		Multiplier:      2.0,
		JitterFraction:  0,
	}
}

func TestRetrySucceedsOnSecondAttempt(t *testing.T) {
	attempts := 0
	err := retry.Do(context.Background(), fastConfig(), func() error {
		attempts++
		if attempts < 2 {
			return errors.New("transient")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts)
	}
}

func TestRetryExhausted(t *testing.T) {
	attempts := 0
	err := retry.Do(context.Background(), fastConfig(), func() error {
		attempts++
		return errors.New("always fails")
	})
	if err == nil {
		t.Fatal("expected error after exhausting retries")
	}
	if attempts != 4 {
		t.Fatalf("expected 4 attempts, got %d", attempts)
	}
}

func TestRetryPermanentError(t *testing.T) {
	attempts := 0
	err := retry.Do(context.Background(), fastConfig(), func() error {
		attempts++
		return retry.Permanent(pkgerrors.New(pkgerrors.CodeInvalidInput, "bad input"))
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt for permanent error, got %d", attempts)
	}
}

func TestRetryNonRetryableCode(t *testing.T) {
	attempts := 0
	err := retry.Do(context.Background(), fastConfig(), func() error {
		attempts++
		return pkgerrors.New(pkgerrors.CodeNotFound, "not found")
	})
	if err == nil {
		t.Fatal("expected error")
	}
	// CodeNotFound should not be retried
	if attempts != 1 {
		t.Fatalf("expected 1 attempt for NotFound, got %d", attempts)
	}
}

func TestRetryContextCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	cfg := retry.Config{
		MaxAttempts:     10,
		InitialInterval: 20 * time.Millisecond,
		MaxInterval:     100 * time.Millisecond,
		Multiplier:      2.0,
	}

	attempts := 0
	err := retry.Do(ctx, cfg, func() error {
		attempts++
		return errors.New("transient")
	})
	if err == nil {
		t.Fatal("expected context error")
	}
	if attempts > 2 {
		t.Fatalf("expected context to cancel early, got %d attempts", attempts)
	}
}

func TestDoWithResult(t *testing.T) {
	result, err := retry.DoWithResult(context.Background(), fastConfig(), func() (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("expected success: %v", err)
	}
	if result != "ok" {
		t.Fatalf("expected 'ok', got %q", result)
	}
}
