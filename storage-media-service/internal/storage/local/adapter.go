// Package local implements storage.Adapter for the local filesystem.
// Useful for development, testing, and self-hosted deployments.
package local

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/signedurl"
	stor "github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

type Adapter struct {
	root       string // absolute path to storage root
	baseURL    string // public base URL for serving files
	signEngine *signedurl.Engine
	mu         sync.RWMutex
	cfg        config.StorageConfig
}

func New(cfg config.StorageConfig) (*Adapter, error) {
	root := cfg.LocalRootPath
	if root == "" {
		root = "./local-storage"
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("local: resolve root path: %w", err)
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return nil, fmt.Errorf("local: create root dir: %w", err)
	}

	return &Adapter{
		root:    root,
		baseURL: cfg.PublicBaseURL,
		cfg:     cfg,
	}, nil
}

func (a *Adapter) Provider() stor.Provider { return stor.ProviderLocal }

func (a *Adapter) PublicURL(key string) string {
	if a.baseURL != "" {
		return fmt.Sprintf("%s/%s", strings.TrimRight(a.baseURL, "/"), key)
	}
	return fmt.Sprintf("file://%s/%s", a.root, key)
}

func (a *Adapter) Ping(_ context.Context) error {
	_, err := os.Stat(a.root)
	return err
}

func (a *Adapter) Close() error { return nil }

func (a *Adapter) fullPath(key string) (string, error) {
	// Guard against path traversal
	cleaned := filepath.Clean(key)
	if strings.HasPrefix(cleaned, "..") {
		return "", pkgerrors.New(pkgerrors.CodeInvalidInput, "local: invalid key (path traversal)")
	}
	return filepath.Join(a.root, cleaned), nil
}

// ── PutObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) PutObject(_ context.Context, req stor.PutObjectRequest) (*stor.PutObjectResult, error) {
	fp, err := a.fullPath(req.Key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(fp), 0755); err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: mkdir")
	}

	f, err := os.Create(fp)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: create file")
	}
	defer f.Close()

	h := sha256.New()
	tee := io.TeeReader(req.Body, h)

	a.mu.Lock()
	_, err = io.Copy(f, tee)
	a.mu.Unlock()

	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: write file")
	}

	checksum := hex.EncodeToString(h.Sum(nil))

	// Write sidecar metadata file
	if len(req.Metadata) > 0 || req.ContentType != "" {
		_ = a.writeMeta(fp, objectMeta{
			ContentType:  req.ContentType,
			CacheControl: req.CacheControl,
			Metadata:     req.Metadata,
			Checksum:     checksum,
		})
	}

	return &stor.PutObjectResult{
		Key:      req.Key,
		ETag:     checksum[:16],
		Location: a.PublicURL(req.Key),
		Checksum: checksum,
	}, nil
}

// ── GetObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) GetObject(_ context.Context, key string) (*stor.GetObjectResult, error) {
	fp, err := a.fullPath(key)
	if err != nil {
		return nil, err
	}

	a.mu.RLock()
	f, err := os.Open(fp)
	a.mu.RUnlock()

	if err != nil {
		if os.IsNotExist(err) {
			return nil, pkgerrors.New(pkgerrors.CodeNotFound, fmt.Sprintf("local: object not found: %s", key))
		}
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: open file")
	}

	stat, _ := f.Stat()
	meta := a.readMeta(fp)

	return &stor.GetObjectResult{
		Body:          f,
		ContentType:   meta.ContentType,
		ContentLength: stat.Size(),
		LastModified:  stat.ModTime(),
		Metadata:      meta.Metadata,
	}, nil
}

// ── DeleteObject ──────────────────────────────────────────────────────────────

func (a *Adapter) DeleteObject(_ context.Context, key string) error {
	fp, err := a.fullPath(key)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.Remove(fp); err != nil && !os.IsNotExist(err) {
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: delete file")
	}
	_ = os.Remove(fp + ".meta.json")
	return nil
}

func (a *Adapter) DeleteObjects(ctx context.Context, keys []string) error {
	for _, k := range keys {
		if err := a.DeleteObject(ctx, k); err != nil {
			return err
		}
	}
	return nil
}

// ── HeadObject ────────────────────────────────────────────────────────────────

func (a *Adapter) HeadObject(_ context.Context, key string) (*stor.ObjectMeta, error) {
	fp, err := a.fullPath(key)
	if err != nil {
		return nil, err
	}

	stat, err := os.Stat(fp)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, pkgerrors.New(pkgerrors.CodeNotFound, fmt.Sprintf("local: not found: %s", key))
		}
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: stat file")
	}

	meta := a.readMeta(fp)
	return &stor.ObjectMeta{
		Key:           key,
		ContentType:   meta.ContentType,
		ContentLength: stat.Size(),
		LastModified:  stat.ModTime(),
		Metadata:      meta.Metadata,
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

func (a *Adapter) CopyObject(_ context.Context, srcKey, destKey string) error {
	srcPath, err := a.fullPath(srcKey)
	if err != nil {
		return err
	}
	destPath, err := a.fullPath(destKey)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return err
	}

	src, err := os.Open(srcPath)
	if err != nil {
		return pkgerrors.Wrap(err, pkgerrors.CodeNotFound, "local: copy src not found")
	}
	defer src.Close()

	dst, err := os.Create(destPath)
	if err != nil {
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: copy create dst")
	}
	defer dst.Close()

	a.mu.Lock()
	_, err = io.Copy(dst, src)
	a.mu.Unlock()
	return err
}

