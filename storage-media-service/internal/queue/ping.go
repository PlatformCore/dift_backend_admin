package queue

import "context"

// Ping checks Redis connectivity. Used by health checks.
func (q *RedisQueue) Ping(ctx context.Context) error {
	return q.client.Ping(ctx).Err()
}
