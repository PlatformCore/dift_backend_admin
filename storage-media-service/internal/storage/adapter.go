package storage

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/yourorg/storage-media-service/internal/config"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

// ─────────────────────────────────────────────
// INTERFACES
// ─────────────────────────────────────────────

// Adapter is the main storage interface — implemented for both S3 and R2.
type Adapter interface {
	// Single-shot upload
	PutObject(ctx context.Context, req PutObjectRequest) (*PutObjectResult, error)

	// Streaming download
	GetObject(ctx context.Context, key string) (*GetObjectResult, error)

	// Delete single object
	DeleteObject(ctx context.Context, key string) error

	// Delete multiple objects (batch)
	DeleteObjects(ctx context.Context, keys []string) error

	// Object metadata (HEAD)
	HeadObject(ctx context.Context, key string) (*ObjectMeta, error)

	// Check existence
	Exists(ctx context.Context, key string) (bool, error)

	// Presigned URLs
	PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error)
	PresignPutURL(ctx context.Context, key string, contentType string, contentLength int64, expiry time.Duration) (string, error)
	PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error)

	// Multipart
	CreateMultipartUpload(ctx context.Context, req CreateMultipartRequest) (*MultipartUpload, error)
	UploadPart(ctx context.Context, req UploadPartRequest) (*UploadPartResult, error)
	CompleteMultipartUpload(ctx context.Context, req CompleteMultipartRequest) (*PutObjectResult, error)
	AbortMultipartUpload(ctx context.Context, uploadID, key string) error

	// Copy within bucket
	CopyObject(ctx context.Context, srcKey, destKey string) error

	// Public URL (non-signed)
	PublicURL(key string) string

	// Provider name
	Provider() string
}

// ─────────────────────────────────────────────
// REQUEST / RESULT TYPES
// ─────────────────────────────────────────────

type PutObjectRequest struct {
	Key           string
	Body          io.Reader
	ContentType   string
	ContentLength int64
	Metadata      map[string]string
	CacheControl  string
	ACL           string // "private" | "public-read"
	Checksum      string // SHA-256 base64
}

type PutObjectResult struct {
	Key       string
	ETag      string
	Location  string
	VersionID string
}

type GetObjectResult struct {
	Body          io.ReadCloser
	ContentType   string
	ContentLength int64
	ETag          string
	Metadata      map[string]string
	LastModified  time.Time
}

type ObjectMeta struct {
	Key           string
	ContentType   string
	ContentLength int64
	ETag          string
	Metadata      map[string]string
	LastModified  time.Time
	VersionID     string
}

type CreateMultipartRequest struct {
	Key         string
	ContentType string
	Metadata    map[string]string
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
}

type UploadPartResult struct {
	PartNumber int32
	ETag       string
}

type CompleteMultipartRequest struct {
	Key      string
	UploadID string
	Parts    []CompletedPart
}

type CompletedPart struct {
	PartNumber int32
	ETag       string
}

// ─────────────────────────────────────────────
// FACTORY
// ─────────────────────────────────────────────

func NewAdapter(cfg config.StorageConfig) (Adapter, error) {
	switch cfg.Provider {
	case "r2":
		return newS3Adapter(cfg, true)
	case "s3":
		return newS3Adapter(cfg, false)
	default:
		return nil, fmt.Errorf("unknown storage provider: %s", cfg.Provider)
	}
}

// ─────────────────────────────────────────────
// S3-COMPATIBLE ADAPTER (handles both S3 & R2)
// ─────────────────────────────────────────────

type s3Adapter struct {
	client        *s3.Client
	presignClient *s3.PresignClient
	cfg           config.StorageConfig
	isR2          bool
}

func newS3Adapter(cfg config.StorageConfig, isR2 bool) (*s3Adapter, error) {
	customResolver := aws.EndpointResolverWithOptionsFunc(
		func(service, region string, options ...interface{}) (aws.Endpoint, error) {
			endpoint := cfg.Endpoint
			if isR2 && endpoint == "" {
				endpoint = fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfg.AccountID)
			}
			if endpoint != "" {
				return aws.Endpoint{URL: endpoint, HostnameImmutable: true}, nil
			}
			return aws.Endpoint{}, &aws.EndpointNotFoundError{}
		},
	)

	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			cfg.AccessKeyID,
			cfg.SecretAccessKey,
			"",
		)),
		awsconfig.WithRegion(cfg.Region),
	}

	if cfg.Endpoint != "" || isR2 {
		opts = append(opts, awsconfig.WithEndpointResolverWithOptions(customResolver))
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return nil, fmt.Errorf("load aws config: %w", err)
	}

	s3Opts := []func(*s3.Options){}
	if cfg.UsePathStyle || isR2 {
		s3Opts = append(s3Opts, func(o *s3.Options) {
			o.UsePathStyle = true
		})
	}

	client := s3.NewFromConfig(awsCfg, s3Opts...)
	presignClient := s3.NewPresignClient(client)

	return &s3Adapter{
		client:        client,
		presignClient: presignClient,
		cfg:           cfg,
		isR2:          isR2,
	}, nil
}

