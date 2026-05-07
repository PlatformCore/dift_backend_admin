// internal/domain/admin/entity.go
// Admin user aggregate with full RBAC model.
package admin

import (
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Permission Definitions ───────────────────────────────────────────────────
// Each permission is {resource}:{action}

type Permission string

const (
	// Coupon permissions
	PermCouponView   Permission = "coupon:view"
	PermCouponCreate Permission = "coupon:create"
	PermCouponUpdate Permission = "coupon:update"
	PermCouponDelete Permission = "coupon:delete"
	PermCouponGrant  Permission = "coupon:grant"

	// Promotion permissions
	PermPromoView   Permission = "promotion:view"
	PermPromoCreate Permission = "promotion:create"
	PermPromoUpdate Permission = "promotion:update"
	PermPromoDelete Permission = "promotion:delete"
	PermPromoBanner Permission = "promotion:banner"

	// Member permissions
	PermMemberView   Permission = "member:view"
	PermMemberCreate Permission = "member:create"
	PermMemberUpdate Permission = "member:update"
	PermMemberDelete Permission = "member:delete"
	PermMemberBlock  Permission = "member:block"
	PermMemberGrant  Permission = "member:grant_privilege"

	// Driver/Partner permissions
	PermDriverView    Permission = "driver:view"
	PermDriverVerify  Permission = "driver:verify"
	PermDriverSuspend Permission = "driver:suspend"

	// Partner/Store permissions
	PermPartnerView   Permission = "partner:view"
	PermPartnerCreate Permission = "partner:create"
	PermPartnerUpdate Permission = "partner:update"
	PermPartnerDelete Permission = "partner:delete"
	PermCatalogManage Permission = "catalog:manage"

	// Pricing permissions
	PermPricingView   Permission = "pricing:view"
	PermPricingUpdate Permission = "pricing:update"
	PermZoneManage    Permission = "zone:manage"

	// Report permissions
	PermReportView   Permission = "report:view"
	PermReportExport Permission = "report:export"
	PermReportCreate Permission = "report:create"

	// Notification permissions
	PermNotifSend Permission = "notification:send"

	// Support permissions
	PermSupportView   Permission = "support:view"
	PermSupportUpdate Permission = "support:update"

	// Super admin
	PermSuperAdmin Permission = "*:*"
)

// ─── Role Definitions ─────────────────────────────────────────────────────────

type RoleID string

const (
	RoleSuperAdmin      RoleID = "super_admin"
	RoleOperationsAdmin RoleID = "operations_admin"
	RoleFinanceAdmin    RoleID = "finance_admin"
	RoleMarketingAdmin  RoleID = "marketing_admin"
	RoleSupportAdmin    RoleID = "support_admin"
	RoleReadOnly        RoleID = "read_only"
)

// DefaultRolePermissions defines the built-in role permission sets.
var DefaultRolePermissions = map[RoleID][]Permission{
	RoleSuperAdmin: {PermSuperAdmin},
	RoleOperationsAdmin: {
		PermMemberView, PermMemberUpdate, PermMemberBlock,
		PermDriverView, PermDriverVerify, PermDriverSuspend,
		PermPartnerView, PermPartnerUpdate, PermCatalogManage,
		PermSupportView, PermSupportUpdate,
		PermReportView,
	},
	RoleFinanceAdmin: {
		PermReportView, PermReportExport, PermReportCreate,
		PermMemberView, PermPartnerView,
		PermPricingView, PermPricingUpdate,
	},
	RoleMarketingAdmin: {
		PermCouponView, PermCouponCreate, PermCouponUpdate, PermCouponDelete, PermCouponGrant,
		PermPromoView, PermPromoCreate, PermPromoUpdate, PermPromoDelete, PermPromoBanner,
		PermNotifSend,
		PermMemberView, PermReportView,
	},
	RoleSupportAdmin: {
		PermMemberView, PermMemberBlock,
		PermSupportView, PermSupportUpdate,
		PermCouponGrant,
		PermReportView,
	},
	RoleReadOnly: {
		PermMemberView, PermDriverView, PermPartnerView,
		PermCouponView, PermPromoView, PermPricingView, PermReportView,
	},
}

// ─── Admin Entity ─────────────────────────────────────────────────────────────

type Status string

const (
	StatusActive    Status = "active"
	StatusInactive  Status = "inactive"
	StatusSuspended Status = "suspended"
)

type Admin struct {
	ID           uuid.UUID
	Email        string
	Username     string
	PasswordHash string
	FullName     string
	Roles        []RoleID
	// Extra permissions on top of roles (additive)
	ExtraPermissions []Permission
	// Permissions revoked explicitly (deny list)
	RevokedPermissions []Permission
	Status             Status
	LastLoginAt        *time.Time
	MFAEnabled         bool
	MFASecret          string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	CreatedBy          uuid.UUID
}

// Can checks if the admin has a specific permission using the RBAC model.
// Resolution order: super admin → explicit deny → explicit grant → role grant
func (a *Admin) Can(perm Permission) bool {
	if a.Status != StatusActive {
		return false
	}

	// Super admin bypass
	for _, p := range a.ExtraPermissions {
		if p == PermSuperAdmin {
			return true
		}
	}
	for _, role := range a.Roles {
		for _, p := range DefaultRolePermissions[role] {
			if p == PermSuperAdmin {
				return true
			}
		}
	}

	// Explicit deny wins over everything
	for _, revoked := range a.RevokedPermissions {
		if revoked == perm {
			return false
		}
	}

	// Explicit extra permissions
	for _, p := range a.ExtraPermissions {
		if p == perm {
			return true
		}
	}

	// Role-based permissions
	for _, role := range a.Roles {
		for _, p := range DefaultRolePermissions[role] {
			if p == perm {
				return true
			}
		}
	}

	return false
}

// CanAll checks if admin has ALL listed permissions.
func (a *Admin) CanAll(perms ...Permission) bool {
	for _, p := range perms {
		if !a.Can(p) {
			return false
		}
	}
	return true
}

// AssignRole adds a role if not already assigned.
func (a *Admin) AssignRole(role RoleID) error {
	for _, r := range a.Roles {
		if r == role {
			return apperrors.New(apperrors.ErrAlreadyExists, "role already assigned")
		}
	}
	a.Roles = append(a.Roles, role)
	a.UpdatedAt = time.Now().UTC()
	return nil
}

// RevokeRole removes a role.
func (a *Admin) RevokeRole(role RoleID) error {
	for i, r := range a.Roles {
		if r == role {
			a.Roles = append(a.Roles[:i], a.Roles[i+1:]...)
			a.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return apperrors.NotFound("role", string(role))
}

// Suspend deactivates the admin.
func (a *Admin) Suspend() error {
	if a.Status == StatusSuspended {
		return apperrors.InvalidState(string(a.Status), string(StatusActive))
	}
	a.Status = StatusSuspended
	a.UpdatedAt = time.Now().UTC()
	return nil
}

// RecordLogin updates last login timestamp.
func (a *Admin) RecordLogin() {
	now := time.Now().UTC()
	a.LastLoginAt = &now
}

// AllPermissions returns the computed effective permission set.
func (a *Admin) AllPermissions() []Permission {
	set := make(map[Permission]bool)

	for _, role := range a.Roles {
		for _, p := range DefaultRolePermissions[role] {
			set[p] = true
		}
	}
	for _, p := range a.ExtraPermissions {
		set[p] = true
	}
	for _, p := range a.RevokedPermissions {
		delete(set, p)
	}

	result := make([]Permission, 0, len(set))
	for p := range set {
		result = append(result, p)
	}
	return result
}
