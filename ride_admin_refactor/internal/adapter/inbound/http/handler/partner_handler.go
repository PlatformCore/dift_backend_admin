// internal/interface/http/handler/partner_handler.go
package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/google/uuid"
	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/middleware"
	apppartner "github.com/yourorg/ride-admin-service/internal/application/partner"
	domainpartner "github.com/yourorg/ride-admin-service/internal/domain/partner"
)

type PartnerHandler struct {
	svc *apppartner.Service
	log *zap.Logger
}

func NewPartnerHandler(svc *apppartner.Service, log *zap.Logger) *PartnerHandler {
	return &PartnerHandler{svc: svc, log: log}
}

func (h *PartnerHandler) RegisterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/partners")
	g.GET("", h.List)
	g.POST("", h.Create)
	g.GET("/:id", h.Get)
	g.PATCH("/:id", h.Update)
	g.DELETE("/:id", h.Delete)
	g.POST("/:id/approve", h.Approve)
	g.POST("/:id/suspend", h.Suspend)
	g.POST("/:id/reinstate", h.Reinstate)
	g.POST("/:id/feature", h.Feature)

	// Catalog
	catalog := g.Group("/:id/catalog")
	catalog.GET("", h.ListCatalog)
	catalog.POST("", h.UpsertCatalogItem)
	catalog.DELETE("/items/:item_id", h.DeleteCatalogItem)
	catalog.POST("/availability", h.ToggleAvailability)
}

func (h *PartnerHandler) List(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit > 100 {
		limit = 100
	}

	filter := apppartner.ListPartnerFilter{Page: page, Limit: limit}
	if s := c.Query("status"); s != "" {
		st := domainpartner.PartnerStatus(s)
		filter.Status = &st
	}
	if t := c.Query("type"); t != "" {
		pt := domainpartner.PartnerType(t)
		filter.Type = &pt
	}
	if n := c.Query("name"); n != "" {
		filter.Name = &n
	}
	if city := c.Query("city"); city != "" {
		filter.City = &city
	}

	partners, total, err := h.svc.ListPartners(c.Request.Context(), filter)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, partners, page, limit, total)
}

func (h *PartnerHandler) Get(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	partner, err := h.svc.GetPartner(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, partner)
}

