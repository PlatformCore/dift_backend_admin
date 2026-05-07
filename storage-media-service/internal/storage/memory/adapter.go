// Package memory implements storage.Adapter entirely in memory.
// Zero dependencies, zero disk — perfect for unit tests.
package memory

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	stor "github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

type object struct {
	key          string
	data         []byte
	contentType  string
	contentLen   int64
	etag         string
	metadata     map[string]string
	lastModified time.Time
}

type multipartSession struct {
	key   string
	parts map[int32][]byte
}

type Adapter struct {
	mu      sync.RWMutex
	objects map[string]*object
	parts   map[string]*multipartSession // uploadID → session
}

func New() *Adapter {
	return &Adapter{
		objects: make(map[string]*object),
		parts:   make(map[string]*multipartSession),
	}
}

func (a *Adapter) Provider() stor.Provider { return stor.ProviderMemory }
func (a *Adapter) PublicURL(key string) string {
	return fmt.Sprintf("memory://%s", key)
}
func (a *Adapter) Ping(_ context.Context) error { return nil }
func (a *Adapter) Close() error                 { return nil }

// ── PutObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) PutObject(_ context.Context, req stor.PutObjectRequest) (*stor.PutObjectResult, error) {
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeInvalidInput, "memory: read body")
	}

	etag := fmt.Sprintf("%x", len(data))

	a.mu.Lock()
	a.objects[req.Key] = &object{
		key:          req.Key,
		data:         data,
		contentType:  req.ContentType,
		contentLen:   int64(len(data)),
		etag:         etag,
		metadata:     req.Metadata,
		lastModified: time.Now(),
	}
	a.mu.Unlock()

	return &stor.PutObjectResult{
		Key:      req.Key,
		ETag:     etag,
		Location: a.PublicURL(req.Key),
	}, nil
}

// ── GetObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) GetObject(_ context.Context, key string) (*stor.GetObjectResult, error) {
	a.mu.RLock()
	obj, ok := a.objects[key]
	a.mu.RUnlock()
	if !ok {
		return nil, pkgerrors.New(pkgerrors.CodeNotFound, fmt.Sprintf("memory: not found: %s", key))
	}
	return &stor.GetObjectResult{
		Body:          io.NopCloser(bytes.NewReader(obj.data)),
		ContentType:   obj.contentType,
		ContentLength: obj.contentLen,
		ETag:          obj.etag,
		Metadata:      obj.metadata,
		LastModified:  obj.lastModified,
	}, nil
}

// ── DeleteObject ──────────────────────────────────────────────────────────────

func (a *Adapter) DeleteObject(_ context.Context, key string) error {
	a.mu.Lock()
	delete(a.objects, key)
	a.mu.Unlock()
	return nil
}

func (a *Adapter) DeleteObjects(ctx context.Context, keys []string) error {
	a.mu.Lock()
	for _, k := range keys {
		delete(a.objects, k)
	}
	a.mu.Unlock()
	return nil
}

// ── HeadObject ────────────────────────────────────────────────────────────────

func (a *Adapter) HeadObject(_ context.Context, key string) (*stor.ObjectMeta, error) {
	a.mu.RLock()
	obj, ok := a.objects[key]
	a.mu.RUnlock()
	if !ok {
		return nil, pkgerrors.New(pkgerrors.CodeNotFound, fmt.Sprintf("memory: not found: %s", key))
	}
	return &stor.ObjectMeta{
		Key:           obj.key,
		ContentType:   obj.contentType,
		ContentLength: obj.contentLen,
		ETag:          obj.etag,
		Metadata:      obj.metadata,
		LastModified:  obj.lastModified,
	}, nil
}

func (a *Adapter) Exists(_ context.Context, key string) (bool, error) {
	a.mu.RLock()
	_, ok := a.objects[key]
	a.mu.RUnlock()
	return ok, nil
}

func (a *Adapter) CopyObject(_ context.Context, srcKey, destKey string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	src, ok := a.objects[srcKey]
	if !ok {
		return pkgerrors.New(pkgerrors.CodeNotFound, "memory: src not found")
	}
	dataCopy := make([]byte, len(src.data))
	copy(dataCopy, src.data)
	a.objects[destKey] = &object{
		key:          destKey,
		data:         dataCopy,
		contentType:  src.contentType,
		contentLen:   src.contentLen,
		etag:         src.etag,
		metadata:     src.metadata,
		lastModified: time.Now(),
	}
	return nil
}

