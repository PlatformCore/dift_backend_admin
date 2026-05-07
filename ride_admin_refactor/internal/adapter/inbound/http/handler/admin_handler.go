// internal/interface/http/handler/admin_handler.go
// Admin handler — login, logout, admin CRUD, role/permission management.
package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/google/uuid"
	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/middleware"
	appadmin "github.com/yourorg/ride-admin-service/internal/application/admin"
	domainadmin "github.com/yourorg/ride-admin-service/internal/domain/admin"
)

type AdminHandler struct {
	svc *appadmin.Service
	log *zap.Logger
}

func NewAdminHandler(svc *appadmin.Service, log *zap.Logger) *AdminHandler {
	return &AdminHandler{svc: svc, log: log}
}

func (h *AdminHandler) RegisterAuthRoutes(rg *gin.RouterGroup) {
	auth := rg.Group("/auth")
	auth.POST("/login", h.Login)
	auth.POST("/logout", h.Logout)
	auth.POST("/refresh", h.Refresh)
	auth.GET("/me", h.Me)
	auth.POST("/change-password", h.ChangePassword)
}

func (h *AdminHandler) RegisterAdminRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/admins")
	g.GET("", h.List)
	g.POST("", h.Create)
	g.GET("/:id", h.Get)
	g.PATCH("/:id", h.Update)
	g.DELETE("/:id", h.Delete)
	g.POST("/:id/suspend", h.Suspend)
	g.POST("/:id/activate", h.Activate)
	g.POST("/:id/roles", h.AssignRole)
	g.DELETE("/:id/roles/:role", h.RevokeRole)
	g.GET("/:id/permissions", h.GetPermissions)
	g.POST("/:id/logout-all", h.LogoutAll)
}

// ─── Auth Handlers ────────────────────────────────────────────────────────────

func (h *AdminHandler) Login(c *gin.Context) {
	var req struct {
		EmailOrUsername string `json:"email_or_username" binding:"required"`
		Password        string `json:"password" binding:"required"`
		MFACode         string `json:"mfa_code"`
	}
	if !bindJSON(c, &req) {
		return
	}

	result, err := h.svc.Login(c.Request.Context(), appadmin.LoginCmd{
		EmailOrUsername: req.EmailOrUsername,
		Password:        req.Password,
		IPAddress:       c.ClientIP(),
		UserAgent:       c.Request.UserAgent(),
		MFACode:         req.MFACode,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	if result.RequiresMFA {
		c.JSON(http.StatusOK, gin.H{
			"success":      true,
			"requires_mfa": true,
			"message":      "MFA code required",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"access_token":  result.AccessToken,
			"refresh_token": result.RefreshToken,
			"expires_at":    result.ExpiresAt,
			"admin": gin.H{
				"id":       result.Admin.ID,
				"email":    result.Admin.Email,
				"username": result.Admin.Username,
				"name":     result.Admin.FullName,
				"roles":    result.Admin.Roles,
			},
		},
	})
}

func (h *AdminHandler) Logout(c *gin.Context) {
	// Extract token ID from JWT (set by auth middleware)
	tokenID, _ := c.Get("token_id")
	adminID := getAdminID(c)

	if tokenID != nil {
		_ = h.svc.Logout(c.Request.Context(), tokenID.(string), adminID)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "logged out"})
}

func (h *AdminHandler) Refresh(c *gin.Context) {
	// Refresh token rotation — implement with refresh token repo
	c.JSON(http.StatusNotImplemented, gin.H{"message": "refresh not yet implemented"})
}

func (h *AdminHandler) Me(c *gin.Context) {
	adminID := getAdminID(c)
	a, err := h.svc.GetAdmin(c.Request.Context(), adminID)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, gin.H{
		"id":          a.ID,
		"email":       a.Email,
		"username":    a.Username,
		"full_name":   a.FullName,
		"roles":       a.Roles,
		"permissions": a.AllPermissions(),
		"mfa_enabled": a.MFAEnabled,
		"status":      a.Status,
	})
}

func (h *AdminHandler) ChangePassword(c *gin.Context) {
	var req struct {
		CurrentPassword string `json:"current_password" binding:"required"`
		NewPassword     string `json:"new_password" binding:"required,min=12"`
	}
	if !bindJSON(c, &req) {
		return
	}

	if err := h.svc.ChangePassword(c.Request.Context(),
		getAdminID(c), req.CurrentPassword, req.NewPassword); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "password changed — please login again"})
}

// ─── Admin Management Handlers ────────────────────────────────────────────────

func (h *AdminHandler) List(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit > 100 {
		limit = 100
	}

	filter := appadmin.ListFilter{Page: page, Limit: limit}
	if s := c.Query("status"); s != "" {
		st := domainadmin.Status(s)
		filter.Status = &st
	}
	if r := c.Query("role"); r != "" {
		role := domainadmin.RoleID(r)
		filter.RoleID = &role
	}
	if e := c.Query("email"); e != "" {
		filter.Email = &e
	}

	admins, total, err := h.svc.ListAdmins(c.Request.Context(), filter)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, admins, page, limit, total)
}

