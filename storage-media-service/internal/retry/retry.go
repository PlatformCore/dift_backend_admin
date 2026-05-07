// Package retry provides exponential-backoff retry with jitter for storage calls.
package retry

import (
	"context"
	"errors"
	"math/rand"
	"time"

	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

// Config controls retry behaviour.
type Config struct {
	MaxAttempts     int
	InitialInterval time.Duration
	MaxInterval     time.Duration
	Multiplier      float64
	JitterFraction  float64 // 0–1, portion of interval added as random jitter
}

func DefaultConfig() Config {
	return Config{
		MaxAttempts:     4,
		InitialInterval: 200 * time.Millisecond,
		MaxInterval:     10 * time.Second,
		Multiplier:      2.0,
		JitterFraction:  0.3,
	}
}

// NonRetryable wraps an error so retry.Do will not retry it.
type NonRetryable struct{ Err error }

func (e *NonRetryable) Error() string { return e.Err.Error() }
func (e *NonRetryable) Unwrap() error { return e.Err }

// Permanent marks an error so it is never retried.
func Permanent(err error) error { return &NonRetryable{Err: err} }

// isRetryable returns false for 4xx-class errors that should not be retried.
func isRetryable(err error) bool {
	if err == nil {
		return false
	}
	var nr *NonRetryable
	if errors.As(err, &nr) {
		return false
	}
	// Don't retry input/auth errors
	code := pkgerrors.GetCode(err)
	switch code {
	case pkgerrors.CodeInvalidInput,
		pkgerrors.CodeUnauthorized,
		pkgerrors.CodeForbidden,
		pkgerrors.CodeNotFound,
		pkgerrors.CodeConflict:
		return false
	}
	return true
}

// Do calls fn up to cfg.MaxAttempts times, backing off between attempts.
// Returns the last error if all attempts fail.
func Do(ctx context.Context, cfg Config, fn func() error) error {
	var lastErr error
	interval := cfg.InitialInterval

	for attempt := 1; attempt <= cfg.MaxAttempts; attempt++ {
		lastErr = fn()
		if lastErr == nil {
			return nil
		}
		if !isRetryable(lastErr) {
			return lastErr
		}
		if attempt == cfg.MaxAttempts {
			break
		}

		// Compute jittered sleep
		jitter := time.Duration(rand.Float64() * float64(interval) * cfg.JitterFraction)
		sleep := interval + jitter
		if sleep > cfg.MaxInterval {
			sleep = cfg.MaxInterval
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sleep):
		}

		interval = time.Duration(float64(interval) * cfg.Multiplier)
		if interval > cfg.MaxInterval {
			interval = cfg.MaxInterval
		}
	}

	return lastErr
}

// DoWithResult is like Do but for functions that return a value.
func DoWithResult[T any](ctx context.Context, cfg Config, fn func() (T, error)) (T, error) {
	var (
		result  T
		lastErr error
	)
	err := Do(ctx, cfg, func() error {
		result, lastErr = fn()
		return lastErr
	})
	return result, err
}
