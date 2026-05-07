// internal/infrastructure/cache/redis.go
// Redis adapter — implements CacheStore, rate limiter, session, and pub/sub.
package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// RedisConfig holds connection settings.
type RedisConfig struct {
	Addrs        []string // single node or cluster nodes
	Password     string
	DB           int
	PoolSize     int
	MaxRetries   int
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	// Set to true for Redis Cluster mode
	Cluster bool
}

// Store wraps redis.UniversalClient for all cache operations.
type Store struct {
	client redis.UniversalClient
	log    *zap.Logger
}

func NewStore(cfg RedisConfig, log *zap.Logger) (*Store, error) {
	var client redis.UniversalClient

	if cfg.Cluster {
		client = redis.NewClusterClient(&redis.ClusterOptions{
			Addrs:        cfg.Addrs,
			Password:     cfg.Password,
			PoolSize:     cfg.PoolSize,
			MaxRetries:   cfg.MaxRetries,
			DialTimeout:  cfg.DialTimeout,
			ReadTimeout:  cfg.ReadTimeout,
			WriteTimeout: cfg.WriteTimeout,
		})
	} else {
		client = redis.NewClient(&redis.Options{
			Addr:         cfg.Addrs[0],
			Password:     cfg.Password,
			DB:           cfg.DB,
			PoolSize:     cfg.PoolSize,
			MaxRetries:   cfg.MaxRetries,
			DialTimeout:  cfg.DialTimeout,
			ReadTimeout:  cfg.ReadTimeout,
			WriteTimeout: cfg.WriteTimeout,
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis ping failed: %w", err)
	}

	log.Info("redis connected", zap.Strings("addrs", cfg.Addrs), zap.Bool("cluster", cfg.Cluster))
	return &Store{client: client, log: log}, nil
}

// ─── CacheStore Implementation ────────────────────────────────────────────────

// SetHash writes a float64 map as a Redis hash with optional TTL.
// Used for pricing variables: HSET pricing:config:global base_fare 25 price_per_km 8 ...
func (s *Store) SetHash(ctx context.Context, key string, fields map[string]float64, ttl time.Duration) error {
	args := make([]interface{}, 0, len(fields)*2)
	for k, v := range fields {
		args = append(args, k, strconv.FormatFloat(v, 'f', 6, 64))
	}

	pipe := s.client.Pipeline()
	pipe.HSet(ctx, key, args...)
	if ttl > 0 {
		pipe.Expire(ctx, key, ttl)
	}
	_, err := pipe.Exec(ctx)
	if err != nil {
		s.log.Error("redis HSET failed", zap.String("key", key), zap.Error(err))
		return fmt.Errorf("redis HSET %s: %w", key, err)
	}
	return nil
}

// SetJSON serializes a value to JSON and stores it in Redis.
func (s *Store) SetJSON(ctx context.Context, key string, value any, ttl time.Duration) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshal json for key %s: %w", key, err)
	}
	if ttl > 0 {
		return s.client.Set(ctx, key, data, ttl).Err()
	}
	return s.client.Set(ctx, key, data, 0).Err()
}

// GetJSON retrieves and deserializes a JSON value.
func (s *Store) GetJSON(ctx context.Context, key string, dest any) error {
	data, err := s.client.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return fmt.Errorf("key not found: %s", key)
	}
	if err != nil {
		return fmt.Errorf("redis GET %s: %w", key, err)
	}
	return json.Unmarshal(data, dest)
}

// GetHash retrieves all fields from a Redis hash as string map.
func (s *Store) GetHash(ctx context.Context, key string) (map[string]string, error) {
	result, err := s.client.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, fmt.Errorf("redis HGETALL %s: %w", key, err)
	}
	return result, nil
}

// Delete removes one or more keys.
func (s *Store) Delete(ctx context.Context, keys ...string) error {
	return s.client.Del(ctx, keys...).Err()
}

// Exists checks if a key exists.
func (s *Store) Exists(ctx context.Context, key string) (bool, error) {
	n, err := s.client.Exists(ctx, key).Result()
	return n > 0, err
}

