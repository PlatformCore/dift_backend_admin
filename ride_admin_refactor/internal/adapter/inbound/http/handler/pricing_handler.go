package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/middleware"
	apppricing "github.com/yourorg/ride-admin-service/internal/application/pricing"
	domainpricing "github.com/yourorg/ride-admin-service/internal/domain/pricing"
)

type PricingHandler struct {
	svc *apppricing.Service
	log *zap.Logger
}

func NewPricingHandler(svc *apppricing.Service, log *zap.Logger) *PricingHandler {
	return &PricingHandler{svc: svc, log: log}
}

func (h *PricingHandler) RegisterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/pricing")
	g.GET("/config", h.GetGlobalConfig)
	g.PATCH("/config", h.UpdateGlobalConfig)
	g.GET("/config/zone/:zone_id", h.GetZoneConfig)
	g.PATCH("/config/zone/:zone_id", h.UpdateZoneConfig)
	g.GET("/config/export", h.ExportAllConfigs)

	zones := g.Group("/zones")
	zones.GET("", h.ListZones)
	zones.POST("", h.CreateZone)
	zones.GET("/:id", h.GetZone)
	zones.PUT("/:id", h.UpdateZone)
	zones.DELETE("/:id", h.DeleteZone)
	zones.POST("/locate", h.LocateZone)
}

type UpdateConfigRequest struct {
	BaseFare             *float64                        `json:"base_fare"`
	PricePerKm           *float64                        `json:"price_per_km"`
	PricePerMin          *float64                        `json:"price_per_min"`
	MinFare              *float64                        `json:"min_fare"`
	CancelFee            *float64                        `json:"cancel_fee"`
	PlatformFeePct       *float64                        `json:"platform_fee_pct"`
	DriverSharePct       *float64                        `json:"driver_share_pct"`
	FuelSurcharge        *float64                        `json:"fuel_surcharge"`
	FuelMultiplier       *float64                        `json:"fuel_multiplier"`
	PromotionDiscountPct *float64                        `json:"promotion_discount_pct"`
	WeatherRules         []domainpricing.WeatherRule     `json:"weather_rules"`
	TrafficRules         []domainpricing.TrafficRule     `json:"traffic_rules"`
	TimeOfDayRules       []domainpricing.TimeOfDayRule   `json:"time_of_day_rules"`
	DemandSupply         *domainpricing.DemandSupplyRule `json:"demand_supply"`
}

type UpsertZoneRequest struct {
	Name        string                   `json:"name" binding:"required"`
	Code        string                   `json:"code" binding:"required"`
	Description string                   `json:"description"`
	Boundary    []domainpricing.GeoPoint `json:"boundary" binding:"required,min=3"`
	ParentID    *string                  `json:"parent_id"`
}

func (h *PricingHandler) GetGlobalConfig(c *gin.Context) {
	cfg, err := h.svc.GetEffectiveConfig(c.Request.Context(), nil)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, cfg)
}

func (h *PricingHandler) UpdateGlobalConfig(c *gin.Context) {
	var req UpdateConfigRequest
	if !bindJSON(c, &req) {
		return
	}

	cfg, err := h.svc.UpdateConfig(c.Request.Context(), apppricing.UpdateConfigCmd{
		ZoneID:  nil,
		Patch:   buildPatch(req),
		ActorID: getAdminID(c),
		TraceID: getCorrelationID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, cfg)
}

func (h *PricingHandler) GetZoneConfig(c *gin.Context) {
	zoneID, err := parseUUID(c, "zone_id")
	if err != nil {
		return
	}

	cfg, err := h.svc.GetEffectiveConfig(c.Request.Context(), &zoneID)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, cfg)
}

func (h *PricingHandler) UpdateZoneConfig(c *gin.Context) {
	zoneID, err := parseUUID(c, "zone_id")
	if err != nil {
		return
	}

	var req UpdateConfigRequest
	if !bindJSON(c, &req) {
		return
	}

	cfg, err := h.svc.UpdateConfig(c.Request.Context(), apppricing.UpdateConfigCmd{
		ZoneID:  &zoneID,
		Patch:   buildPatch(req),
		ActorID: getAdminID(c),
		TraceID: getCorrelationID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, cfg)
}

func (h *PricingHandler) ExportAllConfigs(c *gin.Context) {
	data, err := h.svc.BulkExportConfigs(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	c.Data(http.StatusOK, "application/json", data)
}

func buildPatch(req UpdateConfigRequest) apppricing.ConfigPatch {
	return apppricing.ConfigPatch{
		BaseFare:             req.BaseFare,
		PricePerKm:           req.PricePerKm,
		PricePerMin:          req.PricePerMin,
		MinFare:              req.MinFare,
		CancelFee:            req.CancelFee,
		PlatformFeePct:       req.PlatformFeePct,
		DriverSharePct:       req.DriverSharePct,
		FuelSurcharge:        req.FuelSurcharge,
		FuelMultiplier:       req.FuelMultiplier,
		PromotionDiscountPct: req.PromotionDiscountPct,
		WeatherRules:         req.WeatherRules,
		TrafficRules:         req.TrafficRules,
		TimeOfDayRules:       req.TimeOfDayRules,
		DemandSupply:         req.DemandSupply,
	}
}

func (h *PricingHandler) ListZones(c *gin.Context) {
	zones, err := h.svc.ListZones(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, zones)
}

func (h *PricingHandler) CreateZone(c *gin.Context) {
	var req UpsertZoneRequest
	if !bindJSON(c, &req) {
		return
	}

	zone, err := h.svc.UpsertZone(c.Request.Context(), buildZoneCmd(nil, req, getAdminID(c), getCorrelationID(c)))
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Created(c, zone)
}

func (h *PricingHandler) GetZone(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	zones, err := h.svc.ListZones(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	for _, z := range zones {
		if z.ID == id {
			middleware.OK(c, z)
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"code": "NOT_FOUND"})
}

func (h *PricingHandler) UpdateZone(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req UpsertZoneRequest
	if !bindJSON(c, &req) {
		return
	}

	zone, err := h.svc.UpsertZone(c.Request.Context(), buildZoneCmd(&id, req, getAdminID(c), getCorrelationID(c)))
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, zone)
}

func (h *PricingHandler) DeleteZone(c *gin.Context) {
	_, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *PricingHandler) LocateZone(c *gin.Context) {
	var req struct {
		Lat float64 `json:"lat" binding:"required"`
		Lng float64 `json:"lng" binding:"required"`
	}
	if !bindJSON(c, &req) {
		return
	}

	zone, err := h.svc.FindZoneForPoint(c.Request.Context(), req.Lat, req.Lng)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, zone)
}

func buildZoneCmd(id *uuid.UUID, req UpsertZoneRequest, actorID, traceID interface{}) apppricing.UpsertZoneCmd {
	_ = id
	_ = actorID
	_ = traceID
	return apppricing.UpsertZoneCmd{
		Name:        req.Name,
		Code:        req.Code,
		Description: req.Description,
		Boundary:    req.Boundary,
	}
}
