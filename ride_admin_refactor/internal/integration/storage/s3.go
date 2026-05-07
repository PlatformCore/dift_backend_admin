// internal/infrastructure/storage/s3.go
// S3/MinIO media storage adapter — handles upload, delete, presigned URLs.
package storage

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// S3Config holds the S3/MinIO configuration.
type S3Config struct {
	Bucket       string
	Region       string
	Endpoint     string // For MinIO: "http://localhost:9000"
	CDNBaseURL   string // e.g., "https://cdn.yourapp.com"
	UsePathStyle bool   // MinIO requires path-style
}

// MediaMetadata contains info about an uploaded file.
type MediaMetadata struct {
	S3Key      string
	PublicURL  string
	PresignURL string // temporary signed URL
	Bucket     string
	SizeBytes  int64
	MimeType   string
	ETag       string
	UploadedAt time.Time
}

// S3Store is the S3/MinIO adapter.
type S3Store struct {
	client *s3.Client
	cfg    S3Config
	log    *zap.Logger
}

func NewS3Store(client *s3.Client, cfg S3Config, log *zap.Logger) *S3Store {
	return &S3Store{client: client, cfg: cfg, log: log}
}

// UploadBanner uploads a banner image for a promotion.
// Returns S3 key and public CDN URL.
func (s *S3Store) UploadBanner(ctx context.Context, promoID uuid.UUID, filename string, content []byte, mimeType string) (*MediaMetadata, error) {
	ext := filepath.Ext(filename)
	key := fmt.Sprintf("promotions/%s/banners/%s%s",
		promoID.String(),
		uuid.New().String(),
		ext,
	)
	return s.upload(ctx, key, content, mimeType, map[string]string{
		"promotion_id":      promoID.String(),
		"original_filename": filename,
	})
}

// UploadPartnerMedia uploads media for a partner (logo, cover, gallery).
func (s *S3Store) UploadPartnerMedia(ctx context.Context, partnerID uuid.UUID, mediaType, filename string, content []byte, mimeType string) (*MediaMetadata, error) {
	ext := filepath.Ext(filename)
	key := fmt.Sprintf("partners/%s/%s/%s%s",
		partnerID.String(),
		mediaType,
		uuid.New().String(),
		ext,
	)
	return s.upload(ctx, key, content, mimeType, map[string]string{
		"partner_id": partnerID.String(),
		"media_type": mediaType,
	})
}

// UploadDriverDocument uploads a driver KYC document.
func (s *S3Store) UploadDriverDocument(ctx context.Context, driverID uuid.UUID, docType, filename string, content []byte, mimeType string) (*MediaMetadata, error) {
	ext := filepath.Ext(filename)
	key := fmt.Sprintf("drivers/%s/docs/%s/%s%s",
		driverID.String(),
		docType,
		uuid.New().String(),
		ext,
	)
	// Driver docs are private — no public ACL
	return s.uploadPrivate(ctx, key, content, mimeType, map[string]string{
		"driver_id": driverID.String(),
		"doc_type":  docType,
	})
}

// UploadReport uploads a generated report file.
func (s *S3Store) Upload(ctx context.Context, key string, content []byte, contentType string) (string, error) {
	meta, err := s.upload(ctx, key, content, contentType, nil)
	if err != nil {
		return "", err
	}
	return meta.PublicURL, nil
}

