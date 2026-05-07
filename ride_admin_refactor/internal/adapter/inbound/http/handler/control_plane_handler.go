package handler

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	outboundhttp "github.com/yourorg/ride-admin-service/internal/adapter/outbound/http"
)

type ControlPlaneHandler struct {
	adapter  *outboundhttp.ControlPlaneAdapter
	pub      AdminCommandPublisher
	services map[string]string
	log      *zap.Logger
}

type AdminCommandPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

func NewControlPlaneHandler(adapter *outboundhttp.ControlPlaneAdapter, pub AdminCommandPublisher, services map[string]string, log *zap.Logger) *ControlPlaneHandler {
	return &ControlPlaneHandler{adapter: adapter, pub: pub, services: services, log: log}
}

func (h *ControlPlaneHandler) RegisterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/control-plane")
	g.GET("/services", h.ListServices)
	g.GET("/services/health", h.HealthCheckServices)
	g.POST("/execute", h.Execute)
	g.POST("/execute-nats", h.ExecuteNATS)
}

func (h *ControlPlaneHandler) ListServices(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": true, "services": h.services})
}

func (h *ControlPlaneHandler) HealthCheckServices(c *gin.Context) {
	keys := make([]string, 0, len(h.services))
	for k := range h.services {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	results := make([]outboundhttp.ProbeResponse, 0, len(keys))
	healthy := 0
	for _, k := range keys {
		base := ensureHTTP(strings.TrimSpace(h.services[k]))
		r := h.adapter.Probe(ctx, k, base)
		if r.Healthy {
			healthy++
		}
		results = append(results, r)
	}
	c.JSON(http.StatusOK, gin.H{
		"success":       true,
		"total":         len(results),
		"healthy_count": healthy,
		"results":       results,
	})
}

func (h *ControlPlaneHandler) Execute(c *gin.Context) {
	var req struct {
		Service        string         `json:"service" binding:"required"`
		Action         string         `json:"action" binding:"required"`
		Payload        map[string]any `json:"payload"`
		IdempotencyKey string         `json:"idempotency_key"`
	}
	if !bindJSON(c, &req) {
		return
	}
	baseURL := strings.TrimSpace(h.services[req.Service])
	if baseURL == "" {
		c.JSON(http.StatusNotFound, gin.H{"code": "SERVICE_NOT_FOUND", "message": "unknown service"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	resp, err := h.adapter.Execute(ctx, outboundhttp.ExecuteRequest{
		Service:        req.Service,
		BaseURL:        ensureHTTP(baseURL),
		IdempotencyKey: req.IdempotencyKey,
		Action:         req.Action,
		Payload:        req.Payload,
	})
	if err != nil {
		h.log.Error("control-plane execution failed", zap.String("service", req.Service), zap.Error(err))
		c.JSON(http.StatusBadGateway, gin.H{"code": "DOWNSTREAM_ERROR", "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "result": resp})
}

func (h *ControlPlaneHandler) ExecuteNATS(c *gin.Context) {
	if h.pub == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "PUBLISHER_UNAVAILABLE", "message": "nats publisher not configured"})
		return
	}
	var req struct {
		Service        string         `json:"service" binding:"required"`
		Action         string         `json:"action" binding:"required"`
		Payload        map[string]any `json:"payload"`
		IdempotencyKey string         `json:"idempotency_key"`
	}
	if !bindJSON(c, &req) {
		return
	}
	service := strings.TrimSpace(req.Service)
	if service == "" || strings.Contains(service, " ") {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "VALIDATION_ERROR", "message": "invalid service"})
		return
	}
	topic := "admin.control." + strings.ReplaceAll(service, "/", ".") + ".command"
	event := map[string]any{
		"service":         service,
		"action":          req.Action,
		"payload":         req.Payload,
		"idempotency_key": req.IdempotencyKey,
		"requested_at":    time.Now().UTC().Format(time.RFC3339),
	}
	if err := h.pub.Publish(c.Request.Context(), topic, event); err != nil {
		h.log.Error("publish admin nats command failed", zap.String("topic", topic), zap.Error(err))
		c.JSON(http.StatusBadGateway, gin.H{"code": "PUBLISH_FAILED", "message": err.Error()})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "topic": topic, "published": true})
}

func ensureHTTP(base string) string {
	if strings.HasPrefix(base, "http://") || strings.HasPrefix(base, "https://") {
		return base
	}
	return "http://" + base
}
