package upload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/storage-media-service/internal/config"
	imgpkg "github.com/yourorg/storage-media-service/internal/image"
	"github.com/yourorg/storage-media-service/internal/metrics"
	"github.com/yourorg/storage-media-service/internal/model"
	"github.com/yourorg/storage-media-service/internal/queue"
	"github.com/yourorg/storage-media-service/internal/signedurl"
	"github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
	"github.com/yourorg/storage-media-service/pkg/logger"
	"github.com/yourorg/storage-media-service/pkg/validator"

	"github.com/go-chi/chi/v5"
)

// ─────────────────────────────────────────────
// ENGINE
// ─────────────────────────────────────────────

type EngineConfig struct {
	Storage storage.Adapter
	Queue   queue.Queue
	Metrics *metrics.Collector
	Config  *config.Config
	Log     *logger.Logger
}

type Engine struct {
	storage    storage.Adapter
	queue      queue.Queue
	metrics    *metrics.Collector
	cfg        *config.Config
	log        *logger.Logger
	imgProc    *imgpkg.Processor
	signedURLs *signedurl.Engine
}

func NewEngine(ec EngineConfig) *Engine {
	imgProc := imgpkg.NewProcessor(ec.Storage, ec.Config.Image, ec.Log)
	signedURLEngine := signedurl.NewEngine(ec.Storage, ec.Config.Auth)

	return &Engine{
		storage:    ec.Storage,
		queue:      ec.Queue,
		metrics:    ec.Metrics,
		cfg:        ec.Config,
		log:        ec.Log,
		imgProc:    imgProc,
		signedURLs: signedURLEngine,
	}
}

// ─────────────────────────────────────────────
// ROUTES
// ─────────────────────────────────────────────

func (e *Engine) RegisterRoutes(r chi.Router) {
	r.Route("/api/v1/media", func(r chi.Router) {
		// Upload flows
		r.Post("/upload", e.handleDirectUpload)
		r.Post("/upload/initiate", e.handleInitiateUpload)
		r.Post("/upload/{uploadID}/part/{partNumber}", e.handleUploadPart)
		r.Post("/upload/{uploadID}/complete", e.handleCompleteMultipart)
		r.Delete("/upload/{uploadID}", e.handleAbortUpload)
		r.Get("/upload/{uploadID}/status", e.handleUploadStatus)

		// Signed URLs
		r.Post("/signed-url", e.handleGenerateSignedURL)

		// Image transforms
		r.Post("/transform", e.handleTransform)

		// Object ops
		r.Delete("/object", e.handleDeleteObject)
	})
}

// ─────────────────────────────────────────────
// HANDLER: Direct Upload (single shot, streaming)
// ─────────────────────────────────────────────