func (h *PartnerHandler) Create(c *gin.Context) {
	var req struct {
		Type           string   `json:"type" binding:"required"`
		Name           string   `json:"name" binding:"required"`
		Slug           string   `json:"slug" binding:"required"`
		Description    string   `json:"description"`
		Email          string   `json:"email"`
		Phone          string   `json:"phone"`
		Address        string   `json:"address"`
		City           string   `json:"city"`
		Province       string   `json:"province"`
		Country        string   `json:"country"`
		Lat            float64  `json:"lat"`
		Lng            float64  `json:"lng"`
		ZoneID         *string  `json:"zone_id"`
		TaxID          string   `json:"tax_id"`
		CommissionPct  float64  `json:"commission_pct"`
		DeliveryFee    float64  `json:"delivery_fee"`
		MinOrderAmount float64  `json:"min_order_amount"`
		Tags           []string `json:"tags"`
	}
	if !bindJSON(c, &req) {
		return
	}

	var zoneID *uuid.UUID
	if req.ZoneID != nil {
		if id, err := uuid.Parse(*req.ZoneID); err == nil {
			zoneID = &id
		}
	}

	partner, err := h.svc.CreatePartner(c.Request.Context(), apppartner.CreatePartnerCmd{
		Type:           domainpartner.PartnerType(req.Type),
		Name:           req.Name,
		Slug:           req.Slug,
		Description:    req.Description,
		Email:          req.Email,
		Phone:          req.Phone,
		Address:        req.Address,
		City:           req.City,
		Province:       req.Province,
		Country:        req.Country,
		Lat:            req.Lat,
		Lng:            req.Lng,
		ZoneID:         zoneID,
		TaxID:          req.TaxID,
		CommissionPct:  req.CommissionPct,
		DeliveryFee:    req.DeliveryFee,
		MinOrderAmount: req.MinOrderAmount,
		Tags:           req.Tags,
		ActorID:        getAdminID(c),
		TraceID:        getCorrelationID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Created(c, partner)
}

func (h *PartnerHandler) Update(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req struct {
		Name           *string  `json:"name"`
		Description    *string  `json:"description"`
		CommissionPct  *float64 `json:"commission_pct"`
		DeliveryFee    *float64 `json:"delivery_fee"`
		MinOrderAmount *float64 `json:"min_order_amount"`
		IsFeatured     *bool    `json:"is_featured"`
		Tags           []string `json:"tags"`
	}
	if !bindJSON(c, &req) {
		return
	}

	partner, err := h.svc.UpdatePartner(c.Request.Context(), apppartner.UpdatePartnerCmd{
		PartnerID:      id,
		Name:           req.Name,
		Description:    req.Description,
		CommissionPct:  req.CommissionPct,
		DeliveryFee:    req.DeliveryFee,
		MinOrderAmount: req.MinOrderAmount,
		IsFeatured:     req.IsFeatured,
		Tags:           req.Tags,
		ActorID:        getAdminID(c),
		TraceID:        getCorrelationID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, partner)
}

func (h *PartnerHandler) Delete(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	if err := h.svc.DeletePartner(c.Request.Context(), id, getAdminID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *PartnerHandler) Approve(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	if err := h.svc.ApprovePartner(c.Request.Context(), id, getAdminID(c), getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "partner approved"})
}

func (h *PartnerHandler) Suspend(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	var req struct {
		Reason string `json:"reason" binding:"required"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if err := h.svc.SuspendPartner(c.Request.Context(), id, getAdminID(c), req.Reason, getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "partner suspended"})
}

func (h *PartnerHandler) Reinstate(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	if err := h.svc.ReinstatePartner(c.Request.Context(), id, getAdminID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "partner reinstated"})
}

func (h *PartnerHandler) Feature(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	var req struct {
		Featured bool `json:"featured"`
	}
	if !bindJSON(c, &req) {
		return
	}
	// Feature toggle via update
	_, err = h.svc.UpdatePartner(c.Request.Context(), apppartner.UpdatePartnerCmd{
		PartnerID:  id,
		IsFeatured: &req.Featured,
		ActorID:    getAdminID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ─── Catalog Handlers ─────────────────────────────────────────────────────────

func (h *PartnerHandler) ListCatalog(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	items, total, err := h.svc.ListCatalogItems(c.Request.Context(), id, page, limit)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, items, page, limit, total)
}

func (h *PartnerHandler) UpsertCatalogItem(c *gin.Context) {
	partnerID, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req struct {
		ItemID      *string  `json:"item_id"`
		SKU         string   `json:"sku"`
		Name        string   `json:"name" binding:"required"`
		Description string   `json:"description"`
		Category    string   `json:"category"`
		Price       float64  `json:"price" binding:"required,gt=0"`
		SalePrice   *float64 `json:"sale_price"`
		Currency    string   `json:"currency"`
		ImageURL    string   `json:"image_url"`
		IsAvailable bool     `json:"is_available"`
		SortOrder   int      `json:"sort_order"`
		Tags        []string `json:"tags"`
	}
	if !bindJSON(c, &req) {
		return
	}

	var itemID *uuid.UUID
	if req.ItemID != nil {
		if id, err := uuid.Parse(*req.ItemID); err == nil {
			itemID = &id
		}
	}

	item, err := h.svc.UpsertCatalogItem(c.Request.Context(), apppartner.UpsertCatalogItemCmd{
		ItemID:      itemID,
		PartnerID:   partnerID,
		SKU:         req.SKU,
		Name:        req.Name,
		Description: req.Description,
		Category:    req.Category,
		Price:       req.Price,
		SalePrice:   req.SalePrice,
		ImageURL:    req.ImageURL,
		IsAvailable: req.IsAvailable,
		SortOrder:   req.SortOrder,
		Tags:        req.Tags,
		ActorID:     getAdminID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Created(c, item)
}

func (h *PartnerHandler) DeleteCatalogItem(c *gin.Context) {
	itemID, err := parseUUID(c, "item_id")
	if err != nil {
		return
	}
	if err := h.svc.DeleteCatalogItem(c.Request.Context(), itemID); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *PartnerHandler) ToggleAvailability(c *gin.Context) {
	partnerID, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	var req struct {
		Available bool `json:"available"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if err := h.svc.ToggleCatalogAvailability(c.Request.Context(), partnerID, req.Available); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
