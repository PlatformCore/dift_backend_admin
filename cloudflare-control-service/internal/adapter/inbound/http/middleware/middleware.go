package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog/log"

	"github.com/org/cloudflare-control-service/config"
	"github.com/org/cloudflare-control-service/pkg/response"
)

const (
	ActorKey     = "actor"
	RequestIDKey = "request_id"
	LatencyKey   = "latency"
)

// ─── Request ID ──────────────────────────────────────────────────────────────

func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader("X-Request-ID")
		if id == "" {
			id = uuid.New().String()
		}
		c.Set(RequestIDKey, id)
		c.Header("X-Request-ID", id)
		c.Next()
	}
}

// ─── Logger ──────────────────────────────────────────────────────────────────

func Logger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path

		c.Next()

		latency := time.Since(start)
		status := c.Writer.Status()

		event := log.Info()
		if status >= 400 {
			event = log.Warn()
		}
		if status >= 500 {
			event = log.Error()
		}

		event.
			Str("method", c.Request.Method).
			Str("path", path).
			Int("status", status).
			Dur("latency", latency).
			Str("ip", c.ClientIP()).
			Str("request_id", c.GetString(RequestIDKey)).
			Msg("request")
	}
}

// ─── JWT Auth ─────────────────────────────────────────────────────────────────

type Claims struct {
	jwt.RegisteredClaims
	ActorID   string   `json:"actor_id"`
	ActorName string   `json:"actor_name"`
	ActorType string   `json:"actor_type"`
	ZoneIDs   []string `json:"zone_ids,omitempty"` // empty = all zones
	Scopes    []string `json:"scopes"`
}

func JWTAuth(cfg *config.AuthConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Check API key first (service-to-service)
		if apiKey := c.GetHeader(cfg.APIKeyHeader); apiKey != "" {
			// TODO: validate from DB/Redis; for now accept if header present
			c.Set(ActorKey, map[string]string{
				"id":   "service",
				"name": "api-key",
				"type": "api_key",
			})
			c.Next()
			return
		}

		// JWT
		header := c.GetHeader("Authorization")
		if header == "" {
			response.Unauthorized(c, "missing authorization header")
			c.Abort()
			return
		}

		parts := strings.SplitN(header, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
			response.Unauthorized(c, "invalid authorization header format")
			c.Abort()
			return
		}

		claims := &Claims{}
		token, err := jwt.ParseWithClaims(parts[1], claims, func(t *jwt.Token) (interface{}, error) {
			if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
			}
			return []byte(cfg.JWTSecret), nil
		})

		if err != nil || !token.Valid {
			response.Unauthorized(c, "invalid token")
			c.Abort()
			return
		}

		c.Set(ActorKey, claims)
		c.Next()
	}
}

// ─── Redis Rate Limiter ───────────────────────────────────────────────────────

func RateLimit(rdb *redis.Client, rps int) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := fmt.Sprintf("ratelimit:%s", c.ClientIP())
		ctx := context.Background()

		pipe := rdb.Pipeline()
		incr := pipe.Incr(ctx, key)
		pipe.Expire(ctx, key, time.Second)
		pipe.Exec(ctx)

		count := incr.Val()
		c.Header("X-RateLimit-Limit", fmt.Sprintf("%d", rps))
		c.Header("X-RateLimit-Remaining", fmt.Sprintf("%d", max(0, int64(rps)-count)))

		if count > int64(rps) {
			c.Header("Retry-After", "1")
			response.TooManyRequests(c, "rate limit exceeded")
			c.Abort()
			return
		}

		c.Next()
	}
}

// ─── Zone Access Control ──────────────────────────────────────────────────────

// RequireZoneAccess validates the actor has access to a specific zoneID
func RequireZoneAccess() gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := c.Get(ActorKey)
		if !ok {
			c.Next()
			return
		}

		jwtClaims, ok := claims.(*Claims)
		if !ok {
			c.Next() // api_key actor, skip zone check
			return
		}

		// Empty ZoneIDs means access to all zones
		if len(jwtClaims.ZoneIDs) == 0 {
			c.Next()
			return
		}

		zoneID := c.Param("zoneId")
		if zoneID == "" {
			c.Next()
			return
		}

		for _, z := range jwtClaims.ZoneIDs {
			if z == zoneID {
				c.Next()
				return
			}
		}

		response.Forbidden(c, "access to zone denied")
		c.Abort()
	}
}

// ─── Recovery ────────────────────────────────────────────────────────────────

func Recovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, err interface{}) {
		log.Error().
			Interface("panic", err).
			Str("path", c.Request.URL.Path).
			Str("method", c.Request.Method).
			Msg("panic recovered")

		c.JSON(http.StatusInternalServerError, gin.H{
			"error":      "internal server error",
			"request_id": c.GetString(RequestIDKey),
		})
	})
}

// ─── CORS ────────────────────────────────────────────────────────────────────

func CORS(allowedOrigins []string) gin.HandlerFunc {
	originSet := make(map[string]bool)
	for _, o := range allowedOrigins {
		originSet[o] = true
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if originSet[origin] || originSet["*"] {
			c.Header("Access-Control-Allow-Origin", origin)
		}
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key, X-Request-ID")
		c.Header("Access-Control-Expose-Headers", "X-Request-ID, X-RateLimit-Limit, X-RateLimit-Remaining")
		c.Header("Access-Control-Max-Age", "86400")

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

func max(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