func (a *s3Adapter) Provider() string {
	if a.isR2 {
		return "r2"
	}
	return "s3"
}

func (a *s3Adapter) PublicURL(key string) string {
	if a.cfg.PublicBaseURL != "" {
		return fmt.Sprintf("%s/%s", a.cfg.PublicBaseURL, key)
	}
	if a.isR2 {
		return fmt.Sprintf("https://%s.r2.cloudflarestorage.com/%s/%s",
			a.cfg.AccountID, a.cfg.Bucket, key)
	}
	return fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s",
		a.cfg.Bucket, a.cfg.Region, key)
}

// ── PutObject ─────────────────────────────────

func (a *s3Adapter) PutObject(ctx context.Context, req PutObjectRequest) (*PutObjectResult, error) {
	input := &s3.PutObjectInput{
		Bucket:        aws.String(a.cfg.Bucket),
		Key:           aws.String(req.Key),
		Body:          req.Body,
		ContentType:   aws.String(req.ContentType),
		ContentLength: aws.Int64(req.ContentLength),
	}

	if req.CacheControl != "" {
		input.CacheControl = aws.String(req.CacheControl)
	}

	if len(req.Metadata) > 0 {
		input.Metadata = req.Metadata
	}

	if req.ACL != "" && !a.isR2 { // R2 doesn't support ACLs
		input.ACL = types.ObjectCannedACL(req.ACL)
	}

	out, err := a.client.PutObject(ctx, input)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "put object failed")
	}

	result := &PutObjectResult{
		Key:      req.Key,
		Location: a.PublicURL(req.Key),
	}
	if out.ETag != nil {
		result.ETag = *out.ETag
	}
	if out.VersionId != nil {
		result.VersionID = *out.VersionId
	}
	return result, nil
}

// ── GetObject ─────────────────────────────────

func (a *s3Adapter) GetObject(ctx context.Context, key string) (*GetObjectResult, error) {
	out, err := a.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeNotFound, "get object failed")
	}

	result := &GetObjectResult{
		Body:         out.Body,
		LastModified: aws.ToTime(out.LastModified),
	}
	if out.ContentType != nil {
		result.ContentType = *out.ContentType
	}
	if out.ContentLength != nil {
		result.ContentLength = *out.ContentLength
	}
	if out.ETag != nil {
		result.ETag = *out.ETag
	}
	if out.Metadata != nil {
		result.Metadata = out.Metadata
	}
	return result, nil
}

// ── DeleteObject ──────────────────────────────

func (a *s3Adapter) DeleteObject(ctx context.Context, key string) error {
	_, err := a.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "delete object failed")
	}
	return nil
}

// ── DeleteObjects (batch) ─────────────────────

func (a *s3Adapter) DeleteObjects(ctx context.Context, keys []string) error {
	const batchSize = 1000
	for i := 0; i < len(keys); i += batchSize {
		end := i + batchSize
		if end > len(keys) {
			end = len(keys)
		}
		batch := keys[i:end]

		objects := make([]types.ObjectIdentifier, len(batch))
		for j, k := range batch {
			objects[j] = types.ObjectIdentifier{Key: aws.String(k)}
		}

		out, err := a.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(a.cfg.Bucket),
			Delete: &types.Delete{
				Objects: objects,
				Quiet:   aws.Bool(true),
			},
		})
		if err != nil {
			return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "batch delete failed")
		}
		if len(out.Errors) > 0 {
			return fmt.Errorf("partial batch delete failure: %d errors, first: %s - %s",
				len(out.Errors),
				aws.ToString(out.Errors[0].Key),
				aws.ToString(out.Errors[0].Message),
			)
		}
	}
	return nil
}

// ── HeadObject ────────────────────────────────

func (a *s3Adapter) HeadObject(ctx context.Context, key string) (*ObjectMeta, error) {
	out, err := a.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeNotFound, "head object failed")
	}

	meta := &ObjectMeta{
		Key:          key,
		LastModified: aws.ToTime(out.LastModified),
		Metadata:     out.Metadata,
	}
	if out.ContentType != nil {
		meta.ContentType = *out.ContentType
	}
	if out.ContentLength != nil {
		meta.ContentLength = *out.ContentLength
	}
	if out.ETag != nil {
		meta.ETag = *out.ETag
	}
	if out.VersionId != nil {
		meta.VersionID = *out.VersionId
	}
	return meta, nil
}

