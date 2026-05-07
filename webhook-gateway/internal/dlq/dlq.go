// Package dlq (Dead Letter Queue) stores webhook events that failed to publish
// to NATS so they can be inspected, retried, or discarded manually.
// Backed by a Redis sorted set, scored by timestamp.
package dlq

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"webhook-gateway/internal/event"

	"github.com/redis/go-redis/v9"
)

const (
	redisKey   = "whg:dlq"
	maxEntries = 10_000 // cap to prevent unbounded growth
)

// Entry wraps a failed event with failure metadata.
type Entry struct {
	Event    event.WebhookEvent `json:"event"`
	FailedAt time.Time          `json:"failed_at"`
	Reason   string             `json:"reason"`
	Attempts int                `json:"attempts"`
}

// Queue is the dead letter queue.
type Queue struct {
	rdb *redis.Client
	log *slog.Logger
}

// New returns a Queue connected to Redis.
func New(rdb *redis.Client, log *slog.Logger) *Queue {
	return &Queue{rdb: rdb, log: log}
}

// Push adds a failed event to the DLQ.
func (q *Queue) Push(ctx context.Context, evt event.WebhookEvent, reason string) error {
	entry := Entry{
		Event:    evt,
		FailedAt: time.Now().UTC(),
		Reason:   reason,
		Attempts: 1,
	}

	payload, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal dlq entry: %w", err)
	}

	score := float64(time.Now().UnixMilli())
	pipe := q.rdb.Pipeline()
	pipe.ZAdd(ctx, redisKey, redis.Z{Score: score, Member: payload})
	pipe.ZRemRangeByRank(ctx, redisKey, 0, -maxEntries-1) // trim oldest
	_, err = pipe.Exec(ctx)

	if err != nil {
		q.log.Error("dlq push failed", "error", err, "event_id", evt.ID)
		return fmt.Errorf("dlq push: %w", err)
	}

	q.log.Warn("event parked in dlq",
		"event_id", evt.ID,
		"source", evt.Source,
		"type", evt.Type,
		"reason", reason,
	)
	return nil
}

// Peek returns the oldest `limit` entries without removing them.
func (q *Queue) Peek(ctx context.Context, limit int) ([]Entry, error) {
	results, err := q.rdb.ZRangeWithScores(ctx, redisKey, 0, int64(limit-1)).Result()
	if err != nil {
		return nil, fmt.Errorf("dlq peek: %w", err)
	}
	return decodeEntries(results)
}

// Pop removes and returns the oldest `limit` entries.
func (q *Queue) Pop(ctx context.Context, limit int) ([]Entry, error) {
	results, err := q.rdb.ZPopMin(ctx, redisKey, int64(limit)).Result()
	if err != nil {
		return nil, fmt.Errorf("dlq pop: %w", err)
	}
	return decodeEntries(results)
}

// Count returns the number of entries currently in the DLQ.
func (q *Queue) Count(ctx context.Context) (int64, error) {
	return q.rdb.ZCard(ctx, redisKey).Result()
}

// Flush deletes all DLQ entries.
func (q *Queue) Flush(ctx context.Context) error {
	return q.rdb.Del(ctx, redisKey).Err()
}

func decodeEntries(results []redis.Z) ([]Entry, error) {
	entries := make([]Entry, 0, len(results))
	for _, z := range results {
		var e Entry
		if err := json.Unmarshal([]byte(fmt.Sprintf("%s", z.Member)), &e); err != nil {
			continue // skip corrupt entries
		}
		entries = append(entries, e)
	}
	return entries, nil
}
