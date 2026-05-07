package validator

import (
	"fmt"
	"mime"
	"path/filepath"
	"strings"

	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

// ─────────────────────────────────────────────
// UPLOAD VALIDATION
// ─────────────────────────────────────────────

type UploadSpec struct {
	Filename         string
	ContentType      string
	SizeBytes        int64
	MaxSizeBytes     int64
	AllowedMimeTypes []string
}

func ValidateUpload(spec UploadSpec) error {
	if spec.Filename == "" {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "filename is required")
	}

	if spec.SizeBytes <= 0 {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "file size must be positive")
	}

	if spec.MaxSizeBytes > 0 && spec.SizeBytes > spec.MaxSizeBytes {
		return pkgerrors.Errorf(pkgerrors.CodeInvalidInput,
			"file size %d exceeds limit of %d bytes", spec.SizeBytes, spec.MaxSizeBytes)
	}

	if len(spec.AllowedMimeTypes) > 0 && spec.ContentType != "" {
		if !isMimeAllowed(spec.ContentType, spec.AllowedMimeTypes) {
			return pkgerrors.Errorf(pkgerrors.CodeInvalidInput,
				"content type %q is not allowed", spec.ContentType)
		}
	}

	// Path traversal guard
	cleaned := filepath.Clean(spec.Filename)
	if strings.Contains(cleaned, "..") || strings.HasPrefix(cleaned, "/") {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "invalid filename")
	}

	return nil
}

func isMimeAllowed(contentType string, allowed []string) bool {
	mt, _, _ := mime.ParseMediaType(contentType)
	for _, a := range allowed {
		// Wildcard: "image/*"
		if strings.HasSuffix(a, "/*") {
			prefix := strings.TrimSuffix(a, "/*")
			if strings.HasPrefix(mt, prefix+"/") {
				return true
			}
		} else if strings.EqualFold(mt, a) {
			return true
		}
	}
	return false
}

// ─────────────────────────────────────────────
// KEY VALIDATION
// ─────────────────────────────────────────────

// ValidateStorageKey validates a storage object key.
func ValidateStorageKey(key string) error {
	if key == "" {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "storage key is required")
	}
	if len(key) > 1024 {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "storage key too long")
	}
	if strings.Contains(key, "..") {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "storage key contains invalid path segment")
	}
	forbidden := []string{"\x00", "\r", "\n"}
	for _, c := range forbidden {
		if strings.Contains(key, c) {
			return pkgerrors.New(pkgerrors.CodeInvalidInput, "storage key contains forbidden character")
		}
	}
	return nil
}

// ─────────────────────────────────────────────
// IMAGE TRANSFORM VALIDATION
// ─────────────────────────────────────────────

func ValidateImageDimensions(width, height, maxW, maxH int) error {
	if width < 0 || height < 0 {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "dimensions must be non-negative")
	}
	if maxW > 0 && width > maxW {
		return pkgerrors.Errorf(pkgerrors.CodeInvalidInput, "width %d exceeds max %d", width, maxW)
	}
	if maxH > 0 && height > maxH {
		return pkgerrors.Errorf(pkgerrors.CodeInvalidInput, "height %d exceeds max %d", height, maxH)
	}
	if width == 0 && height == 0 {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "at least one of width or height must be specified")
	}
	return nil
}

func ValidateQuality(q int) error {
	if q < 1 || q > 100 {
		return fmt.Errorf("quality must be between 1 and 100, got %d", q)
	}
	return nil
}