func (e *Engine) handleDirectUpload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	start := time.Now()

	// Limit body to configured max
	r.Body = http.MaxBytesReader(w, r.Body, e.cfg.Upload.MaxFileSizeBytes)

	// Parse multipart form
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, pkgerrors.New(pkgerrors.CodeInvalidInput, "invalid multipart form"))
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, pkgerrors.New(pkgerrors.CodeInvalidInput, "missing file field"))
		return
	}
	defer file.Close()

	// Detect MIME type
	contentType := header.Header.Get("Content-Type")
	if contentType == "" || contentType == "application/octet-stream" {
		buf := make([]byte, 512)
		n, _ := file.Read(buf)
		contentType = http.DetectContentType(buf[:n])
		file.Seek(0, io.SeekStart)
	}

	// Validate
	if err := validator.ValidateUpload(validator.UploadSpec{
		Filename:         header.Filename,
		ContentType:      contentType,
		SizeBytes:        header.Size,
		MaxSizeBytes:     e.cfg.Upload.MaxFileSizeBytes,
		AllowedMimeTypes: e.cfg.Upload.AllowedMimeTypes,
	}); err != nil {
		writeError(w, err)
		return
	}

	// Generate key
	uploadID := uuid.New().String()
	key := e.generateKey(uploadID, header.Filename)

	// Compute checksum while reading
	hasher := sha256.New()
	tee := io.TeeReader(file, hasher)
	data, err := io.ReadAll(tee)
	if err != nil {
		writeError(w, pkgerrors.Wrap(err, pkgerrors.CodeInternalError, "read file"))
		return
	}
	checksum := hex.EncodeToString(hasher.Sum(nil))

	// Deduplication (if enabled)
	if e.cfg.Upload.EnableDeduplication {
		existingKey, found := e.checkDuplicate(ctx, checksum)
		if found {
			e.log.Info().Str("checksum", checksum).Str("existing_key", existingKey).Msg("dedup hit")
			writeJSON(w, http.StatusOK, model.APIResponse{
				Success: true,
				Data: model.MediaObject{
					StorageKey: existingKey,
					PublicURL:  e.storage.PublicURL(existingKey),
					Checksum:   checksum,
				},
			})
			return
		}
	}

	// Store original
	_, err = e.storage.PutObject(ctx, storage.PutObjectRequest{
		Key:           key,
		Body:          bytes.NewReader(data),
		ContentType:   contentType,
		ContentLength: int64(len(data)),
		CacheControl:  "public, max-age=31536000, immutable",
		Metadata: map[string]string{
			"upload-id":     uploadID,
			"original-name": header.Filename,
			"sha256":        checksum,
		},
	})
	if err != nil {
		writeError(w, err)
		return
	}

	e.metrics.RecordUpload(contentType, int64(len(data)), time.Since(start))

	// Enqueue async image processing for images
	var variants []model.MediaVariant
	if isImage(contentType) && len(e.cfg.Image.Variants) > 0 {
		if err := e.queue.Enqueue(ctx, model.Job{
			ID:   uuid.New().String(),
			Type: model.JobTypeImageVariant,
			Payload: map[string]interface{}{
				"source_key": key,
				"upload_id":  uploadID,
			},
			MaxRetries: e.cfg.Worker.MaxRetries,
			CreatedAt:  time.Now(),
			RunAt:      time.Now(),
		}); err != nil {
			e.log.Warn().Err(err).Msg("enqueue image variant job failed")
		}
	}

	writeJSON(w, http.StatusCreated, model.APIResponse{
		Success: true,
		Data: model.MediaObject{
			ID:         uploadID,
			UploadID:   uploadID,
			Filename:   header.Filename,
			MimeType:   contentType,
			SizeBytes:  int64(len(data)),
			StorageKey: key,
			PublicURL:  e.storage.PublicURL(key),
			Checksum:   checksum,
			Variants:   variants,
			CreatedAt:  time.Now(),
		},
	})
}

// ─────────────────────────────────────────────
// HANDLER: Initiate Upload (presigned PUT or multipart)
// ─────────────────────────────────────────────

func (e *Engine) handleInitiateUpload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req model.InitiateUploadRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}

	if err := validator.ValidateUpload(validator.UploadSpec{
		Filename:         req.Filename,
		ContentType:      req.ContentType,
		SizeBytes:        req.SizeBytes,
		MaxSizeBytes:     e.cfg.Upload.MaxFileSizeBytes,
		AllowedMimeTypes: e.cfg.Upload.AllowedMimeTypes,
	}); err != nil {
		writeError(w, err)
		return
	}

	uploadID := uuid.New().String()
	key := e.generateKey(uploadID, req.Filename)

	// Decide: multipart vs single presigned PUT
	useMultipart := e.cfg.Upload.MultipartEnabled &&
		req.SizeBytes > e.cfg.Storage.MultipartThresholdBytes

	if useMultipart {
		mp, err := e.storage.CreateMultipartUpload(ctx, storage.CreateMultipartRequest{
			Key:         key,
			ContentType: req.ContentType,
			Metadata: map[string]string{
				"upload-id":     uploadID,
				"original-name": req.Filename,
			},
		})
		if err != nil {
			writeError(w, err)
			return
		}

		writeJSON(w, http.StatusOK, model.APIResponse{
			Success: true,
			Data: model.InitiateUploadResponse{
				UploadID:   mp.UploadID, // storage multipart ID
				Multipart:  true,
				StorageKey: key,
			},
		})
		return
	}

	// Single presigned PUT
	signedURL, err := e.signedURLs.PresignPut(ctx, model.SignedURLRequest{
		StorageKey:    key,
		Operation:     model.SignedURLOperationPut,
		ExpiresIn:     e.cfg.Auth.SignedURLDefaultTTL,
		ContentType:   req.ContentType,
		ContentLength: req.SizeBytes,
	})
	if err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, model.APIResponse{
		Success: true,
		Data: model.InitiateUploadResponse{
			UploadID:   uploadID,
			Multipart:  false,
			UploadURL:  signedURL.URL,
			StorageKey: key,
		},
	})
}

