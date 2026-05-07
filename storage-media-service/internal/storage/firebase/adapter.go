// Package firebase implements storage.Adapter for Firebase Storage.
// Firebase Storage is backed by GCS; this adapter wires Firebase Admin SDK
// for auth while delegating object operations to the GCS adapter.
package firebase

import (
	"context"
	"fmt"
	"time"

	firebaseapp "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/storage"
	"google.golang.org/api/option"

	"github.com/yourorg/storage-media-service/internal/config"
	stor "github.com/yourorg/storage-media-service/internal/storage"
	gcsadapter "github.com/yourorg/storage-media-service/internal/storage/gcs"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

// Adapter wraps Firebase Admin Storage (which is GCS under the hood).
// It delegates all operations to the GCS adapter after Firebase initialisation.
type Adapter struct {
	gcs     *gcsadapter.Adapter
	fbStore *storage.Client
	cfg     config.StorageConfig
}

func New(cfg config.StorageConfig) (*Adapter, error) {
	opts := []option.ClientOption{}
	fbConfig := &firebaseapp.Config{}

	if cfg.FirebaseProjectID != "" {
		fbConfig.ProjectID = cfg.FirebaseProjectID
	}
	if cfg.FirebaseStorageBucket != "" {
		fbConfig.StorageBucket = cfg.FirebaseStorageBucket
		cfg.Bucket = cfg.FirebaseStorageBucket
	}

	switch {
	case cfg.GCSCredentialsFile != "":
		opts = append(opts, option.WithCredentialsFile(cfg.GCSCredentialsFile))
	case cfg.GCSCredentialsJSON != "":
		opts = append(opts, option.WithCredentialsJSON([]byte(cfg.GCSCredentialsJSON)))
	}

	app, err := firebaseapp.NewApp(context.Background(), fbConfig, opts...)
	if err != nil {
		return nil, fmt.Errorf("firebase: init app: %w", err)
	}

	fbStore, err := app.Storage(context.Background())
	if err != nil {
		return nil, fmt.Errorf("firebase: storage client: %w", err)
	}

	// Resolve bucket name via Firebase (falls back to cfg.Bucket)
	if cfg.Bucket == "" {
		bh, bhErr := fbStore.DefaultBucket()
		if bhErr != nil {
			return nil, fmt.Errorf("firebase: default bucket: %w", bhErr)
		}
		attrs, attrErr := bh.Attrs(context.Background())
		if attrErr != nil {
			return nil, fmt.Errorf("firebase: bucket attrs: %w", attrErr)
		}
		cfg.Bucket = attrs.Name
	}

	// Delegate to GCS adapter (Firebase Storage = GCS)
	gcs, err := gcsadapter.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("firebase: gcs adapter: %w", err)
	}

	return &Adapter{gcs: gcs, fbStore: fbStore, cfg: cfg}, nil
}

func (a *Adapter) Provider() stor.Provider { return stor.ProviderFirebase }

func (a *Adapter) PublicURL(key string) string {
	if a.cfg.PublicBaseURL != "" {
		return fmt.Sprintf("%s/%s", a.cfg.PublicBaseURL, key)
	}
	// Firebase Storage public URL format (requires public access rule)
	return fmt.Sprintf(
		"https://firebasestorage.googleapis.com/v0/b/%s/o/%s?alt=media",
		a.cfg.Bucket,
		encodeFirebasePath(key),
	)
}

func (a *Adapter) Ping(ctx context.Context) error { return a.gcs.Ping(ctx) }
func (a *Adapter) Close() error                   { return a.gcs.Close() }

// Firebase download token-based signed URLs
// For production: use Firebase Admin SDK to generate custom download tokens.
func (a *Adapter) PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	bh, err := a.fbStore.DefaultBucket()
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "firebase: bucket handle")
	}
	obj := bh.Object(key)
	// Firebase doesn't expose a direct signed URL method — delegate to GCS signing
	_ = obj
	return a.gcs.PresignGetURL(ctx, key, expiry)
}

func (a *Adapter) PresignPutURL(ctx context.Context, key, ct string, cl int64, expiry time.Duration) (string, error) {
	return a.gcs.PresignPutURL(ctx, key, ct, cl, expiry)
}

func (a *Adapter) PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return a.gcs.PresignDeleteURL(ctx, key, expiry)
}

// All remaining operations delegate directly to GCS adapter.
func (a *Adapter) PutObject(ctx context.Context, req stor.PutObjectRequest) (*stor.PutObjectResult, error) {
	return a.gcs.PutObject(ctx, req)
}
func (a *Adapter) GetObject(ctx context.Context, key string) (*stor.GetObjectResult, error) {
	return a.gcs.GetObject(ctx, key)
}
func (a *Adapter) DeleteObject(ctx context.Context, key string) error {
	return a.gcs.DeleteObject(ctx, key)
}
func (a *Adapter) DeleteObjects(ctx context.Context, keys []string) error {
	return a.gcs.DeleteObjects(ctx, keys)
}
func (a *Adapter) HeadObject(ctx context.Context, key string) (*stor.ObjectMeta, error) {
	return a.gcs.HeadObject(ctx, key)
}
func (a *Adapter) Exists(ctx context.Context, key string) (bool, error) {
	return a.gcs.Exists(ctx, key)
}
func (a *Adapter) CopyObject(ctx context.Context, srcKey, destKey string) error {
	return a.gcs.CopyObject(ctx, srcKey, destKey)
}
func (a *Adapter) ListObjects(ctx context.Context, req stor.ListRequest) (*stor.ListResult, error) {
	return a.gcs.ListObjects(ctx, req)
}
func (a *Adapter) CreateMultipartUpload(ctx context.Context, req stor.CreateMultipartRequest) (*stor.MultipartUpload, error) {
	return a.gcs.CreateMultipartUpload(ctx, req)
}
func (a *Adapter) UploadPart(ctx context.Context, req stor.UploadPartRequest) (*stor.UploadPartResult, error) {
	return a.gcs.UploadPart(ctx, req)
}
func (a *Adapter) CompleteMultipartUpload(ctx context.Context, req stor.CompleteMultipartRequest) (*stor.PutObjectResult, error) {
	return a.gcs.CompleteMultipartUpload(ctx, req)
}
func (a *Adapter) AbortMultipartUpload(ctx context.Context, uploadID, key string) error {
	return a.gcs.AbortMultipartUpload(ctx, uploadID, key)
}

func encodeFirebasePath(key string) string {
	// Firebase URL encodes path separators differently
	encoded := ""
	for _, c := range key {
		if c == '/' {
			encoded += "%2F"
		} else {
			encoded += string(c)
		}
	}
	return encoded
}
