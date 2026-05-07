// internal/interface/http/middleware/auth.go
// JWT authentication + RBAC middleware + audit logging.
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
	"go.uber.org/zap"

	"github.com/yourorg/ride-admin-service/internal/domain/admin"
)

// ─── Context Keys ─────────────────────────────────────────────────────────────

type contextKey string

const (
	CtxAdminID       contextKey = "admin_id"
	CtxAdminObj      contextKey = "admin"
	CtxCorrelationID contextKey = "correlation_id"
	CtxTraceID       contextKey = "trace_id"
)

// ─── JWT Claims ───────────────────────────────────────────────────────────────

type AdminClaims struct {
	AdminID string         `json:"aid"`
	Roles   []admin.RoleID `json:"roles"`
	Email   string         `json:"email"`
	jwt.RegisteredClaims
}

// ─── Auth Middleware ──────────────────────────────────────────────────────────

type AuthConfig struct {
	JWTSecret   []byte
	JWTIssuer   string
	TokenHeader string // default: "Authorization"
}

func Auth(cfg AuthConfig, log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		if header == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    "UNAUTHENTICATED",
				"message": "authorization header required",
			})
			return
		}

		parts := strings.SplitN(header, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    "UNAUTHENTICATED",
				"message": "invalid authorization format",
			})
			return
		}

		tokenStr := parts[1]
		claims := &AdminClaims{}

		token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (any, error) {
			if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, jwt.ErrSignatureInvalid
			}
			return cfg.JWTSecret, nil
		}, jwt.WithIssuer(cfg.JWTIssuer), jwt.WithExpirationRequired())

		if err != nil || !token.Valid {
			log.Warn("invalid JWT", zap.Error(err))
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    "UNAUTHENTICATED",
				"message": "invalid or expired token",
			})
			return
		}

		adminID, err := uuid.Parse(claims.AdminID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "UNAUTHENTICATED", "message": "invalid admin ID"})
			return
		}

		c.Set(string(CtxAdminID), adminID)
		c.Set("admin_email", claims.Email)
		c.Set("admin_roles", claims.Roles)
		c.Next()
	}
}

// ─── RBAC Middleware ──────────────────────────────────────────────────────────

// AdminLoader fetches the admin entity (used for permission check).
type AdminLoader interface {
	LoadAdmin(ctx context.Context, id uuid.UUID) (*admin.Admin, error)
}

// RequirePermission returns a middleware that enforces a permission check.
func RequirePermission(perm admin.Permission, loader AdminLoader, log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		rawID, exists := c.Get(string(CtxAdminID))
		if !exists {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "UNAUTHENTICATED"})
			return
		}
		adminID := rawID.(uuid.UUID)

		a, err := loader.LoadAdmin(c.Request.Context(), adminID)
		if err != nil {
			log.Error("failed to load admin for RBAC", zap.Error(err))
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR"})
			return
		}

		if !a.Can(perm) {
			log.Warn("permission denied",
				zap.String("admin_id", adminID.String()),
				zap.String("permission", string(perm)),
				zap.String("path", c.FullPath()),
			)
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"code":     "PERMISSION_DENIED",
				"message":  "insufficient permissions",
				"required": perm,
			})
			return
		}

		// Inject admin object into context for downstream use
		c.Set(string(CtxAdminObj), a)
		c.Next()
	}
}

// ─── Correlation ID Middleware ────────────────────────────────────────────────

func CorrelationID() gin.HandlerFunc {
	return func(c *gin.Context) {
		corrID := c.GetHeader("X-Correlation-ID")
		if corrID == "" {
			corrID = uuid.New().String()
		}
		c.Set(string(CtxCorrelationID), corrID)
		c.Header("X-Correlation-ID", corrID)
		c.Request = c.Request.WithContext(
			context.WithValue(c.Request.Context(), CtxCorrelationID, corrID),
		)
		c.Next()
	}
}

// ─── Audit Middleware ─────────────────────────────────────────────────────────

type AuditPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

// AuditLog logs all state-changing requests.
func AuditLog(publisher AuditPublisher, log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Only log mutating methods
		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
			c.Next()
			return
		}

		start := time.Now()
		c.Next()

		adminID, _ := c.Get(string(CtxAdminID))
		corrID, _ := c.Get(string(CtxCorrelationID))

		if c.Writer.Status() < 400 {
			_ = publisher.Publish(c.Request.Context(), "admin.audit.log", map[string]any{
				"admin_id":       adminID,
				"method":         c.Request.Method,
				"path":           c.FullPath(),
				"status":         c.Writer.Status(),
				"ip":             c.ClientIP(),
				"user_agent":     c.Request.UserAgent(),
				"correlation_id": corrID,
				"elapsed_ms":     time.Since(start).Milliseconds(),
				"timestamp":      start.UTC().Format(time.RFC3339),
			})
		}
	}
}

// ─── Rate Limiter Middleware ──────────────────────────────────────────────────

// RateLimiter is a simple per-admin sliding window rate limiter using Redis.
type RateLimiter interface {
	Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error)
}

func RateLimit(limiter RateLimiter, limit int, window time.Duration, log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		adminID, _ := c.Get(string(CtxAdminID))
		key := "ratelimit:admin:" + c.FullPath() + ":" + toString(adminID)

		allowed, err := limiter.Allow(c.Request.Context(), key, limit, window)
		if err != nil {
			log.Warn("rate limiter error", zap.Error(err))
			c.Next() // fail open
			return
		}
		if !allowed {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"code":    "RATE_LIMITED",
				"message": "too many requests",
			})
			return
		}
		c.Next()
	}
}

// ─── Error Handler Middleware ─────────────────────────────────────────────────

func ErrorHandler(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()

		if len(c.Errors) == 0 {
			return
		}

		err := c.Errors.Last().Err
		log.Error("request error", zap.Error(err), zap.String("path", c.FullPath()))

		// Already written
		if c.Writer.Written() {
			return
		}

		c.JSON(http.StatusInternalServerError, gin.H{
			"code":    "INTERNAL_ERROR",
			"message": "an unexpected error occurred",
		})
	}
}

// ─── Response Helpers ─────────────────────────────────────────────────────────

// StandardResponse wraps all API responses consistently.
type StandardResponse struct {
	Success bool      `json:"success"`
	Data    any       `json:"data,omitempty"`
	Error   *APIError `json:"error,omitempty"`
	Meta    *Meta     `json:"meta,omitempty"`
}

type APIError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

type Meta struct {
	Page       int `json:"page"`
	Limit      int `json:"limit"`
	TotalItems int `json:"total_items"`
	TotalPages int `json:"total_pages"`
}

func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, StandardResponse{Success: true, Data: data})
}

func Created(c *gin.Context, data any) {
	c.JSON(http.StatusCreated, StandardResponse{Success: true, Data: data})
}

func Paginated(c *gin.Context, data any, page, limit, total int) {
	totalPages := (total + limit - 1) / limit
	c.JSON(http.StatusOK, StandardResponse{
		Success: true,
		Data:    data,
		Meta: &Meta{
			Page:       page,
			Limit:      limit,
			TotalItems: total,
			TotalPages: totalPages,
		},
	})
}

func toString(v any) string {
	if v == nil {
		return ""
	}
	s, ok := v.(fmt.Stringer)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s.String())
}