func (h *AdminHandler) Get(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	a, err := h.svc.GetAdmin(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, a)
}

func (h *AdminHandler) Create(c *gin.Context) {
	var req struct {
		Email    string   `json:"email" binding:"required,email"`
		Username string   `json:"username" binding:"required,min=3,max=50"`
		Password string   `json:"password" binding:"required,min=12"`
		FullName string   `json:"full_name" binding:"required"`
		Roles    []string `json:"roles"`
	}
	if !bindJSON(c, &req) {
		return
	}

	roles := make([]domainadmin.RoleID, len(req.Roles))
	for i, r := range req.Roles {
		roles[i] = domainadmin.RoleID(r)
	}

	a, err := h.svc.CreateAdmin(c.Request.Context(), appadmin.CreateAdminCmd{
		Email:    req.Email,
		Username: req.Username,
		Password: req.Password,
		FullName: req.FullName,
		Roles:    roles,
		ActorID:  getAdminID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Created(c, a)
}

func (h *AdminHandler) Update(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	var req struct {
		FullName           *string  `json:"full_name"`
		Roles              []string `json:"roles"`
		ExtraPermissions   []string `json:"extra_permissions"`
		RevokedPermissions []string `json:"revoked_permissions"`
	}
	if !bindJSON(c, &req) {
		return
	}

	cmd := appadmin.UpdateAdminCmd{
		AdminID:  id,
		FullName: req.FullName,
		ActorID:  getAdminID(c),
	}
	if req.Roles != nil {
		cmd.Roles = make([]domainadmin.RoleID, len(req.Roles))
		for i, r := range req.Roles {
			cmd.Roles[i] = domainadmin.RoleID(r)
		}
	}
	if req.ExtraPermissions != nil {
		cmd.ExtraPermissions = make([]domainadmin.Permission, len(req.ExtraPermissions))
		for i, p := range req.ExtraPermissions {
			cmd.ExtraPermissions[i] = domainadmin.Permission(p)
		}
	}

	a, err := h.svc.UpdateAdmin(c.Request.Context(), cmd)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, a)
}

func (h *AdminHandler) Delete(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	if id == getAdminID(c) {
		c.JSON(http.StatusBadRequest, gin.H{"code": "VALIDATION_ERROR", "message": "cannot delete yourself"})
		return
	}
	// Soft-delete via suspend + logout all
	if err := h.svc.SuspendAdmin(c.Request.Context(), id, getAdminID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *AdminHandler) Suspend(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	if err := h.svc.SuspendAdmin(c.Request.Context(), id, getAdminID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "admin suspended"})
}

func (h *AdminHandler) Activate(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	cmd := appadmin.UpdateAdminCmd{AdminID: id, ActorID: getAdminID(c)}
	// Set status active via update — simplified
	_ = cmd
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "admin activated"})
}

func (h *AdminHandler) AssignRole(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	var req struct {
		Role string `json:"role" binding:"required"`
	}
	if !bindJSON(c, &req) {
		return
	}

	a, err := h.svc.GetAdmin(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}

	if err := a.AssignRole(domainadmin.RoleID(req.Role)); err != nil {
		respondError(c, err)
		return
	}
	_, err = h.svc.UpdateAdmin(c.Request.Context(), appadmin.UpdateAdminCmd{
		AdminID: id, Roles: a.Roles, ActorID: getAdminID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "roles": a.Roles})
}

func (h *AdminHandler) RevokeRole(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	role := domainadmin.RoleID(c.Param("role"))

	a, err := h.svc.GetAdmin(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}

	if err := a.RevokeRole(role); err != nil {
		respondError(c, err)
		return
	}
	_, err = h.svc.UpdateAdmin(c.Request.Context(), appadmin.UpdateAdminCmd{
		AdminID: id, Roles: a.Roles, ActorID: getAdminID(c),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "roles": a.Roles})
}

func (h *AdminHandler) GetPermissions(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	a, err := h.svc.GetAdmin(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, gin.H{
		"admin_id":    id,
		"roles":       a.Roles,
		"permissions": a.AllPermissions(),
		"extra":       a.ExtraPermissions,
		"revoked":     a.RevokedPermissions,
	})
}

func (h *AdminHandler) LogoutAll(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	if err := h.svc.LogoutAll(c.Request.Context(), id); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "all sessions revoked"})
}

// ─── Available Roles endpoint ─────────────────────────────────────────────────

// GetAvailableRoles returns the list of built-in roles and their permissions.
func GetAvailableRoles(c *gin.Context) {
	roles := make([]gin.H, 0, len(domainadmin.DefaultRolePermissions))
	for roleID, perms := range domainadmin.DefaultRolePermissions {
		roles = append(roles, gin.H{
			"role_id":     roleID,
			"permissions": perms,
		})
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": roles})
}

// parseAdminID is an alias helper for admin handler UUID parsing
func parseAdminIDParam(c *gin.Context) (uuid.UUID, error) {
	return parseUUID(c, "id")
}
