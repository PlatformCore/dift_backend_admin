// Package circuitbreaker wraps the Publisher with a circuit breaker pattern.
// States: Closed → Open (on failure threshold) → Half-Open (probe) → Closed.
//
// This prevents the gateway from queueing up requests when NATS is unhealthy,
// returning 503 fast instead of letting goroutines pile up.
package circuitbreaker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"webhook-gateway/internal/publisher"

	"github.com/nats-io/nats.go"
)

// ErrOpen is returned when the circuit is open.
var ErrOpen = errors.New("circuit breaker open")

type state int

const (
	stateClosed   state = iota // normal operation
	stateOpen                  // failing fast
	stateHalfOpen              // probing
)

func (s state) String() string {
	return [...]string{"closed", "open", "half-open"}[s]
}

// Config tunes the circuit breaker.
type Config struct {
	MaxFailures  int           // failures in window before opening
	Window       time.Duration // sliding window for failure counting
	OpenDuration time.Duration // how long to stay open before probing
	MaxProbes    int           // concurrent probes allowed in half-open
}

func DefaultConfig() Config {
	return Config{
		MaxFailures:  5,
		Window:       10 * time.Second,
		OpenDuration: 15 * time.Second,
		MaxProbes:    1,
	}
}

// Breaker wraps a Publisher with circuit breaker logic.
type Breaker struct {
	inner  publisher.Publisher
	cfg    Config
	log    *slog.Logger
	mu     sync.Mutex
	state  state
	fails  []time.Time // timestamps of recent failures
	openAt time.Time
	probes int
}

// Wrap returns a Publisher that applies circuit breaker logic around inner.
func Wrap(inner publisher.Publisher, cfg Config, log *slog.Logger) publisher.Publisher {
	return &Breaker{
		inner: inner,
		cfg:   cfg,
		log:   log,
		state: stateClosed,
	}
}

func (b *Breaker) Publish(ctx context.Context, subject string, payload []byte, headers nats.Header) error {
	if err := b.allow(); err != nil {
		return err
	}

	err := b.inner.Publish(ctx, subject, payload, headers)
	b.record(err)
	return err
}

func (b *Breaker) Close() error { return b.inner.Close() }
func (b *Breaker) Ready() bool  { return b.inner.Ready() && b.currentState() == stateClosed }

// allow checks if a request should be let through.
func (b *Breaker) allow() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case stateClosed:
		return nil

	case stateOpen:
		if time.Since(b.openAt) >= b.cfg.OpenDuration {
			b.transition(stateHalfOpen)
			b.probes = 1
			return nil
		}
		return fmt.Errorf("%w: next probe in %s", ErrOpen,
			(b.cfg.OpenDuration - time.Since(b.openAt)).Truncate(time.Second))

	case stateHalfOpen:
		if b.probes < b.cfg.MaxProbes {
			b.probes++
			return nil
		}
		return fmt.Errorf("%w: half-open probe limit reached", ErrOpen)
	}
	return nil
}

// record updates state based on whether the call succeeded or failed.
func (b *Breaker) record(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err == nil {
		if b.state == stateHalfOpen {
			b.transition(stateClosed)
		}
		// In closed state, a success doesn't reset the failure window — we keep
		// counting failures within the window regardless of successes.
		return
	}

	// Failure path
	now := time.Now()
	cutoff := now.Add(-b.cfg.Window)

	// Evict old failures outside the sliding window
	fresh := b.fails[:0]
	for _, t := range b.fails {
		if t.After(cutoff) {
			fresh = append(fresh, t)
		}
	}
	b.fails = append(fresh, now)

	if b.state == stateHalfOpen || len(b.fails) >= b.cfg.MaxFailures {
		b.transition(stateOpen)
		b.openAt = now
	}
}

func (b *Breaker) transition(next state) {
	if b.state == next {
		return
	}
	b.log.Warn("circuit breaker state transition",
		"from", b.state.String(), "to", next.String())
	if next == stateClosed {
		b.fails = b.fails[:0]
		b.probes = 0
	}
	b.state = next
}

func (b *Breaker) currentState() state {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}