// ─────────────────────────────────────────────
// HANDLER: Upload Part (multipart chunk)
// ─────────────────────────────────────────────

func (e *Engine) handleUploadPart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	uploadID := chi.URLParam(r, "uploadID")
	key := r.URL.Query().Get("key")

	partNumberStr := chi.URLParam(r, "partNumber")
	var partNumber int32
	if _, err := fmt.Sscanf(partNumberStr, "%d", &partNumber); err != nil || partNumber < 1 || partNumber > 10000 {
		writeError(w, pkgerrors.New(pkgerrors.CodeInvalidInput, "invalid part_number (1-10000)"))
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, e.cfg.Storage.MultipartChunkBytes*2)

	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, pkgerrors.Wrap(err, pkgerrors.CodeInvalidInput, "read part body"))
		return
	}

	result, err := e.storage.UploadPart(ctx, storage.UploadPartRequest{
		Key:        key,
		UploadID:   uploadID,
		PartNumber: partNumber,
		Body:       bytes.NewReader(data),
		SizeBytes:  int64(len(data)),
	})
	if err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, model.APIResponse{
		Success: true,
		Data: model.CompletePart{
			PartNumber: int(result.PartNumber),
			ETag:       result.ETag,
		},
	})
}

// ─────────────────────────────────────────────
// HANDLER: Complete Multipart
// ─────────────────────────────────────────────

func (e *Engine) handleCompleteMultipart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	uploadID := chi.URLParam(r, "uploadID")

	var req model.CompleteMultipartRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}

	key := r.URL.Query().Get("key")

	parts := make([]storage.CompletedPart, len(req.Parts))
	for i, p := range req.Parts {
		parts[i] = storage.CompletedPart{
			PartNumber: int32(p.PartNumber),
			ETag:       p.ETag,
		}
	}

	result, err := e.storage.CompleteMultipartUpload(ctx, storage.CompleteMultipartRequest{
		Key:      key,
		UploadID: uploadID,
		Parts:    parts,
	})
	if err != nil {
		writeError(w, err)
		return
	}

	// Enqueue image processing if applicable
	contentType, _ := e.probeContentType(ctx, key)
	if isImage(contentType) && len(e.cfg.Image.Variants) > 0 {
		_ = e.queue.Enqueue(ctx, model.Job{
			ID:   uuid.New().String(),
			Type: model.JobTypeImageVariant,
			Payload: map[string]interface{}{
				"source_key": key,
				"upload_id":  uploadID,
			},
			MaxRetries: e.cfg.Worker.MaxRetries,
			CreatedAt:  time.Now(),
			RunAt:      time.Now(),
		})
	}

	writeJSON(w, http.StatusOK, model.APIResponse{
		Success: true,
		Data: map[string]interface{}{
			"key":      result.Key,
			"etag":     result.ETag,
			"location": result.Location,
		},
	})
}

// ─────────────────────────────────────────────
// HANDLER: Abort Multipart
// ─────────────────────────────────────────────

func (e *Engine) handleAbortUpload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	uploadID := chi.URLParam(r, "uploadID")
	key := r.URL.Query().Get("key")

	if err := e.storage.AbortMultipartUpload(ctx, uploadID, key); err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, model.APIResponse{Success: true})
}

// ─────────────────────────────────────────────
// HANDLER: Upload Status
// ─────────────────────────────────────────────

func (e *Engine) handleUploadStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uploadID := chi.URLParam(r, "uploadID")
	key := r.URL.Query().Get("key")

	meta, err := e.storage.HeadObject(ctx, key)
	if err != nil {
		if pkgerrors.IsCode(err, pkgerrors.CodeNotFound) {
			writeJSON(w, http.StatusOK, model.APIResponse{
				Success: true,
				Data: model.UploadSession{
					ID:     uploadID,
					Status: model.UploadStatusPending,
				},
			})
			return
		}
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, model.APIResponse{
		Success: true,
		Data: model.UploadSession{
			ID:          uploadID,
			StorageKey:  key,
			SizeBytes:   meta.ContentLength,
			Status:      model.UploadStatusCompleted,
			PublicURL:   e.storage.PublicURL(key),
			Metadata:    meta.Metadata,
			CompletedAt: &meta.LastModified,
		},
	})
}

