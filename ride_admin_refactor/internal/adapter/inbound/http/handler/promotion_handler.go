// internal/interface/http/handler/promotion_handler.go
// Promotion HTTP handler — CRUD + banner upload/replace + targeting.
package handler

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/middleware"
	apppromo "github.com/yourorg/ride-admin-service/internal/application/promotion"
	domainpromo "github.com/yourorg/ride-admin-service/internal/domain/promotion"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

type PromotionHandler struct {
	svc *apppromo.Service
	log *zap.Logger
}

func NewPromotionHandler(svc *apppromo.Service, log *zap.Logger) *PromotionHandler {
	return &PromotionHandler{svc: svc, log: log}
}

func (h *PromotionHandler) RegisterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/promotions")
	g.GET("", h.List)
	g.POST("", h.Create)
	g.GET("/:id", h.Get)
	g.PATCH("/:id", h.Update)
	g.DELETE("/:id", h.Delete)
	g.POST("/:id/schedule", h.Schedule)
	g.POST("/:id/activate", h.Activate)
	g.POST("/:id/end", h.End)
	g.POST("/:id/targeting", h.SetTargeting)
	g.POST("/:id/coupon", h.LinkCoupon)

	// Banner management
	banners := g.Group("/:id/banners")
	banners.POST("", h.UploadBanner)             // multipart upload
	banners.PUT("/:media_type", h.ReplaceBanner) // replace by type
	banners.DELETE("/:banner_id", h.DeleteBanner)
	banners.GET("", h.ListBanners)
}

// ─── Request Types ────────────────────────────────────────────────────────────

type CreatePromotionRequest struct {
	Type          string   `json:"type" binding:"required,oneof=banner cashback discount free_ride referral event"`
	Title         string   `json:"title" binding:"required"`
	Description   string   `json:"description"`
	StartAt       string   `json:"start_at" binding:"required"`
	EndAt         string   `json:"end_at" binding:"required"`
	TermsURL      string   `json:"terms_url"`
	ActionURL     string   `json:"action_url"`
	ActionLabel   string   `json:"action_label"`
	Tags          []string `json:"tags"`
	IsHighlighted bool     `json:"is_highlighted"`
	DisplayOrder  int      `json:"display_order"`
}

type UpdatePromotionRequest struct {
	Title         *string  `json:"title"`
	Description   *string  `json:"description"`
	EndAt         *string  `json:"end_at"`
	TermsURL      *string  `json:"terms_url"`
	ActionURL     *string  `json:"action_url"`
	ActionLabel   *string  `json:"action_label"`
	IsHighlighted *bool    `json:"is_highlighted"`
	DisplayOrder  *int     `json:"display_order"`
	Tags          []string `json:"tags"`
}

// ─── Handlers ─────────────────────────────────────────────────────────────────

func (h *PromotionHandler) List(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit > 100 {
		limit = 100
	}

	filter := apppromo.ListFilter{Page: page, Limit: limit}
	if s := c.Query("status"); s != "" {
		st := domainpromo.PromotionStatus(s)
		filter.Status = &st
	}
	if t := c.Query("type"); t != "" {
		pt := domainpromo.PromotionType(t)
		filter.Type = &pt
	}

	promos, total, err := h.svc.ListPromotions(c.Request.Context(), filter)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, promos, page, limit, total)
}

func (h *PromotionHandler) Get(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	promo, err := h.svc.GetPromotion(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, promo)
}

func (h *PromotionHandler) Create(c *gin.Context) {
	var req CreatePromotionRequest
	if !bindJSON(c, &req) {
		return
	}

	startAt, err := time.Parse(time.RFC3339, req.StartAt)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "VALIDATION_ERROR", "message": "invalid start_at"})
		return
	}
	endAt, err := time.Parse(time.RFC3339, req.EndAt)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "VALIDATION_ERROR", "message": "invalid end_at"})
		return
	}

	promo, err := h.svc.CreatePromotion(c.Request.Context(), apppromo.CreatePromotionCmd{
		Type:          domainpromo.PromotionType(req.Type),
		Title:         req.Title,
		Description:   req.Description,
		StartAt:       startAt,
		EndAt:         endAt,
		TermsURL:      req.TermsURL,
		ActionURL:     req.ActionURL,
		ActionLabel:   req.ActionLabel,
		Tags:          req.Tags,
		IsHighlighted: req.IsHighlighted,
		DisplayOrder:  req.DisplayOrder,
		ActorID:       getAdminID(c),
		TraceID:       getCorrelationID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Created(c, promo)
}

func (h *PromotionHandler) Update(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req UpdatePromotionRequest
	if !bindJSON(c, &req) {
		return
	}

	var endAt *time.Time
	if req.EndAt != nil {
		t, err := time.Parse(time.RFC3339, *req.EndAt)
		if err != nil {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "VALIDATION_ERROR", "message": "invalid end_at"})
			return
		}
		endAt = &t
	}

	promo, err := h.svc.UpdatePromotion(c.Request.Context(), apppromo.UpdatePromotionCmd{
		PromotionID:   id,
		Title:         req.Title,
		Description:   req.Description,
		EndAt:         endAt,
		TermsURL:      req.TermsURL,
		ActionURL:     req.ActionURL,
		ActionLabel:   req.ActionLabel,
		IsHighlighted: req.IsHighlighted,
		DisplayOrder:  req.DisplayOrder,
		Tags:          req.Tags,
		ActorID:       getAdminID(c),
		TraceID:       getCorrelationID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, promo)
}

