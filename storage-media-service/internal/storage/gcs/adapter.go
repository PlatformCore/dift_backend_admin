// Package gcs implements storage.Adapter for Google Cloud Storage.
package gcs

import (
	"context"
	"fmt"
	"io"
	"time"

	"cloud.google.com/go/storage"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"

	"github.com/yourorg/storage-media-service/internal/config"
	stor "github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

type Adapter struct {
	client *storage.Client
	bucket *storage.BucketHandle
	cfg    config.StorageConfig
}

func New(cfg config.StorageConfig) (*Adapter, error) {
	opts := []option.ClientOption{}

	switch {
	case cfg.GCSCredentialsFile != "":
		opts = append(opts, option.WithCredentialsFile(cfg.GCSCredentialsFile))
	case cfg.GCSCredentialsJSON != "":
		opts = append(opts, option.WithCredentialsJSON([]byte(cfg.GCSCredentialsJSON)))
		// else: use Application Default Credentials (ADC) — works on GCP automatically
	}

	client, err := storage.NewClient(context.Background(), opts...)
	if err != nil {
		return nil, fmt.Errorf("gcs: new client: %w", err)
	}

	return &Adapter{
		client: client,
		bucket: client.Bucket(cfg.Bucket),
		cfg:    cfg,
	}, nil
}

func (a *Adapter) Provider() stor.Provider { return stor.ProviderGCS }

func (a *Adapter) PublicURL(key string) string {
	if a.cfg.PublicBaseURL != "" {
		return fmt.Sprintf("%s/%s", a.cfg.PublicBaseURL, key)
	}
	return fmt.Sprintf("https://storage.googleapis.com/%s/%s", a.cfg.Bucket, key)
}

func (a *Adapter) Ping(ctx context.Context) error {
	_, err := a.bucket.Attrs(ctx)
	return err
}

func (a *Adapter) Close() error { return a.client.Close() }

// ── PutObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) PutObject(ctx context.Context, req stor.PutObjectRequest) (*stor.PutObjectResult, error) {
	obj := a.bucket.Object(req.Key)
	w := obj.NewWriter(ctx)
	w.ContentType = req.ContentType
	w.CacheControl = req.CacheControl

	if len(req.Metadata) > 0 {
		w.Metadata = req.Metadata
	}
	if req.ACL == "public-read" {
		w.PredefinedACL = "publicRead"
	}

	if _, err := io.Copy(w, req.Body); err != nil {
		w.Close()
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: write object")
	}
	if err := w.Close(); err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: close writer")
	}

	attrs, err := obj.Attrs(ctx)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: get attrs after put")
	}

	return &stor.PutObjectResult{
		Key:      req.Key,
		ETag:     fmt.Sprintf("%x", attrs.MD5),
		Location: a.PublicURL(req.Key),
	}, nil
}

// ── GetObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) GetObject(ctx context.Context, key string) (*stor.GetObjectResult, error) {
	obj := a.bucket.Object(key)
	r, err := obj.NewReader(ctx)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeNotFound, "gcs: get object")
	}

	attrs := r.Attrs
	return &stor.GetObjectResult{
		Body:          r,
		ContentType:   attrs.ContentType,
		ContentLength: attrs.Size,
		LastModified:  attrs.LastModified,
	}, nil
}

// ── DeleteObject ──────────────────────────────────────────────────────────────

func (a *Adapter) DeleteObject(ctx context.Context, key string) error {
	err := a.bucket.Object(key).Delete(ctx)
	if err != nil {
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: delete object")
	}
	return nil
}

// ── DeleteObjects (batch) ─────────────────────────────────────────────────────

func (a *Adapter) DeleteObjects(ctx context.Context, keys []string) error {
	// GCS has no batch delete API — fan out with limited concurrency
	errCh := make(chan error, len(keys))
	sem := make(chan struct{}, 20)
	for _, key := range keys {
		key := key
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			if err := a.DeleteObject(ctx, key); err != nil {
				errCh <- err
			}
		}()
	}
	// Drain semaphore
	for i := 0; i < cap(sem); i++ {
		sem <- struct{}{}
	}
	close(errCh)
	for err := range errCh {
		if err != nil {
			return err
		}
	}
	return nil
}

// ── HeadObject ────────────────────────────────────────────────────────────────

func (a *Adapter) HeadObject(ctx context.Context, key string) (*stor.ObjectMeta, error) {
	attrs, err := a.bucket.Object(key).Attrs(ctx)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeNotFound, "gcs: head object")
	}
	return &stor.ObjectMeta{
		Key:           key,
		ContentType:   attrs.ContentType,
		ContentLength: attrs.Size,
		ETag:          fmt.Sprintf("%x", attrs.MD5),
		Metadata:      attrs.Metadata,
		LastModified:  attrs.Updated,
		StorageClass:  attrs.StorageClass,
	}, nil
}

