package image

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"strings"

	"github.com/disintegration/imaging"
	"golang.org/x/image/webp"

	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/model"
	"github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
	"github.com/yourorg/storage-media-service/pkg/logger"
)

// ─────────────────────────────────────────────
// PROCESSOR
// ─────────────────────────────────────────────

type Processor struct {
	storage storage.Adapter
	cfg     config.ImageConfig
	log     *logger.Logger
}

func NewProcessor(stor storage.Adapter, cfg config.ImageConfig, log *logger.Logger) *Processor {
	return &Processor{storage: stor, cfg: cfg, log: log}
}

// ─────────────────────────────────────────────
// DECODE
// ─────────────────────────────────────────────

type DecodeResult struct {
	Image     image.Image
	Format    string
	Width     int
	Height    int
	Animated  bool
	GIFFrames []*image.Paletted // for animated GIF passthrough
}

func (p *Processor) Decode(r io.Reader) (*DecodeResult, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeInvalidInput, "read image data")
	}

	// Detect format by sniffing bytes
	format := detectFormat(data)

	var img image.Image

	switch format {
	case "jpeg":
		img, err = jpeg.Decode(bytes.NewReader(data))
	case "png":
		img, err = png.Decode(bytes.NewReader(data))
	case "gif":
		// Check animated
		gifImg, gifErr := gif.DecodeAll(bytes.NewReader(data))
		if gifErr != nil {
			return nil, pkgerrors.Wrap(gifErr, pkgerrors.CodeInvalidInput, "decode gif")
		}
		if len(gifImg.Image) > 1 {
			bounds := gifImg.Image[0].Bounds()
			return &DecodeResult{
				Image:     gifImg.Image[0],
				Format:    "gif",
				Width:     bounds.Dx(),
				Height:    bounds.Dy(),
				Animated:  true,
				GIFFrames: gifImg.Image,
			}, nil
		}
		img = gifImg.Image[0]
	case "webp":
		img, err = webp.Decode(bytes.NewReader(data))
	default:
		img, format, err = image.Decode(bytes.NewReader(data))
	}

	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeInvalidInput, "decode image")
	}

	bounds := img.Bounds()
	return &DecodeResult{
		Image:  img,
		Format: format,
		Width:  bounds.Dx(),
		Height: bounds.Dy(),
	}, nil
}

func detectFormat(data []byte) string {
	if len(data) < 12 {
		return "unknown"
	}
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return "jpeg"
	case bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4E, 0x47}):
		return "png"
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		return "gif"
	case bytes.Equal(data[8:12], []byte("WEBP")):
		return "webp"
	case bytes.HasPrefix(data, []byte{0x00, 0x00, 0x00}) && data[4] == 'f':
		return "avif"
	default:
		return "unknown"
	}
}

// ─────────────────────────────────────────────
// TRANSFORM PIPELINE
// ─────────────────────────────────────────────

type TransformResult struct {
	Data        []byte
	Format      string
	Width       int
	Height      int
	SizeBytes   int64
	ContentType string
}

// Transform applies a full image transform pipeline to a decoded image.
func (p *Processor) Transform(ctx context.Context, decoded *DecodeResult, req model.ImageTransformRequest) (*TransformResult, error) {
	img := decoded.Image

	// ── 1. Rotate ──────────────────────────────
	if req.Rotate != 0 {
		img = p.rotate(img, req.Rotate)
	}

	// ── 2. Flip ────────────────────────────────
	if req.Flip != "" {
		img = p.flip(img, req.Flip)
	}

	// ── 3. Resize / Crop ───────────────────────
	if req.Width > 0 || req.Height > 0 {
		img = p.resize(img, req.Width, req.Height, req.Mode)
	}

	// ── 4. Grayscale ───────────────────────────
	if req.Grayscale {
		img = imaging.Grayscale(img)
	}

	// ── 5. Blur ────────────────────────────────
	if req.Blur > 0 {
		img = imaging.Blur(img, req.Blur)
	}

	// ── 6. Sharpen ─────────────────────────────
	if req.Sharpen {
		img = imaging.Sharpen(img, 1.5)
	}

	// ── 7. Watermark ───────────────────────────
	if req.Watermark != nil {
		var err error
		img, err = p.applyWatermark(ctx, img, req.Watermark)
		if err != nil {
			p.log.Warn().Err(err).Msg("watermark failed, skipping")
		}
	}

	// ── 8. Encode ──────────────────────────────
	targetFormat := strings.ToLower(req.Format)
	if targetFormat == "" || targetFormat == "original" {
		targetFormat = decoded.Format
		if p.cfg.AutoConvertWebP && targetFormat == "jpeg" {
			targetFormat = "webp"
		}
	}

	quality := req.Quality
	if quality <= 0 {
		quality = p.cfg.DefaultQuality
	}

	data, err := p.encode(img, targetFormat, quality)
	if err != nil {
		return nil, err
	}

	bounds := img.Bounds()
	return &TransformResult{
		Data:        data,
		Format:      targetFormat,
		Width:       bounds.Dx(),
		Height:      bounds.Dy(),
		SizeBytes:   int64(len(data)),
		ContentType: formatToMime(targetFormat),
	}, nil
}

