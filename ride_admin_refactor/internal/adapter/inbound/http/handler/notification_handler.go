// internal/interface/http/handler/notification_handler.go
package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/yourorg/ride-admin-service/pkg/events"
)

type NotificationHandler struct {
	publisher  EventPublisher
	dispatcher NotificationDispatcher
	log        *zap.Logger
}

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

type NotificationDispatcher interface {
	Dispatch(ctx context.Context, evt events.NotificationSendEvent) error
}

func NewNotificationHandler(publisher EventPublisher, dispatcher NotificationDispatcher, log *zap.Logger) *NotificationHandler {
	return &NotificationHandler{publisher: publisher, dispatcher: dispatcher, log: log}
}

func (h *NotificationHandler) RegisterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/notifications")
	g.POST("/send", h.Send)
	g.POST("/broadcast", h.Broadcast)
	g.POST("/segment", h.SendToSegment)
}

type SendNotificationRequest struct {
	TemplateID  string         `json:"template_id" binding:"required"`
	Channels    []string       `json:"channels" binding:"required,min=1"`
	UserIDs     []string       `json:"user_ids"`
	DriverIDs   []string       `json:"driver_ids"`
	Payload     map[string]any `json:"payload"`
	Priority    string         `json:"priority" binding:"oneof=high normal low"`
	ScheduledAt *string        `json:"scheduled_at"`
}

func (h *NotificationHandler) Send(c *gin.Context) {
	var req SendNotificationRequest
	if !bindJSON(c, &req) {
		return
	}

	var userIDs, driverIDs []uuid.UUID
	for _, u := range req.UserIDs {
		if id, err := uuid.Parse(u); err == nil {
			userIDs = append(userIDs, id)
		}
	}
	for _, d := range req.DriverIDs {
		if id, err := uuid.Parse(d); err == nil {
			driverIDs = append(driverIDs, id)
		}
	}

	if len(userIDs) == 0 && len(driverIDs) == 0 {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"code":    "VALIDATION_ERROR",
			"message": "at least one user_id or driver_id required",
		})
		return
	}

	priority := req.Priority
	if priority == "" {
		priority = "normal"
	}

	evt := events.NotificationSendEvent{
		BaseEvent:  events.NewBase(events.TopicNotificationSend, getAdminID(c), getCorrelationID(c)),
		TemplateID: req.TemplateID,
		Channels:   req.Channels,
		Recipients: events.NotifRecipients{
			UserIDs:   userIDs,
			DriverIDs: driverIDs,
		},
		Payload:  req.Payload,
		Priority: priority,
	}

	if req.ScheduledAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ScheduledAt)
		if err != nil {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "VALIDATION_ERROR", "message": "invalid scheduled_at"})
			return
		}
		evt.ScheduledAt = &t
	}

	if err := h.publisher.Publish(c.Request.Context(), events.TopicNotificationSend, evt); err != nil {
		h.log.Error("failed to publish notification event", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR", "message": "failed to send notification"})
		return
	}
	if h.dispatcher != nil {
		if err := h.dispatcher.Dispatch(c.Request.Context(), evt); err != nil {
			h.log.Warn("failed to dispatch notification to notification-service", zap.Error(err))
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "message": "notification queued"})
}

func (h *NotificationHandler) Broadcast(c *gin.Context) {
	var req struct {
		TemplateID string         `json:"template_id" binding:"required"`
		Channels   []string       `json:"channels" binding:"required"`
		Payload    map[string]any `json:"payload"`
		Priority   string         `json:"priority"`
	}
	if !bindJSON(c, &req) {
		return
	}

	evt := events.NotificationSendEvent{
		BaseEvent:  events.NewBase(events.TopicNotificationSend, getAdminID(c), getCorrelationID(c)),
		TemplateID: req.TemplateID,
		Channels:   req.Channels,
		Recipients: events.NotifRecipients{Broadcast: true},
		Payload:    req.Payload,
		Priority:   req.Priority,
	}

	if err := h.publisher.Publish(c.Request.Context(), events.TopicNotificationSend, evt); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR"})
		return
	}
	if h.dispatcher != nil {
		if err := h.dispatcher.Dispatch(c.Request.Context(), evt); err != nil {
			h.log.Warn("failed to dispatch broadcast to notification-service", zap.Error(err))
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "message": "broadcast queued"})
}

