package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/model"
	"github.com/yourorg/storage-media-service/pkg/logger"
)

// ─────────────────────────────────────────────
// INTERFACE
// ─────────────────────────────────────────────

type Queue interface {
	Enqueue(ctx context.Context, job model.Job) error
	Dequeue(ctx context.Context) (*model.Job, error)
	Ack(ctx context.Context, jobID string) error
	Nack(ctx context.Context, job model.Job, reason error) error
	Len(ctx context.Context) (int64, error)
	Close() error
}

// ─────────────────────────────────────────────
// REDIS QUEUE
// ─────────────────────────────────────────────

const (
	readyQueue      = "smq:ready"
	processingSet   = "smq:processing"
	deadLetterQueue = "smq:dead"
	jobDataPrefix   = "smq:job:"
	processingTTL   = 10 * time.Minute // visibility timeout
)

type RedisQueue struct {
	client *redis.Client
	log    *logger.Logger
}

func NewRedisQueue(cfg config.RedisConfig, log *logger.Logger) (*RedisQueue, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
		PoolSize: cfg.PoolSize,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis ping: %w", err)
	}

	q := &RedisQueue{client: client, log: log}

	// Start background visibility timeout reaper
	go q.reapStalled(context.Background())

	return q, nil
}

// Enqueue adds a job to the ready queue (or scheduled set for future jobs).
func (q *RedisQueue) Enqueue(ctx context.Context, job model.Job) error {
	data, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("marshal job: %w", err)
	}

	pipe := q.client.Pipeline()

	// Store job data
	pipe.Set(ctx, jobDataPrefix+job.ID, data, 24*time.Hour)

	// Score = Unix timestamp of RunAt (enables delayed scheduling)
	score := float64(job.RunAt.Unix())
	pipe.ZAdd(ctx, readyQueue, redis.Z{
		Score:  score,
		Member: job.ID,
	})

	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("enqueue: %w", err)
	}

	q.log.Debug().Str("job_id", job.ID).Str("type", string(job.Type)).Msg("enqueued")
	return nil
}

// Dequeue pops the next ready job (score <= now).
// Uses ZRANGEBYSCORE + ZREM in a Lua script for atomicity.
func (q *RedisQueue) Dequeue(ctx context.Context) (*model.Job, error) {
	now := float64(time.Now().Unix())

	// Atomic pop: find a ready job and move to processing set
	luaScript := redis.NewScript(`
		local jobs = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', ARGV[1], 'LIMIT', 0, 1)
		if #jobs == 0 then return nil end
		local jobID = jobs[1]
		redis.call('ZREM', KEYS[1], jobID)
		redis.call('ZADD', KEYS[2], ARGV[2], jobID)
		return jobID
	`)

	visibilityDeadline := float64(time.Now().Add(processingTTL).Unix())

	result, err := luaScript.Run(ctx, q.client,
		[]string{readyQueue, processingSet},
		now, visibilityDeadline,
	).Result()

	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("dequeue script: %w", err)
	}

	jobID, _ := result.(string)
	if jobID == "" {
		return nil, nil
	}

	data, err := q.client.Get(ctx, jobDataPrefix+jobID).Bytes()
	if err != nil {
		return nil, fmt.Errorf("get job data: %w", err)
	}

	var job model.Job
	if err := json.Unmarshal(data, &job); err != nil {
		return nil, fmt.Errorf("unmarshal job: %w", err)
	}

	return &job, nil
}

// Ack removes a job from the processing set after successful completion.
func (q *RedisQueue) Ack(ctx context.Context, jobID string) error {
	pipe := q.client.Pipeline()
	pipe.ZRem(ctx, processingSet, jobID)
	pipe.Del(ctx, jobDataPrefix+jobID)
	_, err := pipe.Exec(ctx)
	return err
}

// Nack moves a job to dead-letter if retries exhausted, otherwise re-enqueues.
func (q *RedisQueue) Nack(ctx context.Context, job model.Job, reason error) error {
	q.client.ZRem(ctx, processingSet, job.ID)

	if job.Attempts >= job.MaxRetries {
		q.log.Warn().
			Str("job_id", job.ID).
			Str("reason", reason.Error()).
			Msg("job moved to dead-letter queue")

		data, _ := json.Marshal(map[string]interface{}{
			"job":    job,
			"reason": reason.Error(),
			"time":   time.Now(),
		})
		return q.client.ZAdd(ctx, deadLetterQueue, redis.Z{
			Score:  float64(time.Now().Unix()),
			Member: string(data),
		}).Err()
	}

	// Exponential backoff re-enqueue
	backoff := time.Duration(1<<uint(job.Attempts)) * time.Second
	job.RunAt = time.Now().Add(backoff)
	job.Attempts++
	return q.Enqueue(ctx, job)
}

// Len returns the number of jobs in the ready queue.
func (q *RedisQueue) Len(ctx context.Context) (int64, error) {
	return q.client.ZCard(ctx, readyQueue).Result()
}

// reapStalled moves jobs stuck in processing back to ready queue.
// Runs every minute to recover from crashed workers.
func (q *RedisQueue) reapStalled(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			q.recoverStalledJobs(ctx)
		}
	}
}

func (q *RedisQueue) recoverStalledJobs(ctx context.Context) {
	now := float64(time.Now().Unix())

	// Jobs in processing with score (deadline) < now are stalled
	stalled, err := q.client.ZRangeByScore(ctx, processingSet, &redis.ZRangeBy{
		Min: "-inf",
		Max: fmt.Sprintf("%f", now),
	}).Result()
	if err != nil || len(stalled) == 0 {
		return
	}

	q.log.Warn().Int("count", len(stalled)).Msg("recovering stalled jobs")

	for _, jobID := range stalled {
		data, err := q.client.Get(ctx, jobDataPrefix+jobID).Bytes()
		if err != nil {
			q.client.ZRem(ctx, processingSet, jobID)
			continue
		}

		var job model.Job
		if err := json.Unmarshal(data, &job); err != nil {
			q.client.ZRem(ctx, processingSet, jobID)
			continue
		}

		q.client.ZRem(ctx, processingSet, jobID)
		job.Attempts++
		job.RunAt = time.Now()
		_ = q.Enqueue(ctx, job)
	}
}

func (q *RedisQueue) Close() error {
	return q.client.Close()
}
