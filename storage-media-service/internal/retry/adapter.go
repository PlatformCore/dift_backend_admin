package retry

import (
	"context"
	"time"

	stor "github.com/yourorg/storage-media-service/internal/storage"
)

// AdapterWithRetry wraps a storage.Adapter and retries transient errors automatically.
type AdapterWithRetry struct {
	inner stor.Adapter
	cfg   Config
}

func WrapAdapter(inner stor.Adapter, cfg Config) *AdapterWithRetry {
	return &AdapterWithRetry{inner: inner, cfg: cfg}
}

func (a *AdapterWithRetry) Provider() stor.Provider     { return a.inner.Provider() }
func (a *AdapterWithRetry) PublicURL(key string) string { return a.inner.PublicURL(key) }
func (a *AdapterWithRetry) Close() error                { return a.inner.Close() }

func (a *AdapterWithRetry) Ping(ctx context.Context) error {
	return Do(ctx, a.cfg, func() error { return a.inner.Ping(ctx) })
}

func (a *AdapterWithRetry) PutObject(ctx context.Context, req stor.PutObjectRequest) (*stor.PutObjectResult, error) {
	return DoWithResult(ctx, a.cfg, func() (*stor.PutObjectResult, error) {
		return a.inner.PutObject(ctx, req)
	})
}

func (a *AdapterWithRetry) GetObject(ctx context.Context, key string) (*stor.GetObjectResult, error) {
	return DoWithResult(ctx, a.cfg, func() (*stor.GetObjectResult, error) {
		return a.inner.GetObject(ctx, key)
	})
}

func (a *AdapterWithRetry) DeleteObject(ctx context.Context, key string) error {
	return Do(ctx, a.cfg, func() error { return a.inner.DeleteObject(ctx, key) })
}

func (a *AdapterWithRetry) DeleteObjects(ctx context.Context, keys []string) error {
	return Do(ctx, a.cfg, func() error { return a.inner.DeleteObjects(ctx, keys) })
}

func (a *AdapterWithRetry) HeadObject(ctx context.Context, key string) (*stor.ObjectMeta, error) {
	return DoWithResult(ctx, a.cfg, func() (*stor.ObjectMeta, error) {
		return a.inner.HeadObject(ctx, key)
	})
}

func (a *AdapterWithRetry) Exists(ctx context.Context, key string) (bool, error) {
	return DoWithResult(ctx, a.cfg, func() (bool, error) {
		return a.inner.Exists(ctx, key)
	})
}

func (a *AdapterWithRetry) CopyObject(ctx context.Context, src, dst string) error {
	return Do(ctx, a.cfg, func() error { return a.inner.CopyObject(ctx, src, dst) })
}

func (a *AdapterWithRetry) ListObjects(ctx context.Context, req stor.ListRequest) (*stor.ListResult, error) {
	return DoWithResult(ctx, a.cfg, func() (*stor.ListResult, error) {
		return a.inner.ListObjects(ctx, req)
	})
}

func (a *AdapterWithRetry) PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return DoWithResult(ctx, a.cfg, func() (string, error) {
		return a.inner.PresignGetURL(ctx, key, expiry)
	})
}

func (a *AdapterWithRetry) PresignPutURL(ctx context.Context, key, ct string, cl int64, expiry time.Duration) (string, error) {
	return DoWithResult(ctx, a.cfg, func() (string, error) {
		return a.inner.PresignPutURL(ctx, key, ct, cl, expiry)
	})
}

func (a *AdapterWithRetry) PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return DoWithResult(ctx, a.cfg, func() (string, error) {
		return a.inner.PresignDeleteURL(ctx, key, expiry)
	})
}

func (a *AdapterWithRetry) CreateMultipartUpload(ctx context.Context, req stor.CreateMultipartRequest) (*stor.MultipartUpload, error) {
	return DoWithResult(ctx, a.cfg, func() (*stor.MultipartUpload, error) {
		return a.inner.CreateMultipartUpload(ctx, req)
	})
}

func (a *AdapterWithRetry) UploadPart(ctx context.Context, req stor.UploadPartRequest) (*stor.UploadPartResult, error) {
	return DoWithResult(ctx, a.cfg, func() (*stor.UploadPartResult, error) {
		return a.inner.UploadPart(ctx, req)
	})
}

func (a *AdapterWithRetry) CompleteMultipartUpload(ctx context.Context, req stor.CompleteMultipartRequest) (*stor.PutObjectResult, error) {
	return DoWithResult(ctx, a.cfg, func() (*stor.PutObjectResult, error) {
		return a.inner.CompleteMultipartUpload(ctx, req)
	})
}

func (a *AdapterWithRetry) AbortMultipartUpload(ctx context.Context, uploadID, key string) error {
	return Do(ctx, a.cfg, func() error { return a.inner.AbortMultipartUpload(ctx, uploadID, key) })
}
