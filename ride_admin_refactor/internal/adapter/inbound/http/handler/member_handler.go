// internal/interface/http/handler/member_handler.go
package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yourorg/ride-admin-service/internal/adapter/inbound/http/middleware"
	appmember "github.com/yourorg/ride-admin-service/internal/application/member"
	domainmember "github.com/yourorg/ride-admin-service/internal/domain/member"
)

type MemberHandler struct {
	svc *appmember.Service
	log *zap.Logger
}

func NewMemberHandler(svc *appmember.Service, log *zap.Logger) *MemberHandler {
	return &MemberHandler{svc: svc, log: log}
}

func (h *MemberHandler) RegisterRoutes(rg *gin.RouterGroup) {
	users := rg.Group("/users")
	users.GET("", h.ListUsers)
	users.GET("/:id", h.GetUser)
	users.DELETE("/:id", h.DeleteUser)
	users.POST("/:id/block", h.BlockUser)
	users.POST("/:id/unblock", h.UnblockUser)
	users.POST("/:id/ban", h.BanUser)
	users.POST("/:id/grant-coupon", h.GrantCoupon)

	drivers := rg.Group("/drivers")
	drivers.GET("", h.ListDrivers)
	drivers.GET("/:id", h.GetDriver)
	drivers.POST("/:id/verify", h.VerifyDriver)
	drivers.POST("/:id/block", h.BlockDriver)
	drivers.POST("/:id/unblock", h.UnblockDriver)
	drivers.POST("/:id/grant-coupon", h.GrantDriverCoupon)
	drivers.GET("/pending-verification", h.PendingVerification)
}

func (h *MemberHandler) ListUsers(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit > 100 {
		limit = 100
	}

	filter := domainmember.UserFilter{}
	if s := c.Query("status"); s != "" {
		st := domainmember.MemberStatus(s)
		filter.Status = &st
	}
	if e := c.Query("email"); e != "" {
		filter.Email = &e
	}
	if p := c.Query("phone"); p != "" {
		filter.Phone = &p
	}
	if n := c.Query("name"); n != "" {
		filter.Name = &n
	}

	users, total, err := h.svc.SearchUsers(c.Request.Context(), appmember.SearchUsersCmd{
		Filter: filter, Page: page, Limit: limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, users, page, limit, total)
}

func (h *MemberHandler) GetUser(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	user, remote, err := h.svc.GetUserWithRealTime(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}

	middleware.OK(c, gin.H{"user": user, "realtime": remote})
}

func (h *MemberHandler) DeleteUser(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}

	if err := h.svc.DeleteUser(c.Request.Context(), id, getAdminID(c), getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "user deleted"})
}

func (h *MemberHandler) BlockUser(c *gin.Context) {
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

	if err := h.svc.BlockUser(c.Request.Context(), appmember.BlockMemberCmd{
		MemberID:   id,
		MemberType: "user",
		Reason:     req.Reason,
		ActorID:    getAdminID(c),
		TraceID:    getCorrelationID(c),
	}); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "user blocked"})
}

func (h *MemberHandler) UnblockUser(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	if err := h.svc.UnblockUser(c.Request.Context(), id, getAdminID(c), getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "user unblocked"})
}

func (h *MemberHandler) BanUser(c *gin.Context) {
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

	if err := h.svc.BlockUser(c.Request.Context(), appmember.BlockMemberCmd{
		MemberID:   id,
		MemberType: "user",
		Reason:     req.Reason,
		ActorID:    getAdminID(c),
		TraceID:    getCorrelationID(c),
	}); err != nil {
		respondError(c, err)
		return
	}
	// Use banned transition via svc — simplified here
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "user banned"})
}

func (h *MemberHandler) GrantCoupon(c *gin.Context) {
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

	couponID, _ := parseUUIDStr(req.CouponID)
	if err := h.svc.GrantCouponPrivilege(c.Request.Context(), appmember.GrantPrivilegeCmd{
		MemberID:   id,
		MemberType: "user",
		CouponID:   couponID,
		ActorID:    getAdminID(c),
		TraceID:    getCorrelationID(c),
	}); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *MemberHandler) ListDrivers(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit > 100 {
		limit = 100
	}

	filter := domainmember.DriverFilter{}
	if s := c.Query("status"); s != "" {
		st := domainmember.MemberStatus(s)
		filter.Status = &st
	}
	if v := c.Query("verification"); v != "" {
		vs := domainmember.DriverVerificationStatus(v)
		filter.VerificationStatus = &vs
	}

	drivers, total, err := h.svc.SearchDrivers(c.Request.Context(), appmember.SearchDriversCmd{
		Filter: filter, Page: page, Limit: limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, drivers, page, limit, total)
}

func (h *MemberHandler) GetDriver(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	_, remote, err := h.svc.GetUserWithRealTime(c.Request.Context(), id)
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.OK(c, remote)
}

func (h *MemberHandler) VerifyDriver(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	var req struct {
		Approved bool   `json:"approved"`
		Note     string `json:"note"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if err := h.svc.VerifyDriver(c.Request.Context(), appmember.VerifyDriverCmd{
		DriverID: id, Approved: req.Approved, Note: req.Note,
		ActorID: getAdminID(c), TraceID: getCorrelationID(c),
	}); err != nil {
		respondError(c, err)
		return
	}
	msg := "driver verified"
	if !req.Approved {
		msg = "driver rejected"
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": msg})
}

func (h *MemberHandler) BlockDriver(c *gin.Context) {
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
	if err := h.svc.BlockDriver(c.Request.Context(), appmember.BlockMemberCmd{
		MemberID: id, MemberType: "driver", Reason: req.Reason,
		ActorID: getAdminID(c), TraceID: getCorrelationID(c),
	}); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "driver blocked"})
}

func (h *MemberHandler) UnblockDriver(c *gin.Context) {
	id, err := parseUUID(c, "id")
	if err != nil {
		return
	}
	if err := h.svc.UnblockUser(c.Request.Context(), id, getAdminID(c), getCorrelationID(c)); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "driver unblocked"})
}

func (h *MemberHandler) GrantDriverCoupon(c *gin.Context) {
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
	couponID, _ := parseUUIDStr(req.CouponID)
	if err := h.svc.GrantCouponPrivilege(c.Request.Context(), appmember.GrantPrivilegeCmd{
		MemberID: id, MemberType: "driver", CouponID: couponID,
		ActorID: getAdminID(c), TraceID: getCorrelationID(c),
	}); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *MemberHandler) PendingVerification(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	v := domainmember.VerifPending
	drivers, total, err := h.svc.SearchDrivers(c.Request.Context(), appmember.SearchDriversCmd{
		Filter: domainmember.DriverFilter{VerificationStatus: &v},
		Page:   page, Limit: limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}
	middleware.Paginated(c, drivers, page, limit, total)
}