// ─────────────────────────────────────────────
// HANDLER: Generate Signed URL
// ─────────────────────────────────────────────

func (e *Engine) handleGenerateSignedURL(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req model.GenerateSignedURLRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}

	if req.StorageKey == "" {
		writeError(w, pkgerrors.New(pkgerrors.CodeInvalidInput, "storage_key required"))
		return
	}

	var expiresIn time.Duration
	if req.ExpiresIn != "" {
		d, err := signedurl.ParseDurationString(req.ExpiresIn)
		if err != nil {
			writeError(w, pkgerrors.New(pkgerrors.CodeInvalidInput, "invalid expires_in"))
			return
		}
		expiresIn = d
	}

	su, err := e.signedURLs.Generate(ctx, model.SignedURLRequest{
		StorageKey:    req.StorageKey,
		Operation:     req.Operation,
		ExpiresIn:     expiresIn,
		ContentType:   req.ContentType,
		ContentLength: req.ContentLength,
	})
	if err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, model.APIResponse{
		Success: true,
		Data:    su,
	})
}

// ─────────────────────────────────────────────
// HANDLER: Transform Image
// ─────────────────────────────────────────────

func (e *Engine) handleTransform(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req model.TransformRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}

	if req.SourceKey == "" {
		writeError(w, pkgerrors.New(pkgerrors.CodeInvalidInput, "source_key required"))
		return
	}

	if req.Async {
		// Enqueue and return job ID
		jobID := uuid.New().String()
		if err := e.queue.Enqueue(ctx, model.Job{
			ID:   jobID,
			Type: model.JobTypeImageProcess,
			Payload: map[string]interface{}{
				"source_key": req.SourceKey,
				"transforms": req.Transforms,
			},
			MaxRetries: e.cfg.Worker.MaxRetries,
			CreatedAt:  time.Now(),
			RunAt:      time.Now(),
		}); err != nil {
			writeError(w, err)
			return
		}

		writeJSON(w, http.StatusAccepted, model.APIResponse{
			Success: true,
			Data:    map[string]string{"job_id": jobID, "status": "queued"},
		})
		return
	}

	// Synchronous: fetch, decode, transform all in pipeline
	obj, err := e.storage.GetObject(ctx, req.SourceKey)
	if err != nil {
		writeError(w, err)
		return
	}
	defer obj.Body.Close()

	decoded, err := e.imgProc.Decode(obj.Body)
	if err != nil {
		writeError(w, err)
		return
	}

	results := make([]model.MediaVariant, 0, len(req.Transforms))
	for _, tr := range req.Transforms {
		tr.SourceKey = req.SourceKey
		transformed, err := e.imgProc.Transform(ctx, decoded, tr)
		if err != nil {
			writeError(w, err)
			return
		}

		destKey := tr.DestKey
		if destKey == "" {
			destKey = fmt.Sprintf("%s_transformed_%s.%s",
				strings.TrimSuffix(req.SourceKey, filepath.Ext(req.SourceKey)),
				uuid.New().String()[:8],
				transformed.Format,
			)
		}

		_, err = e.storage.PutObject(ctx, storage.PutObjectRequest{
			Key:           destKey,
			Body:          bytes.NewReader(transformed.Data),
			ContentType:   transformed.ContentType,
			ContentLength: transformed.SizeBytes,
			CacheControl:  "public, max-age=31536000, immutable",
		})
		if err != nil {
			writeError(w, err)
			return
		}

		results = append(results, model.MediaVariant{
			StorageKey: destKey,
			PublicURL:  e.storage.PublicURL(destKey),
			Width:      transformed.Width,
			Height:     transformed.Height,
			Format:     transformed.Format,
			SizeBytes:  transformed.SizeBytes,
		})
	}

	writeJSON(w, http.StatusOK, model.APIResponse{
		Success: true,
		Data:    results,
	})
}

// ─────────────────────────────────────────────
// HANDLER: Delete Object
// ─────────────────────────────────────────────

func (e *Engine) handleDeleteObject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	key := r.URL.Query().Get("key")
	if key == "" {
		writeError(w, pkgerrors.New(pkgerrors.CodeInvalidInput, "key required"))
		return
	}

	if err := e.storage.DeleteObject(ctx, key); err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, model.APIResponse{Success: true})
}