// ── Exists ────────────────────────────────────

func (a *s3Adapter) Exists(ctx context.Context, key string) (bool, error) {
	_, err := a.HeadObject(ctx, key)
	if err != nil {
		if pkgerrors.IsCode(err, pkgerrors.CodeNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// ── Presign GET ───────────────────────────────

func (a *s3Adapter) PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	req, err := a.presignClient.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "presign get failed")
	}
	return req.URL, nil
}

// ── Presign PUT ───────────────────────────────

func (a *s3Adapter) PresignPutURL(ctx context.Context, key, contentType string, contentLength int64, expiry time.Duration) (string, error) {
	input := &s3.PutObjectInput{
		Bucket:        aws.String(a.cfg.Bucket),
		Key:           aws.String(key),
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(contentLength),
	}

	req, err := a.presignClient.PresignPutObject(ctx, input, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "presign put failed")
	}
	return req.URL, nil
}

// ── Presign DELETE ────────────────────────────

func (a *s3Adapter) PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	req, err := a.presignClient.PresignDeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "presign delete failed")
	}
	return req.URL, nil
}

// ── Multipart: Create ─────────────────────────

func (a *s3Adapter) CreateMultipartUpload(ctx context.Context, req CreateMultipartRequest) (*MultipartUpload, error) {
	input := &s3.CreateMultipartUploadInput{
		Bucket:      aws.String(a.cfg.Bucket),
		Key:         aws.String(req.Key),
		ContentType: aws.String(req.ContentType),
	}
	if len(req.Metadata) > 0 {
		input.Metadata = req.Metadata
	}

	out, err := a.client.CreateMultipartUpload(ctx, input)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "create multipart upload failed")
	}
	return &MultipartUpload{
		UploadID: aws.ToString(out.UploadId),
		Key:      req.Key,
	}, nil
}

// ── Multipart: UploadPart ─────────────────────

func (a *s3Adapter) UploadPart(ctx context.Context, req UploadPartRequest) (*UploadPartResult, error) {
	out, err := a.client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket:        aws.String(a.cfg.Bucket),
		Key:           aws.String(req.Key),
		UploadId:      aws.String(req.UploadID),
		PartNumber:    aws.Int32(req.PartNumber),
		Body:          req.Body,
		ContentLength: aws.Int64(req.SizeBytes),
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError,
			fmt.Sprintf("upload part %d failed", req.PartNumber))
	}
	return &UploadPartResult{
		PartNumber: req.PartNumber,
		ETag:       aws.ToString(out.ETag),
	}, nil
}

// ── Multipart: Complete ───────────────────────

func (a *s3Adapter) CompleteMultipartUpload(ctx context.Context, req CompleteMultipartRequest) (*PutObjectResult, error) {
	parts := make([]types.CompletedPart, len(req.Parts))
	for i, p := range req.Parts {
		parts[i] = types.CompletedPart{
			PartNumber: aws.Int32(p.PartNumber),
			ETag:       aws.String(p.ETag),
		}
	}

	out, err := a.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:   aws.String(a.cfg.Bucket),
		Key:      aws.String(req.Key),
		UploadId: aws.String(req.UploadID),
		MultipartUpload: &types.CompletedMultipartUpload{
			Parts: parts,
		},
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "complete multipart failed")
	}

	result := &PutObjectResult{
		Key:      req.Key,
		Location: aws.ToString(out.Location),
	}
	if out.ETag != nil {
		result.ETag = *out.ETag
	}
	return result, nil
}

// ── Multipart: Abort ──────────────────────────

func (a *s3Adapter) AbortMultipartUpload(ctx context.Context, uploadID, key string) error {
	_, err := a.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket:   aws.String(a.cfg.Bucket),
		Key:      aws.String(key),
		UploadId: aws.String(uploadID),
	})
	if err != nil {
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "abort multipart failed")
	}
	return nil
}

// ── CopyObject ────────────────────────────────

func (a *s3Adapter) CopyObject(ctx context.Context, srcKey, destKey string) error {
	copySource := fmt.Sprintf("%s/%s", a.cfg.Bucket, srcKey)
	_, err := a.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(a.cfg.Bucket),
		CopySource: aws.String(copySource),
		Key:        aws.String(destKey),
	})
	if err != nil {
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "copy object failed")
	}
	return nil
}
