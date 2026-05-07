package model

import (
	"time"
)

// ─────────────────────────────────────────────
// UPLOAD SESSION
// ─────────────────────────────────────────────

type UploadStatus string

const (
	UploadStatusPending    UploadStatus = "pending"
	UploadStatusProcessing UploadStatus = "processing"
	UploadStatusCompleted  UploadStatus = "completed"
	UploadStatusFailed     UploadStatus = "failed"
)

type UploadSession struct {
	ID             string            `json:"id"`
	Filename       string            `json:"filename"`
	MimeType       string            `json:"mime_type"`
	SizeBytes      int64             `json:"size_bytes"`
	Status         UploadStatus      `json:"status"`
	StorageKey     string            `json:"storage_key"`
	PublicURL      string            `json:"public_url,omitempty"`
	Checksum       string            `json:"checksum,omitempty"` // SHA-256 hex
	MultipartID    string            `json:"multipart_id,omitempty"`
	ChunkCount     int               `json:"chunk_count,omitempty"`
	ChunksReceived int               `json:"chunks_received,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	Error          string            `json:"error,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	CompletedAt    *time.Time        `json:"completed_at,omitempty"`
}

// ─────────────────────────────────────────────
// MEDIA OBJECT
// ─────────────────────────────────────────────

type MediaObject struct {
	ID         string            `json:"id"`
	UploadID   string            `json:"upload_id"`
	Filename   string            `json:"filename"`
	MimeType   string            `json:"mime_type"`
	SizeBytes  int64             `json:"size_bytes"`
	StorageKey string            `json:"storage_key"`
	PublicURL  string            `json:"public_url,omitempty"`
	Checksum   string            `json:"checksum"`
	Width      int               `json:"width,omitempty"`
	Height     int               `json:"height,omitempty"`
	Format     string            `json:"format,omitempty"`
	Variants   []MediaVariant    `json:"variants,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	Tags       []string          `json:"tags,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
}

