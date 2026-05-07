// internal/interface/http/handler/support_handler.go
package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/google/uuid"
	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/middleware"
	appsupport "github.com/yourorg/ride-admin-service/internal/application/support"
	domainsupport "github.com/yourorg/ride-admin-service/internal/domain/support"
)

type SupportHandler struct {
	svc *appsupport.Service
	log *zap.Logger
}

func NewSupportHandler(svc *appsupport.Service, log *zap.Logger) *SupportHandler {
	return &SupportHandler{svc: svc, log: log}
}

func (h *SupportHandler) RegisterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/support/tickets")
	g.GET("", h.List)
	g.POST("", h.Create)
	g.GET("/:id", h.Get)
	g.POST("/:id/assign", h.Assign)
	g.POST("/:id/reply", h.Reply)
	g.POST("/:id/resolve", h.Resolve)
	g.POST("/:id/escalate", h.Escalate)
	g.POST("/:id/close", h.Close)
	g.GET("/stats/overdue", h.OverdueCount)
}

func (h *SupportHandler) List(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit > 100 {
		limit = 100
	}

	filter := appsupport.ListFilter{Page: page, Limit: limit}
	if s := c.Query("status"); s != "" {
		st := domainsupport.TicketStatus(s)
		filter.Status = &st
	}
	if p := c.Query("priority"); p != "" {
		prio := domainsupport.Priority(p)
		filter.Priority = &prio
	}
	if cat := c.Query("category"); cat != "" {
		catVal := domainsupport.Category(cat)
		filter.Category = &catVal
	}
	if a := c.Query("assigned_to"); a != "" {
		if id, err := uuid.Parse(a); err == nil {
			filter.AssignedTo = &id
		}
	}

	tickets, total, err := h.svc.ListTickets(c.Request.Context(), filter)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, tickets, page, limit, total)
}

func (h *SupportHandler) Get(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	ticket, err := h.svc.GetTicket(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, ticket)
}

func (h *SupportHandler) Create(c *gin.Context) {
	var req struct {
		Subject      string   `json:"subject" binding:"required"`
		Description  string   `json:"description"`
		Category     string   `json:"category" binding:"required"`
		Priority     string   `json:"priority" binding:"required,oneof=low medium high critical"`
		ReporterID   string   `json:"reporter_id" binding:"required,uuid"`
		ReporterType string   `json:"reporter_type" binding:"required,oneof=user driver"`
		RideID       *string  `json:"ride_id"`
		CouponID     *string  `json:"coupon_id"`
		Tags         []string `json:"tags"`
	}
	if !bindJSON(c, &req) {
		return
	}

	reporterID, _ := uuid.Parse(req.ReporterID)
	cmd := appsupport.CreateTicketCmd{
		Subject:      req.Subject,
		Description:  req.Description,
		Category:     domainsupport.Category(req.Category),
		Priority:     domainsupport.Priority(req.Priority),
		ReporterID:   reporterID,
		ReporterType: req.ReporterType,
		Tags:         req.Tags,
	}
	if req.RideID != nil {
		if id, err := uuid.Parse(*req.RideID); err == nil {
			cmd.RideID = &id
		}
	}
	if req.CouponID != nil {
		if id, err := uuid.Parse(*req.CouponID); err == nil {
			cmd.CouponID = &id
		}
	}

	ticket, err := h.svc.CreateTicket(c.Request.Context(), cmd)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Created(c, ticket)
}

func (h *SupportHandler) Assign(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req struct {
		AdminID string `json:"admin_id" binding:"required,uuid"`
	}
	if !bindJSON(c, &req) {
		return
	}

	adminID, _ := uuid.Parse(req.AdminID)
	if err := h.svc.AssignTicket(c.Request.Context(), id, adminID); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "ticket assigned"})
}

func (h *SupportHandler) Reply(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req struct {
		Body        string   `json:"body" binding:"required"`
		IsInternal  bool     `json:"is_internal"`
		Attachments []string `json:"attachments"`
	}
	if !bindJSON(c, &req) {
		return
	}

	if err := h.svc.Reply(c.Request.Context(), appsupport.ReplyTicketCmd{
		TicketID:    id,
		AuthorID:    getAdminID(c),
		Body:        req.Body,
		IsInternal:  req.IsInternal,
		Attachments: req.Attachments,
	}); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *SupportHandler) Resolve(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req struct {
		Note string `json:"note"`
	}
	if !bindJSON(c, &req) {
		return
	}

	if err := h.svc.Resolve(c.Request.Context(), id, getAdminID(c), req.Note); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "ticket resolved"})
}

func (h *SupportHandler) Escalate(c *gin.Context) {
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

	if err := h.svc.Escalate(c.Request.Context(), id, getAdminID(c), req.Reason); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "ticket escalated"})
}

func (h *SupportHandler) Close(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	if err := h.svc.Close(c.Request.Context(), id, getAdminID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "ticket closed"})
}

func (h *SupportHandler) OverdueCount(c *gin.Context) {
	count, err := h.svc.OverdueCount(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, gin.H{"overdue_count": count})
}