// ─────────────────────────────────────────────
// WORKERS
// ─────────────────────────────────────────────

func (e *Engine) StartWorkers(ctx context.Context, concurrency int) {
	e.log.Info().Int("concurrency", concurrency).Msg("starting image processing workers")

	sem := make(chan struct{}, concurrency)

	for {
		select {
		case <-ctx.Done():
			e.log.Info().Msg("workers stopped")
			return
		default:
		}

		job, err := e.queue.Dequeue(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			e.log.Error().Err(err).Msg("dequeue error")
			time.Sleep(2 * time.Second)
			continue
		}
		if job == nil {
			time.Sleep(500 * time.Millisecond)
			continue
		}

		sem <- struct{}{}
		go func(j *model.Job) {
			defer func() { <-sem }()
			e.processJob(ctx, j)
		}(job)
	}
}

func (e *Engine) processJob(ctx context.Context, job *model.Job) {
	log := e.log.With().Str("job_id", job.ID).Str("type", string(job.Type)).Logger()

	jobCtx, cancel := context.WithTimeout(ctx, e.cfg.Worker.JobTimeout)
	defer cancel()

	var err error
	switch job.Type {
	case model.JobTypeImageVariant:
		err = e.processVariantJob(jobCtx, job)
	case model.JobTypeImageProcess:
		err = e.processTransformJob(jobCtx, job)
	default:
		log.Warn().Msg("unknown job type")
		return
	}

	if err != nil {
		log.Error().Err(err).Int("attempt", job.Attempts).Msg("job failed")
		if job.Attempts < job.MaxRetries {
			job.Attempts++
			backoff := time.Duration(1<<uint(job.Attempts)) * time.Second
			job.RunAt = time.Now().Add(backoff)
			if enqErr := e.queue.Enqueue(ctx, *job); enqErr != nil {
				log.Error().Err(enqErr).Msg("requeue failed")
			}
		}
		return
	}

	log.Info().Msg("job completed")
}

func (e *Engine) processVariantJob(ctx context.Context, job *model.Job) error {
	sourceKey, _ := job.Payload["source_key"].(string)
	if sourceKey == "" {
		return fmt.Errorf("missing source_key in job payload")
	}

	_, err := e.imgProc.GenerateVariants(ctx, sourceKey, e.cfg.Image.Variants)
	return err
}

func (e *Engine) processTransformJob(ctx context.Context, job *model.Job) error {
	sourceKey, _ := job.Payload["source_key"].(string)
	if sourceKey == "" {
		return fmt.Errorf("missing source_key in job payload")
	}

	obj, err := e.storage.GetObject(ctx, sourceKey)
	if err != nil {
		return err
	}
	defer obj.Body.Close()

	decoded, err := e.imgProc.Decode(obj.Body)
	if err != nil {
		return err
	}

	// transforms would be deserialized from payload in full impl
	_ = decoded
	return nil
}

// ─────────────────────────────────────────────
// HELPERS
// ─────────────────────────────────────────────

func (e *Engine) generateKey(uploadID, filename string) string {
	now := time.Now()
	ext := filepath.Ext(filename)
	template := e.cfg.Upload.KeyPrefixTemplate
	template = strings.ReplaceAll(template, "{year}", fmt.Sprintf("%04d", now.Year()))
	template = strings.ReplaceAll(template, "{month}", fmt.Sprintf("%02d", now.Month()))
	template = strings.ReplaceAll(template, "{day}", fmt.Sprintf("%02d", now.Day()))
	template = strings.ReplaceAll(template, "{uuid}", uploadID)
	return template + ext
}

func (e *Engine) probeContentType(ctx context.Context, key string) (string, error) {
	meta, err := e.storage.HeadObject(ctx, key)
	if err != nil {
		return "", err
	}
	return meta.ContentType, nil
}

func (e *Engine) checkDuplicate(ctx context.Context, checksum string) (string, bool) {
	// In production: query a DB/cache index of checksum → key
	// Stub: always returns not found
	return "", false
}

func isImage(contentType string) bool {
	mt, _, _ := mime.ParseMediaType(contentType)
	return strings.HasPrefix(mt, "image/")
}
