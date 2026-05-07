package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/org/cloudflare-control-service/internal/adapter/inbound/http/middleware"
	"github.com/org/cloudflare-control-service/internal/service"
	"github.com/org/cloudflare-control-service/pkg/response"
)

// ─── DNS Handler ──────────────────────────────────────────────────────────────

type DNSHandler struct {
	svc *service.DNSService
}

func NewDNSHandler(svc *service.DNSService) *DNSHandler {
	return &DNSHandler{svc: svc}
}

// @Summary List DNS records
// @Tags DNS
// @Param zoneId path string true "Zone ID"
// @Success 200 {object} response.Envelope
// @Router /zones/{zoneId}/dns [get]
func (h *DNSHandler) List(c *gin.Context) {
	zoneID := c.Param("zoneId")
	records, err := h.svc.ListRecords(c.Request.Context(), zoneID)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, records)
}

// @Summary Get a DNS record
// @Tags DNS
// @Param zoneId path string true "Zone ID"
// @Param recordId path string true "Record ID"
// @Success 200 {object} response.Envelope
// @Router /zones/{zoneId}/dns/{recordId} [get]
func (h *DNSHandler) Get(c *gin.Context) {
	zoneID := c.Param("zoneId")
	recordID := c.Param("recordId")

	record, err := h.svc.GetRecord(c.Request.Context(), zoneID, recordID)
	if err != nil {
		response.NotFound(c, "dns record not found")
		return
	}
	response.OK(c, record)
}

