// Package circuitbreaker implements a per-provider circuit breaker
// that wraps any storage.Adapter and prevents cascading failures.
package circuitbreaker

import (
	"context"
	"fmt"
	"sync"
	"time"

	stor "github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

// State represents the circuit breaker state machine.
type State int

const (
	StateClosed   State = iota // normal — requests flow through
	StateOpen                  // tripped — requests fail fast
	StateHalfOpen              // probing — one request allowed through
)

func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

// Config controls circuit breaker behaviour.
type Config struct {
	// How many consecutive failures before opening the circuit.
	FailureThreshold int
	// How long to stay open before transitioning to half-open.
	OpenTimeout time.Duration
	// How many successes in half-open before closing again.
	HalfOpenSuccessThreshold int
}

func DefaultConfig() Config {
	return Config{
		FailureThreshold:         5,
		OpenTimeout:              30 * time.Second,
		HalfOpenSuccessThreshold: 2,
	}
}

// Breaker is a thread-safe circuit breaker.
type Breaker struct {
	mu            sync.Mutex
	state         State
	failures      int
	successes     int
	lastFailure   time.Time
	cfg           Config
	providerName  string
	onStateChange func(from, to State, provider string)
}

func New(providerName string, cfg Config) *Breaker {
	return &Breaker{
		state:        StateClosed,
		cfg:          cfg,
		providerName: providerName,
	}
}

// OnStateChange registers a callback invoked on state transitions.
func (b *Breaker) OnStateChange(fn func(from, to State, provider string)) {
	b.onStateChange = fn
}

// Execute runs fn through the circuit breaker.
func (b *Breaker) Execute(fn func() error) error {
	if err := b.allow(); err != nil {
		return err
	}
	err := fn()
	b.record(err)
	return err
}

func (b *Breaker) allow() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case StateClosed:
		return nil
	case StateOpen:
		if time.Since(b.lastFailure) >= b.cfg.OpenTimeout {
			b.transition(StateHalfOpen)
			return nil
		}
		return pkgerrors.Errorf(pkgerrors.CodeStorageError,
			"circuit breaker open for %s (retry after %s)",
			b.providerName,
			b.cfg.OpenTimeout-time.Since(b.lastFailure))
	case StateHalfOpen:
		return nil
	}
	return nil
}

func (b *Breaker) record(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err != nil {
		b.failures++
		b.successes = 0
		b.lastFailure = time.Now()

		switch b.state {
		case StateClosed:
			if b.failures >= b.cfg.FailureThreshold {
				b.transition(StateOpen)
			}
		case StateHalfOpen:
			b.transition(StateOpen)
		}
		return
	}

	// Success
	b.failures = 0
	b.successes++
	if b.state == StateHalfOpen && b.successes >= b.cfg.HalfOpenSuccessThreshold {
		b.transition(StateClosed)
	}
}

func (b *Breaker) transition(to State) {
	from := b.state
	b.state = to
	b.successes = 0
	if b.onStateChange != nil {
		go b.onStateChange(from, to, b.providerName)
	}
}

func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

// ─────────────────────────────────────────────────────────────────────────────
// ADAPTER WRAPPER
// ─────────────────────────────────────────────────────────────────────────────

// AdapterWithBreaker wraps a storage.Adapter with circuit breaker protection.
type AdapterWithBreaker struct {
	inner   stor.Adapter
	breaker *Breaker
}

func WrapAdapter(inner stor.Adapter, cfg Config) *AdapterWithBreaker {
	b := New(string(inner.Provider()), cfg)
	b.OnStateChange(func(from, to State, provider string) {
		fmt.Printf("[circuit-breaker] %s: %s → %s\n", provider, from, to)
	})
	return &AdapterWithBreaker{inner: inner, breaker: b}
}

func (a *AdapterWithBreaker) Provider() stor.Provider     { return a.inner.Provider() }
func (a *AdapterWithBreaker) PublicURL(key string) string { return a.inner.PublicURL(key) }
func (a *AdapterWithBreaker) Close() error                { return a.inner.Close() }
func (a *AdapterWithBreaker) Ping(ctx context.Context) error {
	return a.breaker.Execute(func() error { return a.inner.Ping(ctx) })
}

func (a *AdapterWithBreaker) PutObject(ctx context.Context, req stor.PutObjectRequest) (*stor.PutObjectResult, error) {
	var result *stor.PutObjectResult
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.PutObject(ctx, req)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) GetObject(ctx context.Context, key string) (*stor.GetObjectResult, error) {
	var result *stor.GetObjectResult
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.GetObject(ctx, key)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) DeleteObject(ctx context.Context, key string) error {
	return a.breaker.Execute(func() error { return a.inner.DeleteObject(ctx, key) })
}

func (a *AdapterWithBreaker) DeleteObjects(ctx context.Context, keys []string) error {
	return a.breaker.Execute(func() error { return a.inner.DeleteObjects(ctx, keys) })
}

func (a *AdapterWithBreaker) HeadObject(ctx context.Context, key string) (*stor.ObjectMeta, error) {
	var result *stor.ObjectMeta
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.HeadObject(ctx, key)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) Exists(ctx context.Context, key string) (bool, error) {
	var result bool
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.Exists(ctx, key)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) CopyObject(ctx context.Context, src, dst string) error {
	return a.breaker.Execute(func() error { return a.inner.CopyObject(ctx, src, dst) })
}

func (a *AdapterWithBreaker) ListObjects(ctx context.Context, req stor.ListRequest) (*stor.ListResult, error) {
	var result *stor.ListResult
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.ListObjects(ctx, req)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	var result string
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.PresignGetURL(ctx, key, expiry)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) PresignPutURL(ctx context.Context, key, ct string, cl int64, expiry time.Duration) (string, error) {
	var result string
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.PresignPutURL(ctx, key, ct, cl, expiry)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	var result string
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.PresignDeleteURL(ctx, key, expiry)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) CreateMultipartUpload(ctx context.Context, req stor.CreateMultipartRequest) (*stor.MultipartUpload, error) {
	var result *stor.MultipartUpload
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.CreateMultipartUpload(ctx, req)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) UploadPart(ctx context.Context, req stor.UploadPartRequest) (*stor.UploadPartResult, error) {
	var result *stor.UploadPartResult
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.UploadPart(ctx, req)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) CompleteMultipartUpload(ctx context.Context, req stor.CompleteMultipartRequest) (*stor.PutObjectResult, error) {
	var result *stor.PutObjectResult
	err := a.breaker.Execute(func() error {
		var e error
		result, e = a.inner.CompleteMultipartUpload(ctx, req)
		return e
	})
	return result, err
}

func (a *AdapterWithBreaker) AbortMultipartUpload(ctx context.Context, uploadID, key string) error {
	return a.breaker.Execute(func() error { return a.inner.AbortMultipartUpload(ctx, uploadID, key) })
}