// Publish sends a message to a Redis pub/sub channel.
func (s *Store) Publish(ctx context.Context, channel, message string) error {
	return s.client.Publish(ctx, channel, message).Err()
}

// ─── Rate Limiter (Sliding Window Counter) ────────────────────────────────────

// Allow implements a sliding window rate limiter using a sorted set.
// Returns true if the request is allowed, false if rate limited.
func (s *Store) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	now := time.Now().UnixMilli()
	windowMs := window.Milliseconds()
	cutoff := now - windowMs

	// Lua script for atomic sliding window
	script := `
		local key = KEYS[1]
		local now = tonumber(ARGV[1])
		local cutoff = tonumber(ARGV[2])
		local limit = tonumber(ARGV[3])
		local window = tonumber(ARGV[4])
		
		-- Remove expired entries
		redis.call('ZREMRANGEBYSCORE', key, '-inf', cutoff)
		
		-- Count current requests
		local count = redis.call('ZCARD', key)
		
		if count < limit then
			-- Allow: add this request
			redis.call('ZADD', key, now, now)
			redis.call('PEXPIRE', key, window)
			return 1
		else
			return 0
		end
	`

	result, err := s.client.Eval(ctx, script,
		[]string{key},
		now, cutoff, limit, windowMs,
	).Int()
	if err != nil {
		return false, fmt.Errorf("rate limit eval: %w", err)
	}
	return result == 1, nil
}

// ─── Session / Token Cache ────────────────────────────────────────────────────

// SetSession stores a session token with TTL.
func (s *Store) SetSession(ctx context.Context, tokenID string, payload any, ttl time.Duration) error {
	return s.SetJSON(ctx, "session:"+tokenID, payload, ttl)
}

// GetSession retrieves a session.
func (s *Store) GetSession(ctx context.Context, tokenID string, dest any) error {
	return s.GetJSON(ctx, "session:"+tokenID, dest)
}

// DeleteSession removes a session (logout / revoke).
func (s *Store) DeleteSession(ctx context.Context, tokenID string) error {
	return s.Delete(ctx, "session:"+tokenID)
}

// ─── Distributed Lock ─────────────────────────────────────────────────────────

// AcquireLock tries to acquire a distributed lock. Returns true if acquired.
func (s *Store) AcquireLock(ctx context.Context, resource string, ttl time.Duration) (bool, string, error) {
	token := fmt.Sprintf("%d", time.Now().UnixNano())
	key := "lock:" + resource

	ok, err := s.client.SetNX(ctx, key, token, ttl).Result()
	if err != nil {
		return false, "", fmt.Errorf("acquire lock %s: %w", resource, err)
	}
	return ok, token, nil
}

// ReleaseLock releases a lock only if the token matches (prevents releasing another's lock).
func (s *Store) ReleaseLock(ctx context.Context, resource, token string) error {
	script := `
		if redis.call("GET", KEYS[1]) == ARGV[1] then
			return redis.call("DEL", KEYS[1])
		else
			return 0
		end
	`
	return s.client.Eval(ctx, script, []string{"lock:" + resource}, token).Err()
}

// ─── Admin Loader for RBAC ────────────────────────────────────────────────────

// CacheAdmin stores an admin entity in cache for fast RBAC lookups.
func (s *Store) CacheAdmin(ctx context.Context, adminID string, adminData any) error {
	return s.SetJSON(ctx, "admin:"+adminID, adminData, 5*time.Minute)
}

// GetCachedAdmin retrieves a cached admin entity.
func (s *Store) GetCachedAdmin(ctx context.Context, adminID string, dest any) error {
	return s.GetJSON(ctx, "admin:"+adminID, dest)
}

// InvalidateAdmin removes a cached admin (e.g., after role change).
func (s *Store) InvalidateAdmin(ctx context.Context, adminID string) error {
	return s.Delete(ctx, "admin:"+adminID)
}

// ─── Health ───────────────────────────────────────────────────────────────────

func (s *Store) Ping(ctx context.Context) error {
	return s.client.Ping(ctx).Err()
}

func (s *Store) Close() error {
	return s.client.Close()
}