// ─────────────────────────────────────────────
// RESIZE
// ─────────────────────────────────────────────

func (p *Processor) resize(img image.Image, width, height int, mode model.ResizeMode) image.Image {
	bounds := img.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()

	// Clamp to max dimensions
	if width > p.cfg.MaxWidth {
		width = p.cfg.MaxWidth
	}
	if height > p.cfg.MaxHeight {
		height = p.cfg.MaxHeight
	}

	// Auto-calculate missing dimension
	if width == 0 && height > 0 {
		width = int(math.Round(float64(srcW) * float64(height) / float64(srcH)))
	} else if height == 0 && width > 0 {
		height = int(math.Round(float64(srcH) * float64(width) / float64(srcW)))
	}

	switch mode {
	case model.ResizeModeCover:
		return imaging.Fill(img, width, height, imaging.Center, imaging.Lanczos)
	case model.ResizeModeContain:
		return imaging.Fit(img, width, height, imaging.Lanczos)
	case model.ResizeModeFill:
		return imaging.Resize(img, width, height, imaging.Lanczos)
	case model.ResizeModeInside:
		if srcW <= width && srcH <= height {
			return img
		}
		return imaging.Fit(img, width, height, imaging.Lanczos)
	case model.ResizeModeOutside:
		if srcW >= width && srcH >= height {
			return img
		}
		return imaging.Fill(img, width, height, imaging.Center, imaging.Lanczos)
	default:
		return imaging.Fit(img, width, height, imaging.Lanczos)
	}
}

// ─────────────────────────────────────────────
// ROTATE
// ─────────────────────────────────────────────

func (p *Processor) rotate(img image.Image, degrees int) image.Image {
	switch degrees {
	case 90:
		return imaging.Rotate90(img)
	case 180:
		return imaging.Rotate180(img)
	case 270:
		return imaging.Rotate270(img)
	default:
		return imaging.Rotate(img, float64(degrees), color.Transparent)
	}
}

// ─────────────────────────────────────────────
// FLIP
// ─────────────────────────────────────────────

func (p *Processor) flip(img image.Image, direction string) image.Image {
	switch strings.ToLower(direction) {
	case "h", "horizontal":
		return imaging.FlipH(img)
	case "v", "vertical":
		return imaging.FlipV(img)
	case "both":
		return imaging.FlipV(imaging.FlipH(img))
	default:
		return img
	}
}

// ─────────────────────────────────────────────
// WATERMARK
// ─────────────────────────────────────────────

func (p *Processor) applyWatermark(ctx context.Context, base image.Image, wm *model.Watermark) (image.Image, error) {
	obj, err := p.storage.GetObject(ctx, wm.StorageKey)
	if err != nil {
		return base, fmt.Errorf("get watermark: %w", err)
	}
	defer obj.Body.Close()

	wmDecoded, err := p.Decode(obj.Body)
	if err != nil {
		return base, fmt.Errorf("decode watermark: %w", err)
	}

	baseBounds := base.Bounds()
	wmImg := wmDecoded.Image

	// Scale watermark relative to base image width
	if wm.Scale > 0 {
		targetW := int(float64(baseBounds.Dx()) * wm.Scale)
		wmBounds := wmImg.Bounds()
		targetH := int(float64(wmBounds.Dy()) * float64(targetW) / float64(wmBounds.Dx()))
		wmImg = imaging.Resize(wmImg, targetW, targetH, imaging.Lanczos)
	}

	// Opacity
	if wm.Opacity > 0 && wm.Opacity < 1 {
		wmImg = imaging.AdjustOpacity(wmImg, wm.Opacity)
	}

	// Position
	wmBounds := wmImg.Bounds()
	var x, y int
	padding := 20
	switch strings.ToLower(wm.Position) {
	case "top-left":
		x, y = padding, padding
	case "top-right":
		x = baseBounds.Dx() - wmBounds.Dx() - padding
		y = padding
	case "bottom-left":
		x = padding
		y = baseBounds.Dy() - wmBounds.Dy() - padding
	case "bottom-right":
		x = baseBounds.Dx() - wmBounds.Dx() - padding
		y = baseBounds.Dy() - wmBounds.Dy() - padding
	default: // center
		x = (baseBounds.Dx() - wmBounds.Dx()) / 2
		y = (baseBounds.Dy() - wmBounds.Dy()) / 2
	}

	return imaging.Overlay(base, wmImg, image.Pt(x, y), 1.0), nil
}

// ─────────────────────────────────────────────
// ENCODE
// ─────────────────────────────────────────────