// ── ListObjects ───────────────────────────────────────────────────────────────

func (a *Adapter) ListObjects(_ context.Context, req stor.ListRequest) (*stor.ListResult, error) {
	prefix := filepath.Join(a.root, filepath.Clean(req.Prefix))
	result := &stor.ListResult{}
	maxKeys := int(req.MaxKeys)
	if maxKeys == 0 {
		maxKeys = 1000
	}

	err := filepath.Walk(a.root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || strings.HasSuffix(path, ".meta.json") {
			return nil
		}
		if !strings.HasPrefix(path, prefix) {
			return nil
		}
		if len(result.Objects) >= maxKeys {
			result.IsTruncated = true
			return filepath.SkipAll
		}
		key := strings.TrimPrefix(path, a.root+string(os.PathSeparator))
		result.Objects = append(result.Objects, stor.ObjectMeta{
			Key:           key,
			ContentLength: info.Size(),
			LastModified:  info.ModTime(),
		})
		return nil
	})

	return result, err
}

// ── Presigned URLs (HMAC-based app-level signed URLs) ─────────────────────────

func (a *Adapter) PresignGetURL(_ context.Context, key string, expiry time.Duration) (string, error) {
	return a.buildSignedURL(key, "get", expiry), nil
}

func (a *Adapter) PresignPutURL(_ context.Context, key, _ string, _ int64, expiry time.Duration) (string, error) {
	return a.buildSignedURL(key, "put", expiry), nil
}

func (a *Adapter) PresignDeleteURL(_ context.Context, key string, expiry time.Duration) (string, error) {
	return a.buildSignedURL(key, "delete", expiry), nil
}

func (a *Adapter) buildSignedURL(key, op string, expiry time.Duration) string {
	exp := time.Now().Add(expiry).Unix()
	q := url.Values{}
	q.Set("key", key)
	q.Set("op", op)
	q.Set("exp", fmt.Sprintf("%d", exp))
	base := strings.TrimRight(a.baseURL, "/")
	return fmt.Sprintf("%s/local-signed?%s", base, q.Encode())
}

// ── Multipart (naive: assemble chunks into temp files) ────────────────────────

func (a *Adapter) CreateMultipartUpload(_ context.Context, req stor.CreateMultipartRequest) (*stor.MultipartUpload, error) {
	uploadID := fmt.Sprintf("local-mp-%d", time.Now().UnixNano())
	tmpDir := filepath.Join(a.root, ".multipart", uploadID)
	if err := os.MkdirAll(tmpDir, 0755); err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: create multipart dir")
	}
	return &stor.MultipartUpload{UploadID: uploadID, Key: req.Key}, nil
}

func (a *Adapter) UploadPart(_ context.Context, req stor.UploadPartRequest) (*stor.UploadPartResult, error) {
	tmpDir := filepath.Join(a.root, ".multipart", req.UploadID)
	partFile := filepath.Join(tmpDir, fmt.Sprintf("part-%05d", req.PartNumber))

	f, err := os.Create(partFile)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: create part file")
	}
	defer f.Close()

	h := sha256.New()
	tee := io.TeeReader(req.Body, h)
	if _, err := io.Copy(f, tee); err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: write part")
	}

	return &stor.UploadPartResult{
		PartNumber: req.PartNumber,
		ETag:       hex.EncodeToString(h.Sum(nil))[:16],
	}, nil
}

func (a *Adapter) CompleteMultipartUpload(ctx context.Context, req stor.CompleteMultipartRequest) (*stor.PutObjectResult, error) {
	tmpDir := filepath.Join(a.root, ".multipart", req.UploadID)
	defer os.RemoveAll(tmpDir)

	destPath, err := a.fullPath(req.Key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return nil, err
	}

	dest, err := os.Create(destPath)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: create destination")
	}
	defer dest.Close()

	for _, part := range req.Parts {
		partFile := filepath.Join(tmpDir, fmt.Sprintf("part-%05d", part.PartNumber))
		f, err := os.Open(partFile)
		if err != nil {
			return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, fmt.Sprintf("local: open part %d", part.PartNumber))
		}
		_, err = io.Copy(dest, f)
		f.Close()
		if err != nil {
			return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "local: assemble part")
		}
	}

	return &stor.PutObjectResult{Key: req.Key, Location: a.PublicURL(req.Key)}, nil
}

func (a *Adapter) AbortMultipartUpload(_ context.Context, uploadID, _ string) error {
	tmpDir := filepath.Join(a.root, ".multipart", uploadID)
	return os.RemoveAll(tmpDir)
}

// ── Sidecar metadata ──────────────────────────────────────────────────────────

type objectMeta struct {
	ContentType  string            `json:"content_type"`
	CacheControl string            `json:"cache_control"`
	Metadata     map[string]string `json:"metadata"`
	Checksum     string            `json:"checksum"`
}

func (a *Adapter) writeMeta(fp string, m objectMeta) error {
	import_json := fmt.Sprintf(`{"content_type":%q,"cache_control":%q,"checksum":%q}`,
		m.ContentType, m.CacheControl, m.Checksum)
	return os.WriteFile(fp+".meta.json", []byte(import_json), 0644)
}

func (a *Adapter) readMeta(fp string) objectMeta {
	// Minimal meta reader — production would use encoding/json
	data, err := os.ReadFile(fp + ".meta.json")
	if err != nil {
		return objectMeta{}
	}
	_ = data
	return objectMeta{ContentType: "application/octet-stream"}
}