// upload is the internal upload implementation for public files.
func (s *S3Store) upload(ctx context.Context, key string, content []byte, mimeType string, tags map[string]string) (*MediaMetadata, error) {
	input := &s3.PutObjectInput{
		Bucket:      aws.String(s.cfg.Bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(content),
		ContentType: aws.String(mimeType),
		// Public read for media assets
		ACL:          types.ObjectCannedACLPublicRead,
		Metadata:     tags,
		CacheControl: aws.String("public, max-age=31536000"), // 1 year browser cache
	}

	result, err := s.client.PutObject(ctx, input)
	if err != nil {
		s.log.Error("s3 upload failed", zap.String("key", key), zap.Error(err))
		return nil, fmt.Errorf("s3 upload key=%s: %w", key, err)
	}

	publicURL := s.buildPublicURL(key)
	s.log.Info("s3 upload success", zap.String("key", key), zap.String("url", publicURL))

	return &MediaMetadata{
		S3Key:      key,
		PublicURL:  publicURL,
		Bucket:     s.cfg.Bucket,
		SizeBytes:  int64(len(content)),
		MimeType:   mimeType,
		ETag:       aws.ToString(result.ETag),
		UploadedAt: time.Now().UTC(),
	}, nil
}

// uploadPrivate uploads without public ACL (for sensitive docs).
func (s *S3Store) uploadPrivate(ctx context.Context, key string, content []byte, mimeType string, tags map[string]string) (*MediaMetadata, error) {
	input := &s3.PutObjectInput{
		Bucket:      aws.String(s.cfg.Bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(content),
		ContentType: aws.String(mimeType),
		Metadata:    tags,
		// Server-side encryption for sensitive docs
		ServerSideEncryption: types.ServerSideEncryptionAes256,
	}

	result, err := s.client.PutObject(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("s3 private upload key=%s: %w", key, err)
	}

	return &MediaMetadata{
		S3Key:      key,
		Bucket:     s.cfg.Bucket,
		SizeBytes:  int64(len(content)),
		MimeType:   mimeType,
		ETag:       aws.ToString(result.ETag),
		UploadedAt: time.Now().UTC(),
	}, nil
}

// PresignedURL generates a temporary signed URL for private assets (e.g., driver documents).
func (s *S3Store) PresignedURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	presigner := s3.NewPresignClient(s.client)
	req, err := presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.cfg.Bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", fmt.Errorf("presign key=%s: %w", key, err)
	}
	return req.URL, nil
}

// Delete removes a file from S3.
func (s *S3Store) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		s.log.Error("s3 delete failed", zap.String("key", key), zap.Error(err))
		return fmt.Errorf("s3 delete key=%s: %w", key, err)
	}
	s.log.Info("s3 object deleted", zap.String("key", key))
	return nil
}

// DeleteFolder removes all objects under a prefix (e.g., when deleting a promotion).
func (s *S3Store) DeleteFolder(ctx context.Context, prefix string) error {
	// List all objects under prefix
	paginator := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.cfg.Bucket),
		Prefix: aws.String(prefix),
	})

	var objectIDs []types.ObjectIdentifier
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list objects prefix=%s: %w", prefix, err)
		}
		for _, obj := range page.Contents {
			objectIDs = append(objectIDs, types.ObjectIdentifier{Key: obj.Key})
		}
	}

	if len(objectIDs) == 0 {
		return nil
	}

	// Batch delete (max 1000 per request)
	for i := 0; i < len(objectIDs); i += 1000 {
		end := i + 1000
		if end > len(objectIDs) {
			end = len(objectIDs)
		}
		_, err := s.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(s.cfg.Bucket),
			Delete: &types.Delete{Objects: objectIDs[i:end]},
		})
		if err != nil {
			return fmt.Errorf("batch delete: %w", err)
		}
	}

	s.log.Info("s3 folder deleted", zap.String("prefix", prefix), zap.Int("count", len(objectIDs)))
	return nil
}

// CopyObject duplicates a file (useful for banner versioning).
func (s *S3Store) CopyObject(ctx context.Context, srcKey, dstKey string) error {
	_, err := s.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(s.cfg.Bucket),
		CopySource: aws.String(s.cfg.Bucket + "/" + srcKey),
		Key:        aws.String(dstKey),
		ACL:        types.ObjectCannedACLPublicRead,
	})
	return err
}

// buildPublicURL constructs the public URL for an S3 key.
func (s *S3Store) buildPublicURL(key string) string {
	if s.cfg.CDNBaseURL != "" {
		return strings.TrimRight(s.cfg.CDNBaseURL, "/") + "/" + key
	}
	if s.cfg.Endpoint != "" {
		// MinIO
		return fmt.Sprintf("%s/%s/%s", strings.TrimRight(s.cfg.Endpoint, "/"), s.cfg.Bucket, key)
	}
	return fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", s.cfg.Bucket, s.cfg.Region, key)
}