func (p *Processor) encode(img image.Image, format string, quality int) ([]byte, error) {
	var buf bytes.Buffer

	switch format {
	case "jpeg", "jpg":
		err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
		if err != nil {
			return nil, pkgerrors.Wrap(err, pkgerrors.CodeInternalError, "encode jpeg")
		}
	case "png":
		err := png.Encode(&buf, img)
		if err != nil {
			return nil, pkgerrors.Wrap(err, pkgerrors.CodeInternalError, "encode png")
		}
	case "webp":
		// Use imaging library's webp support via golang.org/x/image
		// For production: integrate github.com/chai2010/webp
		err := encodeWebP(&buf, img, quality)
		if err != nil {
			// Fallback to jpeg
			p.log.Warn().Err(err).Msg("webp encode failed, falling back to jpeg")
			return p.encode(img, "jpeg", quality)
		}
	case "gif":
		err := gif.Encode(&buf, img, nil)
		if err != nil {
			return nil, pkgerrors.Wrap(err, pkgerrors.CodeInternalError, "encode gif")
		}
	default:
		return nil, pkgerrors.New(pkgerrors.CodeInvalidInput, fmt.Sprintf("unsupported output format: %s", format))
	}

	return buf.Bytes(), nil
}

// encodeWebP uses chai2010/webp (stub — import resolved in full build)
func encodeWebP(w io.Writer, img image.Image, quality int) error {
	// In the real build: return webp.Encode(w, img, &webp.Options{Lossless: false, Quality: float32(quality)})
	return jpeg.Encode(w, img, &jpeg.Options{Quality: quality}) // temporary fallback
}

// ─────────────────────────────────────────────
// VARIANT BATCH GENERATOR
// ─────────────────────────────────────────────

type VariantResult struct {
	Name        string
	StorageKey  string
	Width       int
	Height      int
	Format      string
	SizeBytes   int64
	ContentType string
}

// GenerateVariants processes all configured variants for a source image in parallel.
func (p *Processor) GenerateVariants(
	ctx context.Context,
	sourceKey string,
	variants []config.ImageVariant,
) ([]VariantResult, error) {
	// Fetch source
	obj, err := p.storage.GetObject(ctx, sourceKey)
	if err != nil {
		return nil, fmt.Errorf("fetch source: %w", err)
	}
	defer obj.Body.Close()

	decoded, err := p.Decode(obj.Body)
	if err != nil {
		return nil, fmt.Errorf("decode source: %w", err)
	}

	results := make([]VariantResult, 0, len(variants))
	errCh := make(chan error, len(variants))
	resultCh := make(chan VariantResult, len(variants))

	// Fan-out
	for _, v := range variants {
		v := v
		go func() {
			req := model.ImageTransformRequest{
				Width:   v.Width,
				Height:  v.Height,
				Quality: v.Quality,
				Format:  v.Format,
				Mode:    model.ResizeMode(v.Fit),
			}

			tr, err := p.Transform(ctx, decoded, req)
			if err != nil {
				errCh <- fmt.Errorf("variant %s: %w", v.Name, err)
				return
			}

			// Derive dest key from source key + variant name
			destKey := variantKey(sourceKey, v.Name, tr.Format)

			_, err = p.storage.PutObject(ctx, storage.PutObjectRequest{
				Key:           destKey,
				Body:          bytes.NewReader(tr.Data),
				ContentType:   tr.ContentType,
				ContentLength: tr.SizeBytes,
				CacheControl:  "public, max-age=31536000, immutable",
			})
			if err != nil {
				errCh <- fmt.Errorf("store variant %s: %w", v.Name, err)
				return
			}

			resultCh <- VariantResult{
				Name:        v.Name,
				StorageKey:  destKey,
				Width:       tr.Width,
				Height:      tr.Height,
				Format:      tr.Format,
				SizeBytes:   tr.SizeBytes,
				ContentType: tr.ContentType,
			}
		}()
	}

	// Collect
	for i := 0; i < len(variants); i++ {
		select {
		case res := <-resultCh:
			results = append(results, res)
		case err := <-errCh:
			return results, err
		case <-ctx.Done():
			return results, ctx.Err()
		}
	}

	return results, nil
}

// ─────────────────────────────────────────────
// HELPERS
// ─────────────────────────────────────────────

func variantKey(sourceKey, variantName, format string) string {
	// e.g. "uploads/2024/01/abc123.jpg" → "uploads/2024/01/abc123_thumb.webp"
	ext := "." + format
	base := strings.TrimSuffix(sourceKey, "."+sourceFormat(sourceKey))
	return fmt.Sprintf("%s_%s%s", base, variantName, ext)
}

func sourceFormat(key string) string {
	parts := strings.Split(key, ".")
	if len(parts) < 2 {
		return "jpg"
	}
	return strings.ToLower(parts[len(parts)-1])
}

func formatToMime(format string) string {
	switch format {
	case "jpeg", "jpg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "webp":
		return "image/webp"
	case "avif":
		return "image/avif"
	case "gif":
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}

// MimeToFormat converts MIME type to format string.
func MimeToFormat(mime string) string {
	switch strings.ToLower(mime) {
	case "image/jpeg":
		return "jpeg"
	case "image/png":
		return "png"
	case "image/webp":
		return "webp"
	case "image/avif":
		return "avif"
	case "image/gif":
		return "gif"
	default:
		return "unknown"
	}
}

// IsAllowedFormat checks if the format is in the allowed list.
func IsAllowedFormat(format string, allowed []string) bool {
	format = strings.ToLower(format)
	for _, a := range allowed {
		if strings.ToLower(a) == format {
			return true
		}
	}
	return false
}
