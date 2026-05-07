// Package idempotency provides Redis-backed deduplication for webhook deliveries.
// Most providers retry on network errors; this layer ensures each unique
// delivery ID is processed exactly once within the configured window.
package idempotency

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"webhook-gateway/internal/metrics"

	"github.com/redis/go-redis/v9"
)

// ErrDuplicate is returned when the delivery ID has been seen before.
var ErrDuplicate = errors.New("duplicate webhook delivery")

// Store is the idempotency key store backed by Redis.
type Store struct {
	rdb    *redis.Client
	window time.Duration
	log    *slog.Logger
}

// New connects to Redis and returns a Store.
func New(addr, password string, db int, window time.Duration, log *slog.Logger) (*Store, error) {
	rdb := redis.NewClient(&redis.Options{
		Addr:         addr,
		Password:     password,
		DB:           db,
		DialTimeout:  3 * time.Second,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
		PoolSize:     20,
		MinIdleConns: 5,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := rdb.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis ping: %w", err)
	}

	log.Info("idempotency store connected", "addr", addr, "window", window)
	return &Store{rdb: rdb, window: window, log: log}, nil
}

// Check returns ErrDuplicate if this delivery has been seen, otherwise records it.
// The key is a SHA-256 hash of "<source>:<deliveryID>" to keep Redis keys compact.
func (s *Store) Check(ctx context.Context, source, deliveryID string) error {
	key := s.key(source, deliveryID)

	// SET key 1 NX EX <window> — atomic: set only if not exists
	ok, err := s.rdb.SetNX(ctx, key, "1", s.window).Result()
	if err != nil {
		// On Redis errors we fail open (allow the event through) to avoid
		// dropping legitimate webhooks due to infra issues.
		s.log.Warn("idempotency check failed, failing open",
			"error", err, "source", source, "delivery_id", deliveryID)
		return nil
	}

	if !ok {
		metrics.IdempotencyHits.WithLabelValues(source).Inc()
		return fmt.Errorf("%w: source=%s id=%s", ErrDuplicate, source, deliveryID)
	}

	return nil
}

// Revoke removes a key — useful when downstream processing fails and we want
// to allow a retry to be processed.
func (s *Store) Revoke(ctx context.Context, source, deliveryID string) error {
	return s.rdb.Del(ctx, s.key(source, deliveryID)).Err()
}

func (s *Store) Close() error {
	return s.rdb.Close()
}

func (s *Store) key(source, deliveryID string) string {
	h := sha256.Sum256([]byte(source + ":" + deliveryID))
	return fmt.Sprintf("whg:idem:%x", h[:16]) // 128-bit prefix is plenty
}