type MediaVariant struct {
	Name       string `json:"name"`
	StorageKey string `json:"storage_key"`
	PublicURL  string `json:"public_url,omitempty"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Format     string `json:"format"`
	SizeBytes  int64  `json:"size_bytes"`
	Quality    int    `json:"quality"`
}

// ─────────────────────────────────────────────
// SIGNED URL
// ─────────────────────────────────────────────

type SignedURLOperation string

const (
	SignedURLOperationGet    SignedURLOperation = "get"
	SignedURLOperationPut    SignedURLOperation = "put"
	SignedURLOperationDelete SignedURLOperation = "delete"
)

type SignedURLRequest struct {
	StorageKey    string             `json:"storage_key"`
	Operation     SignedURLOperation `json:"operation"`
	ExpiresIn     time.Duration      `json:"expires_in"`
	ContentType   string             `json:"content_type,omitempty"`   // required for PUT
	ContentLength int64              `json:"content_length,omitempty"` // required for PUT
	Metadata      map[string]string  `json:"metadata,omitempty"`
}

type SignedURL struct {
	URL        string            `json:"url"`
	Method     string            `json:"method"`
	Headers    map[string]string `json:"headers,omitempty"`
	ExpiresAt  time.Time         `json:"expires_at"`
	StorageKey string            `json:"storage_key"`
}

// ─────────────────────────────────────────────
// IMAGE PROCESSING
// ─────────────────────────────────────────────

type ResizeMode string

const (
	ResizeModeCover   ResizeMode = "cover"
	ResizeModeContain ResizeMode = "contain"
	ResizeModeFill    ResizeMode = "fill"
	ResizeModeInside  ResizeMode = "inside"
	ResizeModeOutside ResizeMode = "outside"
)

type ImageTransformRequest struct {
	SourceKey string     `json:"source_key"`
	Width     int        `json:"width,omitempty"`
	Height    int        `json:"height,omitempty"`
	Quality   int        `json:"quality,omitempty"` // 1-100
	Format    string     `json:"format,omitempty"`  // "jpeg" | "png" | "webp" | "avif"
	Mode      ResizeMode `json:"mode,omitempty"`
	StripExif bool       `json:"strip_exif,omitempty"`
	Blur      float64    `json:"blur,omitempty"`
	Sharpen   bool       `json:"sharpen,omitempty"`
	Grayscale bool       `json:"grayscale,omitempty"`
	Flip      string     `json:"flip,omitempty"`   // "h" | "v" | "both"
	Rotate    int        `json:"rotate,omitempty"` // 0 | 90 | 180 | 270
	Watermark *Watermark `json:"watermark,omitempty"`
	DestKey   string     `json:"dest_key,omitempty"`
}

type Watermark struct {
	StorageKey string  `json:"storage_key"`
	Position   string  `json:"position"` // "top-left" | "top-right" | "bottom-left" | "bottom-right" | "center"
	Opacity    float64 `json:"opacity"`  // 0.0 - 1.0
	Scale      float64 `json:"scale"`    // 0.0 - 1.0 (relative to base image width)
}

// ─────────────────────────────────────────────
// JOB QUEUE
// ─────────────────────────────────────────────

type JobType string

const (
	JobTypeImageProcess JobType = "image:process"
	JobTypeImageVariant JobType = "image:variant"
	JobTypeCleanup      JobType = "cleanup"
)

type Job struct {
	ID         string                 `json:"id"`
	Type       JobType                `json:"type"`
	Payload    map[string]interface{} `json:"payload"`
	Attempts   int                    `json:"attempts"`
	MaxRetries int                    `json:"max_retries"`
	CreatedAt  time.Time              `json:"created_at"`
	RunAt      time.Time              `json:"run_at"`
}

// ─────────────────────────────────────────────
// API REQUEST / RESPONSE
// ─────────────────────────────────────────────

type InitiateUploadRequest struct {
	Filename    string            `json:"filename"`
	ContentType string            `json:"content_type"`
	SizeBytes   int64             `json:"size_bytes"`
	ChunkCount  int               `json:"chunk_count,omitempty"` // for multipart
	Checksum    string            `json:"checksum,omitempty"`    // SHA-256 hex (optional pre-flight)
	Metadata    map[string]string `json:"metadata,omitempty"`
}

type InitiateUploadResponse struct {
	UploadID   string `json:"upload_id"`
	Multipart  bool   `json:"multipart"`
	UploadURL  string `json:"upload_url,omitempty"` // presigned PUT (single upload)
	StorageKey string `json:"storage_key"`
}

type CompleteUploadRequest struct {
	UploadID string `json:"upload_id"`
	Checksum string `json:"checksum,omitempty"`
}

type CompleteMultipartRequest struct {
	UploadID string         `json:"upload_id"`
	Parts    []CompletePart `json:"parts"`
}

type CompletePart struct {
	PartNumber int    `json:"part_number"`
	ETag       string `json:"etag"`
}

type GenerateSignedURLRequest struct {
	StorageKey    string             `json:"storage_key"`
	Operation     SignedURLOperation `json:"operation"`
	ExpiresIn     string             `json:"expires_in,omitempty"` // e.g. "1h", "30m"
	ContentType   string             `json:"content_type,omitempty"`
	ContentLength int64              `json:"content_length,omitempty"`
}

type TransformRequest struct {
	SourceKey  string                  `json:"source_key"`
	Transforms []ImageTransformRequest `json:"transforms"`
	Async      bool                    `json:"async"`
}

type APIResponse struct {
	Success bool        `json:"success"`
	Data    interface{} `json:"data,omitempty"`
	Error   *APIError   `json:"error,omitempty"`
	Meta    *APIMeta    `json:"meta,omitempty"`
}

type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details string `json:"details,omitempty"`
}

type APIMeta struct {
	RequestID string `json:"request_id,omitempty"`
	Duration  string `json:"duration,omitempty"`
}