func (h *PromotionHandler) Delete(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	if err := h.svc.DeletePromotion(c.Request.Context(), id, getAdminID(c), getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *PromotionHandler) Schedule(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	if err := h.svc.SchedulePromotion(c.Request.Context(), id, getAdminID(c), getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "promotion scheduled"})
}

func (h *PromotionHandler) Activate(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	if err := h.svc.ActivatePromotion(c.Request.Context(), id, getAdminID(c), getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "promotion activated"})
}

func (h *PromotionHandler) End(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	if err := h.svc.EndPromotion(c.Request.Context(), id, getAdminID(c), getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "promotion ended"})
}

func (h *PromotionHandler) SetTargeting(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req struct {
		Segment *events.Segment `json:"segment" binding:"required"`
	}
	if !bindJSON(c, &req) {
		return
	}

	if err := h.svc.SetTargeting(c.Request.Context(), id, req.Segment, getAdminID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *PromotionHandler) LinkCoupon(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req struct {
		CouponID string `json:"coupon_id" binding:"required,uuid"`
	}
	if !bindJSON(c, &req) {
		return
	}

	couponID, _ := uuid.Parse(req.CouponID)
	if err := h.svc.LinkCoupon(c.Request.Context(), id, couponID, getAdminID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ─── Banner Handlers ──────────────────────────────────────────────────────────

// UploadBanner handles multipart/form-data banner image upload.
func (h *PromotionHandler) UploadBanner(c *gin.Context) {
	promoID, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	// Validate multipart form
	if err := c.Request.ParseMultipartForm(5 << 20); err != nil { // 5MB max
		c.JSON(http.StatusBadRequest, gin.H{"code": "VALIDATION_ERROR", "message": "file too large (max 5MB)"})
		return
	}

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "VALIDATION_ERROR", "message": "file field required"})
		return
	}
	defer file.Close()

	content, err := io.ReadAll(file)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR", "message": "failed to read file"})
		return
	}

	// Detect MIME type from content (not header — more secure)
	mimeType := http.DetectContentType(content)
	allowedMimes := map[string]bool{
		"image/jpeg": true, "image/png": true,
		"image/webp": true, "image/gif": true,
	}
	if !allowedMimes[mimeType] {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"code":    "VALIDATION_ERROR",
			"message": fmt.Sprintf("unsupported image type: %s", mimeType),
		})
		return
	}

	mediaType := domainpromo.MediaType(c.DefaultPostForm("media_type", "banner"))
	altText := c.PostForm("alt_text")
	deepLink := c.PostForm("deep_link")
	orderStr := c.DefaultPostForm("order", "0")
	order, _ := strconv.Atoi(orderStr)

	banner, err := h.svc.UploadBanner(c.Request.Context(), apppromo.UploadBannerCmd{
		PromotionID: promoID,
		FileName:    header.Filename,
		Content:     content,
		MimeType:    mimeType,
		MediaType:   mediaType,
		AltText:     altText,
		DeepLink:    deepLink,
		Order:       order,
		SizeBytes:   int64(len(content)),
		ActorID:     getAdminID(c),
		TraceID:     getCorrelationID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Created(c, banner)
}

// ReplaceBanner replaces a banner by media type (e.g., PATCH /promotions/:id/banners/banner).
func (h *PromotionHandler) ReplaceBanner(c *gin.Context) {
	promoID, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	mediaTypeStr := c.Param("media_type")
	mediaType := domainpromo.MediaType(mediaTypeStr)

	if err := c.Request.ParseMultipartForm(5 << 20); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "VALIDATION_ERROR", "message": "file too large (max 5MB)"})
		return
	}

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "VALIDATION_ERROR", "message": "file field required"})
		return
	}
	defer file.Close()

	content, err := io.ReadAll(file)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR"})
		return
	}

	mimeType := http.DetectContentType(content)

	banner, err := h.svc.ReplaceBanner(c.Request.Context(), apppromo.ReplaceBannerCmd{
		PromotionID: promoID,
		MediaType:   mediaType,
		FileName:    header.Filename,
		Content:     content,
		MimeType:    mimeType,
		SizeBytes:   int64(len(content)),
		ActorID:     getAdminID(c),
		TraceID:     getCorrelationID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, banner)
}

func (h *PromotionHandler) DeleteBanner(c *gin.Context) {
	promoID, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	bannerID, err := parseUUID(c, "banner_id")
	if err != nil {
		return
	}

	if err := h.svc.DeleteBanner(c.Request.Context(), promoID, bannerID, getAdminID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *PromotionHandler) ListBanners(c *gin.Context) {
	promoID, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	promo, err := h.svc.GetPromotion(c.Request.Context(), promoID)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, promo.ActiveBanners())
}
