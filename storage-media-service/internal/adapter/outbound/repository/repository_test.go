package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/yourorg/storage-media-service/internal/adapter/outbound/repository"
	"github.com/yourorg/storage-media-service/internal/model"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

func TestMediaRepo_SaveAndFind(t *testing.T) {
	r := repository.NewInMemoryMediaRepository()
	ctx := context.Background()

	obj := &model.MediaObject{
		ID:         "obj-1",
		StorageKey: "uploads/2024/01/photo.jpg",
		Checksum:   "abc123",
		Filename:   "photo.jpg",
		MimeType:   "image/jpeg",
		SizeBytes:  102400,
		CreatedAt:  time.Now(),
	}

	if err := r.Save(ctx, obj); err != nil {
		t.Fatalf("Save: %v", err)
	}

	found, err := r.FindByID(ctx, "obj-1")
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if found.Filename != "photo.jpg" {
		t.Fatalf("expected photo.jpg, got %s", found.Filename)
	}

	byKey, err := r.FindByStorageKey(ctx, "uploads/2024/01/photo.jpg")
	if err != nil {
		t.Fatalf("FindByStorageKey: %v", err)
	}
	if byKey.ID != "obj-1" {
		t.Fatalf("wrong ID: %s", byKey.ID)
	}

	byHash, err := r.FindByChecksum(ctx, "abc123")
	if err != nil {
		t.Fatalf("FindByChecksum: %v", err)
	}
	if byHash.ID != "obj-1" {
		t.Fatalf("wrong ID: %s", byHash.ID)
	}
}

func TestMediaRepo_NotFound(t *testing.T) {
	r := repository.NewInMemoryMediaRepository()
	ctx := context.Background()

	_, err := r.FindByID(ctx, "nonexistent")
	if !pkgerrors.IsCode(err, pkgerrors.CodeNotFound) {
		t.Fatalf("expected CodeNotFound, got %v", err)
	}
}

func TestMediaRepo_Delete(t *testing.T) {
	r := repository.NewInMemoryMediaRepository()
	ctx := context.Background()

	r.Save(ctx, &model.MediaObject{ID: "del-me", StorageKey: "k", Checksum: "h"})
	r.Delete(ctx, "del-me")

	_, err := r.FindByID(ctx, "del-me")
	if err == nil {
		t.Fatal("expected error after delete")
	}
}

func TestMediaRepo_List(t *testing.T) {
	r := repository.NewInMemoryMediaRepository()
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		r.Save(ctx, &model.MediaObject{
			ID:         string(rune('a' + i)),
			StorageKey: string(rune('a'+i)) + ".jpg",
		})
	}

	result, err := r.List(ctx, repository.ListMediaRequest{Page: 1, PageSize: 3})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(result.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(result.Items))
	}
	if result.TotalCount != 5 {
		t.Fatalf("expected total 5, got %d", result.TotalCount)
	}
}

func TestUploadRepo_SaveAndStatus(t *testing.T) {
	r := repository.NewInMemoryUploadRepository()
	ctx := context.Background()

	session := &model.UploadSession{
		ID:        "sess-1",
		Status:    model.UploadStatusPending,
		Filename:  "video.mp4",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if err := r.Save(ctx, session); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if err := r.UpdateStatus(ctx, "sess-1", model.UploadStatusCompleted, ""); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}

	found, err := r.FindByID(ctx, "sess-1")
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if found.Status != model.UploadStatusCompleted {
		t.Fatalf("expected Completed, got %s", found.Status)
	}
	if found.CompletedAt == nil {
		t.Fatal("expected CompletedAt to be set")
	}
}

func TestUploadRepo_PurgeStaleSessions(t *testing.T) {
	r := repository.NewInMemoryUploadRepository()
	ctx := context.Background()

	old := &model.UploadSession{
		ID:        "stale",
		Status:    model.UploadStatusPending,
		CreatedAt: time.Now().Add(-48 * time.Hour),
		UpdatedAt: time.Now().Add(-48 * time.Hour),
	}
	fresh := &model.UploadSession{
		ID:        "fresh",
		Status:    model.UploadStatusPending,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	r.Save(ctx, old)
	r.Save(ctx, fresh)

	n, err := r.PurgeStaleSessions(ctx, 24*time.Hour)
	if err != nil {
		t.Fatalf("PurgeStaleSessions: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 purged, got %d", n)
	}

	_, err = r.FindByID(ctx, "stale")
	if err == nil {
		t.Fatal("expected stale session to be gone")
	}
	_, err = r.FindByID(ctx, "fresh")
	if err != nil {
		t.Fatalf("expected fresh session to remain: %v", err)
	}
}
