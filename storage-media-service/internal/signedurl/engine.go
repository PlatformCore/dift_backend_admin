package signedurl

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/model"
	"github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

// ─────────────────────────────────────────────
// ENGINE
// ─────────────────────────────────────────────

// Engine manages signed URL generation and verification.
// Two modes:
//  1. Storage-native presigned URLs (via AWS SDK) — short-lived, S3/R2-compatible
//  2. App-level signed URLs (HMAC-SHA256) — longer TTL, custom claims, validated by this service
type Engine struct {
	storage storage.Adapter
	cfg     config.AuthConfig
}

func NewEngine(stor storage.Adapter, cfg config.AuthConfig) *Engine {
	return &Engine{storage: stor, cfg: cfg}
}

// ─────────────────────────────────────────────
// STORAGE-NATIVE PRESIGNED (delegate to SDK)
// ─────────────────────────────────────────────

// PresignGet returns a storage-native presigned GET URL.
func (e *Engine) PresignGet(ctx context.Context, req model.SignedURLRequest) (*model.SignedURL, error) {
	expiry := e.resolveExpiry(req.ExpiresIn)

	rawURL, err := e.storage.PresignGetURL(ctx, req.StorageKey, expiry)
	if err != nil {
		return nil, err
	}

	return &model.SignedURL{
		URL:        rawURL,
		Method:     "GET",
		ExpiresAt:  time.Now().Add(expiry),
		StorageKey: req.StorageKey,
	}, nil
}

// PresignPut returns a storage-native presigned PUT URL for direct browser uploads.
func (e *Engine) PresignPut(ctx context.Context, req model.SignedURLRequest) (*model.SignedURL, error) {
	if req.ContentType == "" {
		return nil, pkgerrors.New(pkgerrors.CodeInvalidInput, "content_type required for PUT")
	}

	expiry := e.resolveExpiry(req.ExpiresIn)

	rawURL, err := e.storage.PresignPutURL(ctx, req.StorageKey, req.ContentType, req.ContentLength, expiry)
	if err != nil {
		return nil, err
	}

	return &model.SignedURL{
		URL:    rawURL,
		Method: "PUT",
		Headers: map[string]string{
			"Content-Type": req.ContentType,
		},
		ExpiresAt:  time.Now().Add(expiry),
		StorageKey: req.StorageKey,
	}, nil
}

// PresignDelete returns a storage-native presigned DELETE URL.
func (e *Engine) PresignDelete(ctx context.Context, req model.SignedURLRequest) (*model.SignedURL, error) {
	expiry := e.resolveExpiry(req.ExpiresIn)

	rawURL, err := e.storage.PresignDeleteURL(ctx, req.StorageKey, expiry)
	if err != nil {
		return nil, err
	}

	return &model.SignedURL{
		URL:        rawURL,
		Method:     "DELETE",
		ExpiresAt:  time.Now().Add(expiry),
		StorageKey: req.StorageKey,
	}, nil
}

// ─────────────────────────────────────────────
// APP-LEVEL SIGNED URL (HMAC-SHA256)
// ─────────────────────────────────────────────

// AppSignedClaims is the payload embedded in app-level signed URLs.
type AppSignedClaims struct {
	StorageKey string            `json:"k"`
	Operation  string            `json:"op"`
	ExpiresAt  int64             `json:"exp"`
	IssuedAt   int64             `json:"iat"`
	Metadata   map[string]string `json:"meta,omitempty"`
}

