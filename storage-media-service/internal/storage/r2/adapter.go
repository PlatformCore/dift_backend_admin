// Package r2 implements storage.Adapter for Cloudflare R2.
// R2 is S3-compatible but has quirks: no ACLs, custom endpoint, account_id required.
package r2

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/storage"
	s3impl "github.com/yourorg/storage-media-service/internal/storage/s3"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

// Adapter wraps the S3 adapter with R2-specific endpoint and URL generation.
type Adapter struct {
	inner *s3impl.Adapter
	cfg   config.StorageConfig
}

func New(cfg config.StorageConfig) (*Adapter, error) {
	if cfg.AccountID == "" {
		return nil, fmt.Errorf("r2: account_id is required")
	}

	// Build R2 endpoint if not explicitly set
	if cfg.Endpoint == "" {
		cfg.Endpoint = fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfg.AccountID)
	}

	// R2 requires path-style and does not use regions
	cfg.UsePathStyle = false
	if cfg.Region == "" {
		cfg.Region = "auto"
	}

	// Validate auth
	if cfg.AccessKeyID == "" || cfg.SecretAccessKey == "" {
		return nil, fmt.Errorf("r2: access_key_id and secret_access_key are required")
	}

	// Build S3-compat client pointed at R2
	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			cfg.AccessKeyID, cfg.SecretAccessKey, "",
		)),
		awsconfig.WithRegion("auto"),
	)
	if err != nil {
		return nil, fmt.Errorf("r2: aws config: %w", err)
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(cfg.Endpoint)
		// R2 doesn't support virtual hosted style — force path style for bucket
		o.UsePathStyle = true
	})

	// Reuse S3 adapter logic via reflection — create inner with overridden cfg
	inner, err := s3impl.NewWithClient(client, cfg)
	if err != nil {
		return nil, err
	}

	return &Adapter{inner: inner, cfg: cfg}, nil
}

func (a *Adapter) Provider() storage.Provider { return storage.ProviderR2 }

// R2 public URL uses the custom public domain if configured,
// otherwise falls back to the R2 dev subdomain (only for public buckets).
func (a *Adapter) PublicURL(key string) string {
	if a.cfg.PublicBaseURL != "" {
		return fmt.Sprintf("%s/%s", a.cfg.PublicBaseURL, key)
	}
	// R2 public URL format (when public access is enabled on the bucket)
	return fmt.Sprintf("https://pub-%s.r2.dev/%s", a.cfg.AccountID, key)
}

func (a *Adapter) Ping(ctx context.Context) error { return a.inner.Ping(ctx) }
func (a *Adapter) Close() error                   { return a.inner.Close() }

func (a *Adapter) PutObject(ctx context.Context, req storage.PutObjectRequest) (*storage.PutObjectResult, error) {
	// R2 does not support ACLs — strip it
	req.ACL = ""
	// R2 does not support SSE-KMS
	req.Encryption = ""
	return a.inner.PutObject(ctx, req)
}

func (a *Adapter) GetObject(ctx context.Context, key string) (*storage.GetObjectResult, error) {
	return a.inner.GetObject(ctx, key)
}
func (a *Adapter) DeleteObject(ctx context.Context, key string) error {
	return a.inner.DeleteObject(ctx, key)
}
func (a *Adapter) DeleteObjects(ctx context.Context, keys []string) error {
	return a.inner.DeleteObjects(ctx, keys)
}
func (a *Adapter) HeadObject(ctx context.Context, key string) (*storage.ObjectMeta, error) {
	return a.inner.HeadObject(ctx, key)
}
func (a *Adapter) Exists(ctx context.Context, key string) (bool, error) {
	return a.inner.Exists(ctx, key)
}
func (a *Adapter) CopyObject(ctx context.Context, srcKey, destKey string) error {
	return a.inner.CopyObject(ctx, srcKey, destKey)
}
func (a *Adapter) ListObjects(ctx context.Context, req storage.ListRequest) (*storage.ListResult, error) {
	return a.inner.ListObjects(ctx, req)
}

// ── Presigned URLs ────────────────────────────────────────────────────────────
// R2 presigned URLs are standard S3-compatible presigned URLs.

func (a *Adapter) PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return a.inner.PresignGetURL(ctx, key, expiry)
}
func (a *Adapter) PresignPutURL(ctx context.Context, key, ct string, cl int64, expiry time.Duration) (string, error) {
	return a.inner.PresignPutURL(ctx, key, ct, cl, expiry)
}
func (a *Adapter) PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return a.inner.PresignDeleteURL(ctx, key, expiry)
}

// ── Multipart ─────────────────────────────────────────────────────────────────

func (a *Adapter) CreateMultipartUpload(ctx context.Context, req storage.CreateMultipartRequest) (*storage.MultipartUpload, error) {
	return a.inner.CreateMultipartUpload(ctx, req)
}
func (a *Adapter) UploadPart(ctx context.Context, req storage.UploadPartRequest) (*storage.UploadPartResult, error) {
	return a.inner.UploadPart(ctx, req)
}
func (a *Adapter) CompleteMultipartUpload(ctx context.Context, req storage.CompleteMultipartRequest) (*storage.PutObjectResult, error) {
	return a.inner.CompleteMultipartUpload(ctx, req)
}
func (a *Adapter) AbortMultipartUpload(ctx context.Context, uploadID, key string) error {
	return a.inner.AbortMultipartUpload(ctx, uploadID, key)
}

// PresignPutURLWithHeaders returns a presigned PUT URL for R2.
// R2 workers can also be used as an upload proxy for large files.
func (a *Adapter) PresignPutURLWithHeaders(ctx context.Context, key, contentType string, contentLength int64, expiry time.Duration) (string, map[string]string, error) {
	url, err := a.PresignPutURL(ctx, key, contentType, contentLength, expiry)
	if err != nil {
		return "", nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "r2: presign put with headers")
	}
	headers := map[string]string{
		"Content-Type": contentType,
	}
	return url, headers, nil
}
