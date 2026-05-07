package memory_test

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/yourorg/storage-media-service/internal/storage"
	"github.com/yourorg/storage-media-service/internal/storage/memory"
)

func newAdapter() *memory.Adapter { return memory.New() }

func TestPutAndGetObject(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	body := []byte("hello, world")
	_, err := a.PutObject(ctx, storage.PutObjectRequest{
		Key:           "test/hello.txt",
		Body:          bytes.NewReader(body),
		ContentType:   "text/plain",
		ContentLength: int64(len(body)),
	})
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	result, err := a.GetObject(ctx, "test/hello.txt")
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	defer result.Body.Close()

	data, _ := io.ReadAll(result.Body)
	if string(data) != string(body) {
		t.Fatalf("got %q, want %q", data, body)
	}
	if result.ContentType != "text/plain" {
		t.Fatalf("content-type: got %q, want text/plain", result.ContentType)
	}
}

func TestHeadObject(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	body := []byte("metadata test")
	a.PutObject(ctx, storage.PutObjectRequest{
		Key:           "meta/test.txt",
		Body:          bytes.NewReader(body),
		ContentType:   "text/plain",
		ContentLength: int64(len(body)),
	})

	meta, err := a.HeadObject(ctx, "meta/test.txt")
	if err != nil {
		t.Fatalf("HeadObject: %v", err)
	}
	if meta.ContentLength != int64(len(body)) {
		t.Fatalf("size mismatch: got %d, want %d", meta.ContentLength, len(body))
	}
}

func TestExists(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	exists, _ := a.Exists(ctx, "nonexistent")
	if exists {
		t.Fatal("expected false for nonexistent key")
	}

	a.PutObject(ctx, storage.PutObjectRequest{
		Key:  "exists.txt",
		Body: bytes.NewReader([]byte("x")),
	})

	exists, _ = a.Exists(ctx, "exists.txt")
	if !exists {
		t.Fatal("expected true after put")
	}
}

func TestDeleteObject(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	a.PutObject(ctx, storage.PutObjectRequest{Key: "del.txt", Body: bytes.NewReader([]byte("x"))})
	a.DeleteObject(ctx, "del.txt")

	_, err := a.GetObject(ctx, "del.txt")
	if err == nil {
		t.Fatal("expected error after delete, got nil")
	}
}

func TestDeleteObjects(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	for _, k := range []string{"a", "b", "c"} {
		a.PutObject(ctx, storage.PutObjectRequest{Key: k, Body: bytes.NewReader([]byte(k))})
	}
	if a.ObjectCount() != 3 {
		t.Fatalf("want 3 objects, got %d", a.ObjectCount())
	}
	a.DeleteObjects(ctx, []string{"a", "c"})
	if a.ObjectCount() != 1 {
		t.Fatalf("want 1 object after batch delete, got %d", a.ObjectCount())
	}
}

func TestCopyObject(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	a.PutObject(ctx, storage.PutObjectRequest{Key: "src.txt", Body: bytes.NewReader([]byte("copy me"))})
	if err := a.CopyObject(ctx, "src.txt", "dst.txt"); err != nil {
		t.Fatalf("CopyObject: %v", err)
	}

	res, _ := a.GetObject(ctx, "dst.txt")
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if string(data) != "copy me" {
		t.Fatalf("copy mismatch: got %q", data)
	}
}

func TestListObjects(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	for _, k := range []string{"images/a.jpg", "images/b.jpg", "docs/readme.md"} {
		a.PutObject(ctx, storage.PutObjectRequest{Key: k, Body: bytes.NewReader([]byte("x"))})
	}

	result, err := a.ListObjects(ctx, storage.ListRequest{Prefix: "images/"})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if len(result.Objects) != 2 {
		t.Fatalf("want 2 objects, got %d", len(result.Objects))
	}
}

func TestMultipartUpload(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	mp, err := a.CreateMultipartUpload(ctx, storage.CreateMultipartRequest{
		Key:         "big-file.bin",
		ContentType: "application/octet-stream",
	})
	if err != nil {
		t.Fatalf("CreateMultipartUpload: %v", err)
	}

	parts := []storage.CompletedPart{}
	for i := int32(1); i <= 3; i++ {
		data := bytes.Repeat([]byte{byte(i)}, 100)
		res, err := a.UploadPart(ctx, storage.UploadPartRequest{
			Key:        mp.Key,
			UploadID:   mp.UploadID,
			PartNumber: i,
			Body:       bytes.NewReader(data),
			SizeBytes:  int64(len(data)),
		})
		if err != nil {
			t.Fatalf("UploadPart %d: %v", i, err)
		}
		parts = append(parts, storage.CompletedPart{PartNumber: i, ETag: res.ETag})
	}

	_, err = a.CompleteMultipartUpload(ctx, storage.CompleteMultipartRequest{
		Key:      mp.Key,
		UploadID: mp.UploadID,
		Parts:    parts,
	})
	if err != nil {
		t.Fatalf("CompleteMultipartUpload: %v", err)
	}

	res, err := a.GetObject(ctx, "big-file.bin")
	if err != nil {
		t.Fatalf("GetObject after multipart: %v", err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if len(data) != 300 {
		t.Fatalf("want 300 bytes, got %d", len(data))
	}
}

func TestPresignURLs(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()

	getURL, err := a.PresignGetURL(ctx, "some/key.jpg", time.Hour)
	if err != nil {
		t.Fatalf("PresignGetURL: %v", err)
	}
	if getURL == "" {
		t.Fatal("expected non-empty presign get URL")
	}

	putURL, err := a.PresignPutURL(ctx, "some/key.jpg", "image/jpeg", 1024, time.Hour)
	if err != nil {
		t.Fatalf("PresignPutURL: %v", err)
	}
	if putURL == "" {
		t.Fatal("expected non-empty presign put URL")
	}
}

func TestReset(t *testing.T) {
	a := newAdapter()
	ctx := context.Background()
	a.PutObject(ctx, storage.PutObjectRequest{Key: "x", Body: bytes.NewReader([]byte("y"))})
	a.Reset()
	if a.ObjectCount() != 0 {
		t.Fatal("expected 0 objects after reset")
	}
}