// GenerateAppSignedURL creates an HMAC-signed URL routed through this service.
// Use when you need custom TTL, audit logging, or operation-level ACL that
// storage-native presigns can't provide.
func (e *Engine) GenerateAppSignedURL(baseURL string, req model.SignedURLRequest) (string, error) {
	expiry := e.resolveExpiry(req.ExpiresIn)
	now := time.Now()

	claims := AppSignedClaims{
		StorageKey: req.StorageKey,
		Operation:  string(req.Operation),
		ExpiresAt:  now.Add(expiry).Unix(),
		IssuedAt:   now.Unix(),
		Metadata:   req.Metadata,
	}

	payload, err := json.Marshal(claims)
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeInternalError, "marshal claims")
	}

	encodedPayload := base64.RawURLEncoding.EncodeToString(payload)
	sig := e.sign(encodedPayload)

	u, err := url.Parse(baseURL)
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeInternalError, "parse base url")
	}

	q := u.Query()
	q.Set("payload", encodedPayload)
	q.Set("sig", sig)
	u.RawQuery = q.Encode()

	return u.String(), nil
}

// VerifyAppSignedURL parses and validates an app-level signed URL query string.
func (e *Engine) VerifyAppSignedURL(rawQuery string) (*AppSignedClaims, error) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, pkgerrors.New(pkgerrors.CodeUnauthorized, "invalid query string")
	}

	encodedPayload := q.Get("payload")
	sig := q.Get("sig")

	if encodedPayload == "" || sig == "" {
		return nil, pkgerrors.New(pkgerrors.CodeUnauthorized, "missing payload or sig")
	}

	// Verify signature
	expected := e.sign(encodedPayload)
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return nil, pkgerrors.New(pkgerrors.CodeUnauthorized, "invalid signature")
	}

	// Decode claims
	payloadBytes, err := base64.RawURLEncoding.DecodeString(encodedPayload)
	if err != nil {
		return nil, pkgerrors.New(pkgerrors.CodeUnauthorized, "invalid payload encoding")
	}

	var claims AppSignedClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, pkgerrors.New(pkgerrors.CodeUnauthorized, "invalid payload structure")
	}

	// Expiry check
	if time.Now().Unix() > claims.ExpiresAt {
		return nil, pkgerrors.New(pkgerrors.CodeUnauthorized, "signed URL expired")
	}

	return &claims, nil
}

// ─────────────────────────────────────────────
// DISPATCH
// ─────────────────────────────────────────────

// Generate dispatches to the appropriate presign method based on operation.
func (e *Engine) Generate(ctx context.Context, req model.SignedURLRequest) (*model.SignedURL, error) {
	if req.ExpiresIn == 0 {
		req.ExpiresIn = e.cfg.SignedURLDefaultTTL
	}
	if req.ExpiresIn > e.cfg.SignedURLMaxTTL {
		return nil, pkgerrors.New(pkgerrors.CodeInvalidInput,
			fmt.Sprintf("expires_in exceeds max TTL of %s", e.cfg.SignedURLMaxTTL))
	}

	switch req.Operation {
	case model.SignedURLOperationGet:
		return e.PresignGet(ctx, req)
	case model.SignedURLOperationPut:
		return e.PresignPut(ctx, req)
	case model.SignedURLOperationDelete:
		return e.PresignDelete(ctx, req)
	default:
		return nil, pkgerrors.New(pkgerrors.CodeInvalidInput,
			fmt.Sprintf("unknown operation: %s", req.Operation))
	}
}

// ─────────────────────────────────────────────
// HELPERS
// ─────────────────────────────────────────────

func (e *Engine) sign(data string) string {
	mac := hmac.New(sha256.New, []byte(e.cfg.SignedURLSecret))
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (e *Engine) resolveExpiry(d time.Duration) time.Duration {
	if d <= 0 {
		return e.cfg.SignedURLDefaultTTL
	}
	if d > e.cfg.SignedURLMaxTTL {
		return e.cfg.SignedURLMaxTTL
	}
	return d
}

// ParseDurationString parses human-readable duration strings like "1h", "30m", "7d".
func ParseDurationString(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}

	// Handle days (not supported by stdlib)
	if strings.HasSuffix(s, "d") {
		n := 0
		_, err := fmt.Sscanf(s, "%dd", &n)
		if err != nil {
			return 0, fmt.Errorf("invalid duration: %s", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}

	return time.ParseDuration(s)
}