func (h *NotificationHandler) SendToSegment(c *gin.Context) {
	var req struct {
		TemplateID string          `json:"template_id" binding:"required"`
		Channels   []string        `json:"channels" binding:"required"`
		Segment    *events.Segment `json:"segment" binding:"required"`
		Payload    map[string]any  `json:"payload"`
		Priority   string          `json:"priority"`
	}
	if !bindJSON(c, &req) {
		return
	}

	evt := events.NotificationSendEvent{
		BaseEvent:  events.NewBase(events.TopicNotificationSend, getAdminID(c), getCorrelationID(c)),
		TemplateID: req.TemplateID,
		Channels:   req.Channels,
		Recipients: events.NotifRecipients{Segment: req.Segment},
		Payload:    req.Payload,
		Priority:   req.Priority,
	}

	if err := h.publisher.Publish(c.Request.Context(), events.TopicNotificationSend, evt); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR"})
		return
	}
	if h.dispatcher != nil {
		if err := h.dispatcher.Dispatch(c.Request.Context(), evt); err != nil {
			h.log.Warn("failed to dispatch segment notification to notification-service", zap.Error(err))
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "message": "segment notification queued"})
}

// ─────────────────────────────────────────────────────────────────────────────
// internal/interface/http/handler/helpers.go
// Shared handler utilities
// ─────────────────────────────────────────────────────────────────────────────

// parseUUID parses a UUID route param and writes a 422 on error.
func parseUUID(c *gin.Context, param string) (uuid.UUID, error) {
	raw := c.Param(param)
	id, err := uuid.Parse(raw)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"code":    "VALIDATION_ERROR",
			"message": "invalid " + param + " (must be UUID)",
		})
		c.Abort()
	}
	return id, err
}

func parseUUIDStr(s string) (uuid.UUID, error) {
	return uuid.Parse(s)
}

// bindJSON binds JSON and writes a 400/422 on error.
func bindJSON(c *gin.Context, obj any) bool {
	if err := c.ShouldBindJSON(obj); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"code":    "VALIDATION_ERROR",
			"message": err.Error(),
		})
		return false
	}
	return true
}

// respondError maps domain errors to HTTP status codes.
func respondError(c *gin.Context, err error) {
	if de, ok := isDomainError(err); ok {
		c.JSON(de.HTTPStatus(), gin.H{
			"code":    de.Code,
			"message": de.Message,
			"details": de.Details,
		})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{
		"code":    "INTERNAL_ERROR",
		"message": "an unexpected error occurred",
	})
}

// getAdminID retrieves the authenticated admin ID from Gin context.
func getAdminID(c *gin.Context) uuid.UUID {
	if v, exists := c.Get("admin_id"); exists {
		if id, ok := v.(uuid.UUID); ok {
			return id
		}
	}
	return uuid.Nil
}

func getCorrelationID(c *gin.Context) string {
	if v, exists := c.Get("correlation_id"); exists {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return uuid.New().String()
}

// isDomainError checks if an error is a typed domain error.
func isDomainError(err error) (*DomainErr, bool) {
	type domainErrorInterface interface {
		HTTPStatus() int
		GetCode() string
		GetMessage() string
		GetDetails() map[string]any
	}
	if de, ok := err.(domainErrorInterface); ok {
		return &DomainErr{
			status:  de.HTTPStatus(),
			Code:    de.GetCode(),
			Message: de.GetMessage(),
			Details: de.GetDetails(),
		}, true
	}
	return nil, false
}

type DomainErr struct {
	status  int
	Code    string
	Message string
	Details map[string]any
}

func (d *DomainErr) HTTPStatus() int { return d.status }
