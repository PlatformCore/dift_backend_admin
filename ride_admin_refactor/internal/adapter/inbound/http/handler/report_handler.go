// internal/interface/http/handler/report_handler.go
package handler

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/google/uuid"
	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/middleware"
	appreport "github.com/yourorg/ride-admin-service/internal/application/report"
	domainreport "github.com/yourorg/ride-admin-service/internal/domain/report"
)

type ReportHandler struct {
	svc *appreport.Service
	log *zap.Logger
}

func NewReportHandler(svc *appreport.Service, log *zap.Logger) *ReportHandler {
	return &ReportHandler{svc: svc, log: log}
}

func (h *ReportHandler) RegisterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/reports")
	g.GET("", h.List)
	g.POST("", h.Request)
	g.GET("/:id", h.Get)
	g.GET("/:id/download", h.Download)
}

type RequestReportBody struct {
	Type        string   `json:"type" binding:"required"`
	Format      string   `json:"format" binding:"required,oneof=pdf xlsx csv json"`
	Title       string   `json:"title" binding:"required"`
	From        string   `json:"from" binding:"required"`
	To          string   `json:"to" binding:"required"`
	Granularity string   `json:"granularity" binding:"required,oneof=hour day week month"`
	ZoneIDs     []string `json:"zone_ids"`
	PartnerIDs  []string `json:"partner_ids"`
	GroupBy     []string `json:"group_by"`
}

func (h *ReportHandler) List(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))

	filter := appreport.ListFilter{Page: page, Limit: limit}
	reqBy := getAdminID(c)
	filter.RequestedBy = &reqBy

	reports, total, err := h.svc.ListReports(c.Request.Context(), filter)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, reports, page, limit, total)
}

func (h *ReportHandler) Request(c *gin.Context) {
	var body RequestReportBody
	if !bindJSON(c, &body) {
		return
	}

	from, err := time.Parse(time.RFC3339, body.From)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "VALIDATION_ERROR", "message": "invalid from date"})
		return
	}
	to, err := time.Parse(time.RFC3339, body.To)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "VALIDATION_ERROR", "message": "invalid to date"})
		return
	}

	req, err := domainreport.NewReportRequest(
		domainreport.ReportType(body.Type),
		domainreport.ExportFormat(body.Format),
		body.Title,
		from, to,
		domainreport.Granularity(body.Granularity),
		getAdminID(c),
	)
	if err != nil {
		respondError(c, err)
		return
	}

	req.GroupBy = body.GroupBy
	for _, z := range body.ZoneIDs {
		if id, err := uuid.Parse(z); err == nil {
			req.ZoneIDs = append(req.ZoneIDs, id)
		}
	}
	for _, p := range body.PartnerIDs {
		if id, err := uuid.Parse(p); err == nil {
			req.PartnerIDs = append(req.PartnerIDs, id)
		}
	}

	if err := h.svc.RequestReport(c.Request.Context(), req); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"data": gin.H{
			"report_id": req.ID,
			"status":    "pending",
			"message":   "Report generation started. Poll GET /reports/:id for status.",
		},
	})
}

func (h *ReportHandler) Get(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	report, err := h.svc.GetReport(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, report)
}

func (h *ReportHandler) Download(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	report, err := h.svc.GetReport(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}

	if report.Status != domainreport.ReportReady {
		c.JSON(http.StatusConflict, gin.H{
			"code":    "PRECONDITION_FAILED",
			"message": "report not ready yet",
			"status":  report.Status,
		})
		return
	}
	// Redirect to presigned S3 URL
	c.Redirect(http.StatusTemporaryRedirect, report.OutputURL)
}