// ── ListObjects ───────────────────────────────────────────────────────────────

func (a *Adapter) ListObjects(_ context.Context, req stor.ListRequest) (*stor.ListResult, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	result := &stor.ListResult{}
	maxKeys := int(req.MaxKeys)
	if maxKeys == 0 {
		maxKeys = 1000
	}

	for key, obj := range a.objects {
		if req.Prefix != "" && !strings.HasPrefix(key, req.Prefix) {
			continue
		}
		if len(result.Objects) >= maxKeys {
			result.IsTruncated = true
			break
		}
		result.Objects = append(result.Objects, stor.ObjectMeta{
			Key:           obj.key,
			ContentType:   obj.contentType,
			ContentLength: obj.contentLen,
			ETag:          obj.etag,
			LastModified:  obj.lastModified,
		})
	}
	return result, nil
}

// ── Presigned URLs (always succeed with fake URLs) ────────────────────────────

func (a *Adapter) PresignGetURL(_ context.Context, key string, expiry time.Duration) (string, error) {
	return fmt.Sprintf("memory://signed/%s?op=get&exp=%d", key, time.Now().Add(expiry).Unix()), nil
}
func (a *Adapter) PresignPutURL(_ context.Context, key, _ string, _ int64, expiry time.Duration) (string, error) {
	return fmt.Sprintf("memory://signed/%s?op=put&exp=%d", key, time.Now().Add(expiry).Unix()), nil
}
func (a *Adapter) PresignDeleteURL(_ context.Context, key string, expiry time.Duration) (string, error) {
	return fmt.Sprintf("memory://signed/%s?op=delete&exp=%d", key, time.Now().Add(expiry).Unix()), nil
}

// ── Multipart ─────────────────────────────────────────────────────────────────

func (a *Adapter) CreateMultipartUpload(_ context.Context, req stor.CreateMultipartRequest) (*stor.MultipartUpload, error) {
	uploadID := fmt.Sprintf("mem-mp-%d", time.Now().UnixNano())
	a.mu.Lock()
	a.parts[uploadID] = &multipartSession{key: req.Key, parts: make(map[int32][]byte)}
	a.mu.Unlock()
	return &stor.MultipartUpload{UploadID: uploadID, Key: req.Key}, nil
}

func (a *Adapter) UploadPart(_ context.Context, req stor.UploadPartRequest) (*stor.UploadPartResult, error) {
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	sess, ok := a.parts[req.UploadID]
	if ok {
		sess.parts[req.PartNumber] = data
	}
	a.mu.Unlock()
	if !ok {
		return nil, pkgerrors.New(pkgerrors.CodeNotFound, "memory: multipart session not found")
	}
	return &stor.UploadPartResult{PartNumber: req.PartNumber, ETag: fmt.Sprintf("part-%d", req.PartNumber)}, nil
}

func (a *Adapter) CompleteMultipartUpload(_ context.Context, req stor.CompleteMultipartRequest) (*stor.PutObjectResult, error) {
	a.mu.Lock()
	sess, ok := a.parts[req.UploadID]
	delete(a.parts, req.UploadID)
	a.mu.Unlock()
	if !ok {
		return nil, pkgerrors.New(pkgerrors.CodeNotFound, "memory: multipart session not found")
	}

	var buf bytes.Buffer
	for _, p := range req.Parts {
		buf.Write(sess.parts[p.PartNumber])
	}
	data := buf.Bytes()

	a.mu.Lock()
	a.objects[req.Key] = &object{
		key:          req.Key,
		data:         data,
		contentLen:   int64(len(data)),
		lastModified: time.Now(),
	}
	a.mu.Unlock()

	return &stor.PutObjectResult{Key: req.Key, Location: a.PublicURL(req.Key)}, nil
}

func (a *Adapter) AbortMultipartUpload(_ context.Context, uploadID, _ string) error {
	a.mu.Lock()
	delete(a.parts, uploadID)
	a.mu.Unlock()
	return nil
}

// ── Test helpers ──────────────────────────────────────────────────────────────

// ObjectCount returns the number of stored objects. Useful in tests.
func (a *Adapter) ObjectCount() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.objects)
}

// Reset clears all stored objects. Useful between tests.
func (a *Adapter) Reset() {
	a.mu.Lock()
	a.objects = make(map[string]*object)
	a.parts = make(map[string]*multipartSession)
	a.mu.Unlock()
}
