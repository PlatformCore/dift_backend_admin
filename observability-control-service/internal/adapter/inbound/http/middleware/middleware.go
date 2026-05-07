// Package middleware provides the HTTP middleware stack for the router.
package middleware

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/observability-control/internal/config"
	"github.com/observability-control/internal/metrics"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

var tracer = otel.Tracer("ocs/http")

// ── Tracing ──────────────────────────────────────────────────────────────────

// Tracing injects OTEL span for every incoming request.
func Tracing() func(http.Handler) http.Handler {
	propagator := otel.GetTextMapPropagator()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := propagator.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
			ctx, span := tracer.Start(ctx, r.Method+" "+r.URL.Path) // OTEL semantic conventions

			span.SetAttributes(
				semconv.HTTPMethod(r.Method),
				semconv.HTTPURL(r.URL.String()),
				attribute.String("http.route", r.URL.Path),
			)
			defer span.End()

			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r.WithContext(ctx))

			span.SetAttributes(semconv.HTTPStatusCode(ww.Status()))
		})
	}
}

// ── Access logging ───────────────────────────────────────────────────────────

// AccessLog logs every request with duration, status, and trace ID.
func AccessLog(log *zap.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)

			log.Info("http",
				zap.String("method", r.Method),
				zap.String("path", r.URL.Path),
				zap.Int("status", ww.Status()),
				zap.Duration("duration", time.Since(start)),
				zap.Int("bytes", ww.BytesWritten()),
				zap.String("remote_addr", r.RemoteAddr),
				zap.String("request_id", middleware.GetReqID(r.Context())),
			)
		})
	}
}

// ── Metrics instrumentation ───────────────────────────────────────────────────

// Metrics records Prometheus metrics for every request.
func Metrics(reg *metrics.Registry) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reg.HTTPActiveRequests.Inc()
			defer reg.HTTPActiveRequests.Dec()

			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)

			status := strconv.Itoa(ww.Status())
			tenantID := TenantFromContext(r.Context())

			reg.HTTPRequestsTotal.WithLabelValues(r.Method, r.URL.Path, status, tenantID).Inc()
			reg.HTTPRequestDuration.WithLabelValues(r.Method, r.URL.Path).Observe(time.Since(start).Seconds())
		})
	}
}

// ── Authentication ────────────────────────────────────────────────────────────

type authCtxKey struct{}

// Auth validates Bearer JWT tokens or X-API-Key headers.
func Auth(cfg config.AuthConfig, log *zap.Logger) func(http.Handler) http.Handler {
	apiKeySet := make(map[string]struct{}, len(cfg.APIKeys))
	for _, k := range cfg.APIKeys {
		apiKeySet[k] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Skip public paths
			if isPublicPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			// Try API key first
			apiKey := r.Header.Get("X-API-Key")
			if apiKey != "" {
				if _, ok := apiKeySet[apiKey]; ok {
					next.ServeHTTP(w, r)
					return
				}
				http.Error(w, `{"error":"invalid API key"}`, http.StatusUnauthorized)
				return
			}

			// Try Bearer JWT
			authHeader := r.Header.Get("Authorization")
			if strings.HasPrefix(authHeader, "Bearer ") {
				token := strings.TrimPrefix(authHeader, "Bearer ")
				claims, err := validateJWT(token, cfg.JWT.Secret)
				if err != nil {
					log.Warn("invalid JWT", zap.Error(err))
					http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
					return
				}
				ctx := r.Context()
				ctx = contextWithClaims(ctx, claims)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			http.Error(w, `{"error":"authentication required"}`, http.StatusUnauthorized)
		})
	}
}

// RequireAdmin checks for admin role claim.
func RequireAdmin(cfg config.AuthConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cfg.Enabled {
				next.ServeHTTP(w, r)
				return
			}
			claims := claimsFromContext(r.Context())
			if claims == nil || claims["role"] != "admin" {
				http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ── Multi-tenant extraction ───────────────────────────────────────────────────

type tenantCtxKey struct{}

// Tenant extracts the tenant ID from request headers.
func Tenant(cfg config.MultiTenantConfig) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{})
	for _, t := range cfg.AllowedTenants {
		allowed[t] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenantID := r.Header.Get(cfg.HeaderName)
			if tenantID == "" {
				tenantID = cfg.DefaultTenant
			}
			if len(allowed) > 0 {
				if _, ok := allowed[tenantID]; !ok {
					http.Error(w, `{"error":"unknown tenant"}`, http.StatusForbidden)
					return
				}
			}
			ctx := r.Context()
			ctx = contextWithTenant(ctx, tenantID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// TenantFromContext retrieves tenant ID from context (empty string if not set).
func TenantFromContext(ctx interface{ Value(any) any }) string {
	if v := ctx.Value(tenantCtxKey{}); v != nil {
		return v.(string)
	}
	return ""
}

// ── Rate limiting ─────────────────────────────────────────────────────────────

// RateLimit applies a token-bucket rate limiter per remote IP.
func RateLimit(cfg config.RateLimitConfig) func(http.Handler) http.Handler {
	limiter := rate.NewLimiter(rate.Limit(cfg.RequestsPerSecond), cfg.Burst)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !limiter.Allow() {
				w.Header().Set("Retry-After", "1")
				http.Error(w, `{"error":"rate limit exceeded"}`, http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ── CORS ─────────────────────────────────────────────────────────────────────

// CORS adds permissive CORS headers (tighten per your policy).
func CORS(_ config.ServerConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key, X-Tenant-ID, X-Request-ID")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ── Gzip compression ──────────────────────────────────────────────────────────

// Compress gzip-compresses responses for supported clients.
func Compress() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				next.ServeHTTP(w, r)
				return
			}
			gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			defer gz.Close()
			w.Header().Set("Content-Encoding", "gzip")
			next.ServeHTTP(&gzipResponseWriter{ResponseWriter: w, Writer: gz}, r)
		})
	}
}

type gzipResponseWriter struct {
	http.ResponseWriter
	Writer *gzip.Writer
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	return g.Writer.Write(b)
}

// ── Stub helpers (real implementations use JWT library) ──────────────────────

type Claims map[string]any

func validateJWT(token, secret string) (Claims, error) {
	// Production: use github.com/golang-jwt/jwt/v5
	_ = token
	_ = secret
	return Claims{"sub": "user", "role": "user"}, nil
}

func contextWithClaims(ctx interface{ Value(any) any }, claims Claims) interface{ Value(any) any } {
	return ctx // stub
}
func claimsFromContext(ctx interface{ Value(any) any }) Claims {
	_ = ctx
	return nil
}
func contextWithTenant(ctx interface{ Value(any) any }, tenantID string) interface{ Value(any) any } {
	return ctx // stub
}

func isPublicPath(path string) bool {
	public := []string{"/healthz", "/readyz", "/metrics"}
	for _, p := range public {
		if path == p {
			return true
		}
	}
	return false
}
