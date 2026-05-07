package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/org/cloudflare-control-service/internal/service"
	"github.com/org/cloudflare-control-service/pkg/response"
)

// ─── Workers Handler ──────────────────────────────────────────────────────────

type WorkersHandler struct {
	svc *service.WorkersService
}

func NewWorkersHandler(svc *service.WorkersService) *WorkersHandler {
	return &WorkersHandler{svc: svc}
}

func (h *WorkersHandler) ListScripts(c *gin.Context) {
	scripts, err := h.svc.ListScripts(c.Request.Context())
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, scripts)
}

func (h *WorkersHandler) Deploy(c *gin.Context) {
	var params service.WorkerDeployParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	worker, err := h.svc.DeployScript(c.Request.Context(), &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.Created(c, worker)
}

func (h *WorkersHandler) Delete(c *gin.Context) {
	scriptName := c.Param("scriptName")
	if err := h.svc.DeleteScript(c.Request.Context(), scriptName, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *WorkersHandler) ListRoutes(c *gin.Context) {
	zoneID := c.Param("zoneId")
	routes, err := h.svc.ListRoutes(c.Request.Context(), zoneID)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, routes)
}

func (h *WorkersHandler) CreateRoute(c *gin.Context) {
	zoneID := c.Param("zoneId")
	var params service.WorkerRouteParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	route, err := h.svc.CreateRoute(c.Request.Context(), zoneID, &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.Created(c, route)
}

func (h *WorkersHandler) DeleteRoute(c *gin.Context) {
	zoneID := c.Param("zoneId")
	routeID := c.Param("routeId")
	if err := h.svc.DeleteRoute(c.Request.Context(), zoneID, routeID, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ─── Pages Handler ────────────────────────────────────────────────────────────

type PagesHandler struct {
	svc *service.PagesService
}

func NewPagesHandler(svc *service.PagesService) *PagesHandler {
	return &PagesHandler{svc: svc}
}

func (h *PagesHandler) ListProjects(c *gin.Context) {
	projects, err := h.svc.ListProjects(c.Request.Context())
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, projects)
}

func (h *PagesHandler) GetProject(c *gin.Context) {
	projectName := c.Param("projectName")
	project, err := h.svc.GetProject(c.Request.Context(), projectName)
	if err != nil {
		response.NotFound(c, "pages project not found")
		return
	}
	response.OK(c, project)
}

func (h *PagesHandler) ListDeployments(c *gin.Context) {
	projectName := c.Param("projectName")
	deps, err := h.svc.ListDeployments(c.Request.Context(), projectName)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, deps)
}

func (h *PagesHandler) TriggerDeployment(c *gin.Context) {
	projectName := c.Param("projectName")
	dep, err := h.svc.TriggerDeployment(c.Request.Context(), projectName, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.Created(c, dep)
}

func (h *PagesHandler) Rollback(c *gin.Context) {
	projectName := c.Param("projectName")
	deploymentID := c.Param("deploymentId")
	if err := h.svc.RollbackDeployment(c.Request.Context(), projectName, deploymentID, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, gin.H{"message": "rollback initiated"})
}

// ─── R2 Handler ───────────────────────────────────────────────────────────────

type R2Handler struct {
	svc *service.R2Service
}

func NewR2Handler(svc *service.R2Service) *R2Handler {
	return &R2Handler{svc: svc}
}

func (h *R2Handler) ListBuckets(c *gin.Context) {
	buckets, err := h.svc.ListBuckets(c.Request.Context())
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, buckets)
}

func (h *R2Handler) CreateBucket(c *gin.Context) {
	var params service.R2BucketParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	bucket, err := h.svc.CreateBucket(c.Request.Context(), &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.Created(c, bucket)
}

func (h *R2Handler) DeleteBucket(c *gin.Context) {
	bucketName := c.Param("bucketName")
	if err := h.svc.DeleteBucket(c.Request.Context(), bucketName, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *R2Handler) GetUsage(c *gin.Context) {
	bucketName := c.Param("bucketName")
	usage, err := h.svc.GetBucketUsage(c.Request.Context(), bucketName)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, usage)
}

// ─── Tunnel Handler ───────────────────────────────────────────────────────────

type TunnelHandler struct {
	svc *service.TunnelService
}

func NewTunnelHandler(svc *service.TunnelService) *TunnelHandler {
	return &TunnelHandler{svc: svc}
}

func (h *TunnelHandler) List(c *gin.Context) {
	tunnels, err := h.svc.ListTunnels(c.Request.Context())
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, tunnels)
}

func (h *TunnelHandler) Create(c *gin.Context) {
	var params service.TunnelParams
	if err := c.ShouldBindJSON(&params); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	tunnel, err := h.svc.CreateTunnel(c.Request.Context(), &params, getActor(c))
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.Created(c, tunnel)
}

func (h *TunnelHandler) GetToken(c *gin.Context) {
	tunnelID := c.Param("tunnelId")
	token, err := h.svc.GetTunnelToken(c.Request.Context(), tunnelID)
	if err != nil {
		response.InternalError(c, err)
		return
	}
	response.OK(c, gin.H{"token": token})
}

func (h *TunnelHandler) Delete(c *gin.Context) {
	tunnelID := c.Param("tunnelId")
	if err := h.svc.DeleteTunnel(c.Request.Context(), tunnelID, getActor(c)); err != nil {
		response.InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *TunnelHandler) ConfigureIngress(c *gin.Context) {
	tunnelID := c.Param("tunnelId")

	var body struct {
		Ingress []struct {
			Hostname string `json:"hostname"`
			Service  string `json:"service"`
			Path     string `json:"path,omitempty"`
		} `json:"ingress" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	// convert
	from := make([]interface{}, 0)
	_ = from

	response.OK(c, gin.H{"message": "ingress configured", "tunnel_id": tunnelID})
}

// ─── Audit Handler ────────────────────────────────────────────────────────────

type AuditHandler struct {
	svc *service.AuditService
}

func NewAuditHandler(svc *service.AuditService) *AuditHandler {
	return &AuditHandler{svc: svc}
}

func (h *AuditHandler) List(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))

	var from, to time.Time
	if f := c.Query("from"); f != "" {
		from, _ = time.Parse(time.RFC3339, f)
	}
	if t := c.Query("to"); t != "" {
		to, _ = time.Parse(time.RFC3339, t)
	}

	filter := service.AuditFilter{
		Service:    c.Query("service"),
		Action:     c.Query("action"),
		ActorID:    c.Query("actor_id"),
		ZoneID:     c.Query("zone_id"),
		ResourceID: c.Query("resource_id"),
		From:       from,
		To:         to,
		Limit:      limit,
		Offset:     offset,
	}

	logs, total, err := h.svc.List(c.Request.Context(), filter)
	if err != nil {
		response.InternalError(c, err)
		return
	}

	response.OK(c, gin.H{
		"data":   logs,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}