// @Summary Create DNS record
// @Tags DNS
// @Param zoneId path string true "Zone ID"
// @Param body body service.CreateDNSParams true "DNS Record"
// @Success 201 {object} response.Envelope
// @Router /zones/{zoneId}/dns [post]
func (h *DNSHandler) Create(c *gin.Context) {
	zoneID := c.Param("zoneId")

	var params service.CreateDNSParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	record, err := h.svc.CreateRecord(c.Request.Context(), zoneID, &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.Created(c, record)
}

// @Summary Update DNS record
// @Tags DNS
// @Param zoneId path string true "Zone ID"
// @Param recordId path string true "Record ID"
// @Success 200 {object} response.Envelope
// @Router /zones/{zoneId}/dns/{recordId} [put]
func (h *DNSHandler) Update(c *gin.Context) {
	zoneID := c.Param("zoneId")
	recordID := c.Param("recordId")

	var params service.UpdateDNSParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	record, err := h.svc.UpdateRecord(c.Request.Context(), zoneID, recordID, &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, record)
}

// @Summary Delete DNS record
// @Tags DNS
// @Param zoneId path string true "Zone ID"
// @Param recordId path string true "Record ID"
// @Success 204
// @Router /zones/{zoneId}/dns/{recordId} [delete]
func (h *DNSHandler) Delete(c *gin.Context) {
	zoneID := c.Param("zoneId")
	recordID := c.Param("recordId")

	if err := h.svc.DeleteRecord(c.Request.Context(), zoneID, recordID, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// @Summary Bulk create DNS records
// @Tags DNS
// @Param zoneId path string true "Zone ID"
// @Success 200 {object} response.Envelope
// @Router /zones/{zoneId}/dns/bulk [post]
func (h *DNSHandler) BulkCreate(c *gin.Context) {
	zoneID := c.Param("zoneId")

	var params []*service.CreateDNSParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	records, errs := h.svc.BulkCreateRecords(c.Request.Context(), zoneID, params, getActor(c))

	// Collect errors
	errMessages := make([]string, 0)
	for i, err := range errs {
		if err != nil {
			errMessages = append(errMessages, err.Error())
			records[i] = nil
		}
	}

	response.OK(c, gin.H{
		"records": records,
		"errors":  errMessages,
	})
}

// @Summary Import zone file (BIND format)
// @Tags DNS
// @Param zoneId path string true "Zone ID"
// @Router /zones/{zoneId}/dns/import [post]
func (h *DNSHandler) Import(c *gin.Context) {
	zoneID := c.Param("zoneId")

	var body struct {
		Content string `json:"content" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	result, err := h.svc.ImportZoneFile(c.Request.Context(), zoneID, body.Content, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, result)
}

// ─── Cache Handler ────────────────────────────────────────────────────────────

type CacheHandler struct {
	svc *service.CloudflareCacheService
}

func NewCacheHandler(svc *service.CloudflareCacheService) *CacheHandler {
	return &CacheHandler{svc: svc}
}

func (h *CacheHandler) PurgeEverything(c *gin.Context) {
	zoneID := c.Param("zoneId")
	if err := h.svc.PurgeEverything(c.Request.Context(), zoneID, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, gin.H{"message": "cache purged"})
}

func (h *CacheHandler) PurgeFiles(c *gin.Context) {
	zoneID := c.Param("zoneId")
	var body struct {
		URLs []string `json:"urls" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.PurgeFiles(c.Request.Context(), zoneID, body.URLs, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, gin.H{"message": "files purged", "count": len(body.URLs)})
}

func (h *CacheHandler) PurgeTags(c *gin.Context) {
	zoneID := c.Param("zoneId")
	var body struct {
		Tags []string `json:"tags" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.PurgeByTags(c.Request.Context(), zoneID, body.Tags, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, gin.H{"message": "tags purged", "count": len(body.Tags)})
}

func (h *CacheHandler) PurgeHosts(c *gin.Context) {
	zoneID := c.Param("zoneId")
	var body struct {
		Hosts []string `json:"hosts" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.PurgeByHosts(c.Request.Context(), zoneID, body.Hosts, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, gin.H{"message": "hosts purged"})
}

func (h *CacheHandler) PurgePrefixes(c *gin.Context) {
	zoneID := c.Param("zoneId")
	var body struct {
		Prefixes []string `json:"prefixes" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.PurgeByPrefixes(c.Request.Context(), zoneID, body.Prefixes, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, gin.H{"message": "prefixes purged"})
}

func (h *CacheHandler) ListRules(c *gin.Context) {
	zoneID := c.Param("zoneId")
	rules, err := h.svc.ListCacheRules(c.Request.Context(), zoneID)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, rules)
}

// ─── WAF Handler ──────────────────────────────────────────────────────────────

type WAFHandler struct {
	svc *service.WAFService
}

func NewWAFHandler(svc *service.WAFService) *WAFHandler {
	return &WAFHandler{svc: svc}
}

func (h *WAFHandler) List(c *gin.Context) {
	zoneID := c.Param("zoneId")
	rules, err := h.svc.ListRules(c.Request.Context(), zoneID)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, rules)
}

func (h *WAFHandler) Create(c *gin.Context) {
	zoneID := c.Param("zoneId")
	var params service.WAFRuleParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	rule, err := h.svc.CreateRule(c.Request.Context(), zoneID, &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.Created(c, rule)
}

func (h *WAFHandler) Update(c *gin.Context) {
	zoneID := c.Param("zoneId")
	rulesetID := c.Param("rulesetId")
	ruleID := c.Param("ruleId")
	var params service.WAFRuleParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	rule, err := h.svc.UpdateRule(c.Request.Context(), zoneID, rulesetID, ruleID, &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, rule)
}

func (h *WAFHandler) Delete(c *gin.Context) {
	zoneID := c.Param("zoneId")
	rulesetID := c.Param("rulesetId")
	ruleID := c.Param("ruleId")
	if err := h.svc.DeleteRule(c.Request.Context(), zoneID, rulesetID, ruleID, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *WAFHandler) ValidateExpression(c *gin.Context) {
	zoneID := c.Param("zoneId")
	var body struct {
		Expression string `json:"expression" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	result, err := h.svc.ValidateExpression(c.Request.Context(), zoneID, body.Expression)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, result)
}

// ─── Rate Limit Handler ───────────────────────────────────────────────────────

type RateLimitHandler struct {
	svc *service.RateLimitService
}

func NewRateLimitHandler(svc *service.RateLimitService) *RateLimitHandler {
	return &RateLimitHandler{svc: svc}
}

func (h *RateLimitHandler) List(c *gin.Context) {
	zoneID := c.Param("zoneId")
	rules, err := h.svc.ListRules(c.Request.Context(), zoneID)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, rules)
}

func (h *RateLimitHandler) Create(c *gin.Context) {
	zoneID := c.Param("zoneId")
	var params service.RateLimitParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	rule, err := h.svc.CreateRule(c.Request.Context(), zoneID, &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.Created(c, rule)
}

func (h *RateLimitHandler) Delete(c *gin.Context) {
	zoneID := c.Param("zoneId")
	rulesetID := c.Param("rulesetId")
	ruleID := c.Param("ruleId")
	if err := h.svc.DeleteRule(c.Request.Context(), zoneID, rulesetID, ruleID, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func getActor(c *gin.Context) service.Actor {
	if raw, ok := c.Get(middleware.ActorKey); ok {
		if claims, ok := raw.(*middleware.Claims); ok {
			return service.Actor{
				ID:        claims.ActorID,
				Name:      claims.ActorName,
				Type:      claims.ActorType,
				IPAddress: c.ClientIP(),
				UserAgent: c.Request.UserAgent(),
				RequestID: c.GetString(middleware.RequestIDKey),
			}
		}
	}
	return service.Actor{
		ID:        "anonymous",
		Name:      "anonymous",
		Type:      "unknown",
		IPAddress: c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		RequestID: c.GetString(middleware.RequestIDKey),
	}
}
