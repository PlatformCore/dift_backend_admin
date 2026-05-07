// Package storage defines the provider-agnostic storage interface and factory.
// Supported providers: S3, R2, GCS, Azure Blob, Firebase Storage, Local FS, In-Memory.
package storage

import (
	"context"
	"io"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// CORE INTERFACE
// ─────────────────────────────────────────────────────────────────────────────

// Provider is the storage backend identifier.
type Provider string

const (
	ProviderS3       Provider = "s3"
	ProviderR2       Provider = "r2"
	ProviderGCS      Provider = "gcs"
	ProviderAzure    Provider = "azure"
	ProviderFirebase Provider = "firebase"
	ProviderLocal    Provider = "local"
	ProviderMemory   Provider = "memory" // for testing
)

// Adapter is the unified interface all providers implement.
type Adapter interface {
	// ── Core object operations ──────────────────────────────────────────────
	PutObject(ctx context.Context, req PutObjectRequest) (*PutObjectResult, error)
	GetObject(ctx context.Context, key string) (*GetObjectResult, error)
	DeleteObject(ctx context.Context, key string) error
	DeleteObjects(ctx context.Context, keys []string) error
	HeadObject(ctx context.Context, key string) (*ObjectMeta, error)
	Exists(ctx context.Context, key string) (bool, error)
	CopyObject(ctx context.Context, srcKey, destKey string) error

	// ── Listing ─────────────────────────────────────────────────────────────
	ListObjects(ctx context.Context, req ListRequest) (*ListResult, error)

	// ── Presigned / signed URLs ─────────────────────────────────────────────
	PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error)
	PresignPutURL(ctx context.Context, key, contentType string, contentLength int64, expiry time.Duration) (string, error)
	PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error)

	// ── Multipart upload ─────────────────────────────────────────────────────
	CreateMultipartUpload(ctx context.Context, req CreateMultipartRequest) (*MultipartUpload, error)
	UploadPart(ctx context.Context, req UploadPartRequest) (*UploadPartResult, error)
	CompleteMultipartUpload(ctx context.Context, req CompleteMultipartRequest) (*PutObjectResult, error)
	AbortMultipartUpload(ctx context.Context, uploadID, key string) error

	// ── Metadata ─────────────────────────────────────────────────────────────
	PublicURL(key string) string
	Provider() Provider

	// ── Lifecycle ────────────────────────────────────────────────────────────
	Ping(ctx context.Context) error
	Close() error
}

// ─────────────────────────────────────────────────────────────────────────────
// REQUEST / RESULT TYPES
// ─────────────────────────────────────────────────────────────────────────────

type PutObjectRequest struct {
	Key           string
	Body          io.Reader
	ContentType   string
	ContentLength int64
	Metadata      map[string]string
	Tags          map[string]string
	CacheControl  string
	ACL           string // "private" | "public-read" (S3/GCS only)
	Checksum      string // SHA-256 hex for integrity verification
	Encryption    string // "AES256" | "aws:kms" (S3 only)
}

type PutObjectResult struct {
	Key       string
	ETag      string
	Location  string
	VersionID string
	Checksum  string
}

type GetObjectResult struct {
	Body          io.ReadCloser
	ContentType   string
	ContentLength int64
	ETag          string
	VersionID     string
	Metadata      map[string]string
	LastModified  time.Time
	Checksum      string
}

type ObjectMeta struct {
	Key           string
	ContentType   string
	ContentLength int64
	ETag          string
	VersionID     string
	Metadata      map[string]string
	Tags          map[string]string
	LastModified  time.Time
	StorageClass  string
}

type ListRequest struct {
	Prefix     string
	Delimiter  string
	MaxKeys    int32
	StartAfter string
	// Pagination token (provider-specific, opaque)
	ContinuationToken string
}

type ListResult struct {
	Objects               []ObjectMeta
	CommonPrefixes        []string
	IsTruncated           bool
	NextContinuationToken string
}

type CreateMultipartRequest struct {
	Key         string
	ContentType string
	Metadata    map[string]string
	Tags        map[string]string
}

type MultipartUpload struct {
	UploadID string
	Key      string
}

type UploadPartRequest struct {
	Key        string
	UploadID   string
	PartNumber int32
	Body       io.Reader
	SizeBytes  int64
	Checksum   string
}

type UploadPartResult struct {
	PartNumber int32
	ETag       string
	Checksum   string
}

type CompleteMultipartRequest struct {
	Key      string
	UploadID string
	Parts    []CompletedPart
}

type CompletedPart struct {
	PartNumber int32
	ETag       string
	Checksum   string
}
