// Package repository defines the persistence layer for media objects and upload sessions.
// Provides an interface + in-memory implementation (swap with Postgres/Firestore/Redis as needed).
package repository

import (
	"context"
	"sync"
	"time"

	"github.com/yourorg/storage-media-service/internal/model"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

// ─────────────────────────────────────────────────────────────────────────────
// INTERFACES
// ─────────────────────────────────────────────────────────────────────────────

// MediaRepository persists MediaObject records.
type MediaRepository interface {
	Save(ctx context.Context, obj *model.MediaObject) error
	FindByID(ctx context.Context, id string) (*model.MediaObject, error)
	FindByChecksum(ctx context.Context, checksum string) (*model.MediaObject, error)
	FindByStorageKey(ctx context.Context, key string) (*model.MediaObject, error)
	List(ctx context.Context, req ListMediaRequest) (*ListMediaResult, error)
	Delete(ctx context.Context, id string) error
	Update(ctx context.Context, obj *model.MediaObject) error
}

// UploadRepository persists UploadSession records.
type UploadRepository interface {
	Save(ctx context.Context, s *model.UploadSession) error
	FindByID(ctx context.Context, id string) (*model.UploadSession, error)
	UpdateStatus(ctx context.Context, id string, status model.UploadStatus, errMsg string) error
	Delete(ctx context.Context, id string) error
	// Cleanup stale pending sessions older than ttl
	PurgeStaleSessions(ctx context.Context, ttl time.Duration) (int, error)
}

type ListMediaRequest struct {
	Prefix   string
	Page     int
	PageSize int
}

type ListMediaResult struct {
	Items      []*model.MediaObject
	TotalCount int
	Page       int
	PageSize   int
}

// ─────────────────────────────────────────────────────────────────────────────
// IN-MEMORY IMPLEMENTATIONS (production: swap with Postgres / Firestore)
// ─────────────────────────────────────────────────────────────────────────────

// --- Media ---

type InMemoryMediaRepository struct {
	mu     sync.RWMutex
	byID   map[string]*model.MediaObject
	byKey  map[string]string // storageKey → id
	byHash map[string]string // checksum → id
}

func NewInMemoryMediaRepository() *InMemoryMediaRepository {
	return &InMemoryMediaRepository{
		byID:   make(map[string]*model.MediaObject),
		byKey:  make(map[string]string),
		byHash: make(map[string]string),
	}
}

func (r *InMemoryMediaRepository) Save(ctx context.Context, obj *model.MediaObject) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byID[obj.ID] = obj
	if obj.StorageKey != "" {
		r.byKey[obj.StorageKey] = obj.ID
	}
	if obj.Checksum != "" {
		r.byHash[obj.Checksum] = obj.ID
	}
	return nil
}

func (r *InMemoryMediaRepository) FindByID(ctx context.Context, id string) (*model.MediaObject, error) {
	r.mu.RLock()
	obj, ok := r.byID[id]
	r.mu.RUnlock()
	if !ok {
		return nil, pkgerrors.Errorf(pkgerrors.CodeNotFound, "media object %s not found", id)
	}
	return obj, nil
}

func (r *InMemoryMediaRepository) FindByChecksum(ctx context.Context, checksum string) (*model.MediaObject, error) {
	r.mu.RLock()
	id, ok := r.byHash[checksum]
	r.mu.RUnlock()
	if !ok {
		return nil, pkgerrors.New(pkgerrors.CodeNotFound, "no media object with that checksum")
	}
	return r.FindByID(ctx, id)
}

func (r *InMemoryMediaRepository) FindByStorageKey(ctx context.Context, key string) (*model.MediaObject, error) {
	r.mu.RLock()
	id, ok := r.byKey[key]
	r.mu.RUnlock()
	if !ok {
		return nil, pkgerrors.New(pkgerrors.CodeNotFound, "no media object with that storage key")
	}
	return r.FindByID(ctx, id)
}

func (r *InMemoryMediaRepository) List(ctx context.Context, req ListMediaRequest) (*ListMediaResult, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	all := make([]*model.MediaObject, 0, len(r.byID))
	for _, obj := range r.byID {
		all = append(all, obj)
	}

	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	page := req.Page
	if page <= 0 {
		page = 1
	}

	start := (page - 1) * pageSize
	end := start + pageSize
	if start >= len(all) {
		return &ListMediaResult{Items: []*model.MediaObject{}, TotalCount: len(all), Page: page, PageSize: pageSize}, nil
	}
	if end > len(all) {
		end = len(all)
	}

	return &ListMediaResult{
		Items:      all[start:end],
		TotalCount: len(all),
		Page:       page,
		PageSize:   pageSize,
	}, nil
}

func (r *InMemoryMediaRepository) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	obj, ok := r.byID[id]
	if !ok {
		return nil
	}
	delete(r.byID, id)
	delete(r.byKey, obj.StorageKey)
	delete(r.byHash, obj.Checksum)
	return nil
}

func (r *InMemoryMediaRepository) Update(ctx context.Context, obj *model.MediaObject) error {
	return r.Save(ctx, obj)
}

// --- Upload Sessions ---

type InMemoryUploadRepository struct {
	mu   sync.RWMutex
	data map[string]*model.UploadSession
}

func NewInMemoryUploadRepository() *InMemoryUploadRepository {
	return &InMemoryUploadRepository{data: make(map[string]*model.UploadSession)}
}

func (r *InMemoryUploadRepository) Save(ctx context.Context, s *model.UploadSession) error {
	r.mu.Lock()
	r.data[s.ID] = s
	r.mu.Unlock()
	return nil
}

func (r *InMemoryUploadRepository) FindByID(ctx context.Context, id string) (*model.UploadSession, error) {
	r.mu.RLock()
	s, ok := r.data[id]
	r.mu.RUnlock()
	if !ok {
		return nil, pkgerrors.Errorf(pkgerrors.CodeNotFound, "upload session %s not found", id)
	}
	return s, nil
}

func (r *InMemoryUploadRepository) UpdateStatus(ctx context.Context, id string, status model.UploadStatus, errMsg string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.data[id]
	if !ok {
		return pkgerrors.Errorf(pkgerrors.CodeNotFound, "upload session %s not found", id)
	}
	s.Status = status
	s.Error = errMsg
	s.UpdatedAt = time.Now()
	if status == model.UploadStatusCompleted {
		now := time.Now()
		s.CompletedAt = &now
	}
	return nil
}

func (r *InMemoryUploadRepository) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	delete(r.data, id)
	r.mu.Unlock()
	return nil
}

func (r *InMemoryUploadRepository) PurgeStaleSessions(ctx context.Context, ttl time.Duration) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff := time.Now().Add(-ttl)
	count := 0
	for id, s := range r.data {
		if s.Status == model.UploadStatusPending && s.CreatedAt.Before(cutoff) {
			delete(r.data, id)
			count++
		}
	}
	return count, nil
}