func (a *Adapter) Exists(ctx context.Context, key string) (bool, error) {
	_, err := a.HeadObject(ctx, key)
	if err != nil {
		if pkgerrors.IsCode(err, pkgerrors.CodeNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// ── CopyObject ────────────────────────────────────────────────────────────────

func (a *Adapter) CopyObject(ctx context.Context, srcKey, destKey string) error {
	src := a.bucket.Object(srcKey)
	dst := a.bucket.Object(destKey)
	_, err := dst.CopierFrom(src).Run(ctx)
	if err != nil {
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: copy object")
	}
	return nil
}

// ── ListObjects ───────────────────────────────────────────────────────────────

func (a *Adapter) ListObjects(ctx context.Context, req stor.ListRequest) (*stor.ListResult, error) {
	query := &storage.Query{Prefix: req.Prefix, Delimiter: req.Delimiter}
	if req.StartAfter != "" {
		query.StartOffset = req.StartAfter
	}

	it := a.bucket.Objects(ctx, query)
	result := &stor.ListResult{}
	maxKeys := int(req.MaxKeys)
	if maxKeys == 0 {
		maxKeys = 1000
	}

	for {
		if len(result.Objects) >= maxKeys {
			result.IsTruncated = true
			break
		}
		attrs, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: list objects")
		}
		if attrs.Prefix != "" {
			result.CommonPrefixes = append(result.CommonPrefixes, attrs.Prefix)
			continue
		}
		result.Objects = append(result.Objects, stor.ObjectMeta{
			Key:           attrs.Name,
			ContentType:   attrs.ContentType,
			ContentLength: attrs.Size,
			ETag:          fmt.Sprintf("%x", attrs.MD5),
			LastModified:  attrs.Updated,
			StorageClass:  attrs.StorageClass,
		})
	}
	return result, nil
}

// ── Presigned URLs ────────────────────────────────────────────────────────────

func (a *Adapter) PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	opts := &storage.SignedURLOptions{
		Method:  "GET",
		Expires: time.Now().Add(expiry),
		Scheme:  storage.SigningSchemeV4,
	}
	url, err := a.bucket.SignedURL(key, opts)
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: presign get")
	}
	return url, nil
}

func (a *Adapter) PresignPutURL(ctx context.Context, key, contentType string, _ int64, expiry time.Duration) (string, error) {
	opts := &storage.SignedURLOptions{
		Method:      "PUT",
		Expires:     time.Now().Add(expiry),
		ContentType: contentType,
		Scheme:      storage.SigningSchemeV4,
	}
	url, err := a.bucket.SignedURL(key, opts)
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: presign put")
	}
	return url, nil
}

func (a *Adapter) PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	opts := &storage.SignedURLOptions{
		Method:  "DELETE",
		Expires: time.Now().Add(expiry),
		Scheme:  storage.SigningSchemeV4,
	}
	url, err := a.bucket.SignedURL(key, opts)
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "gcs: presign delete")
	}
	return url, nil
}

// ── Multipart (GCS uses resumable uploads, mapped to multipart interface) ──────

func (a *Adapter) CreateMultipartUpload(ctx context.Context, req stor.CreateMultipartRequest) (*stor.MultipartUpload, error) {
	// GCS resumable upload session URI serves as the "upload ID"
	// In production: use storage.NewWriter + writer.ChunkSize for streaming
	// Here we return a synthetic upload ID using the key as session reference
	return &stor.MultipartUpload{UploadID: req.Key + ":resumable", Key: req.Key}, nil
}

func (a *Adapter) UploadPart(ctx context.Context, req stor.UploadPartRequest) (*stor.UploadPartResult, error) {
	// For GCS, parts are appended via the resumable upload session
	// Full implementation requires tracking byte offsets per session
	return &stor.UploadPartResult{PartNumber: req.PartNumber, ETag: fmt.Sprintf("part-%d", req.PartNumber)}, nil
}

func (a *Adapter) CompleteMultipartUpload(ctx context.Context, req stor.CompleteMultipartRequest) (*stor.PutObjectResult, error) {
	// In a full implementation, finalize the resumable upload session
	return &stor.PutObjectResult{Key: req.Key, Location: a.PublicURL(req.Key)}, nil
}

func (a *Adapter) AbortMultipartUpload(ctx context.Context, uploadID, key string) error {
	return a.DeleteObject(ctx, key)
}
