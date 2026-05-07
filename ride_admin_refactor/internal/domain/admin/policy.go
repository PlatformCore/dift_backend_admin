// internal/domain/admin/policy.go
// Policy engine — contextual permission evaluation, IP allowlisting, session management.
package admin

import (
	"fmt"
	"net"
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Session ──────────────────────────────────────────────────────────────────

// Session represents an authenticated admin session.
type Session struct {
	ID            uuid.UUID
	AdminID       uuid.UUID
	TokenID       string // JWT jti claim — used for revocation
	IPAddress     string
	UserAgent     string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	LastSeenAt    time.Time
	MFAVerified   bool
	Revoked       bool
	RevokedAt     *time.Time
	RevokedReason string
}

func NewSession(adminID uuid.UUID, tokenID, ip, ua string, expiry time.Duration) *Session {
	now := time.Now().UTC()
	return &Session{
		ID:         uuid.New(),
		AdminID:    adminID,
		TokenID:    tokenID,
		IPAddress:  ip,
		UserAgent:  ua,
		CreatedAt:  now,
		ExpiresAt:  now.Add(expiry),
		LastSeenAt: now,
	}
}

func (s *Session) IsValid() bool {
	return !s.Revoked && time.Now().UTC().Before(s.ExpiresAt)
}

func (s *Session) Revoke(reason string) {
	now := time.Now().UTC()
	s.Revoked = true
	s.RevokedAt = &now
	s.RevokedReason = reason
}

func (s *Session) Touch() {
	s.LastSeenAt = time.Now().UTC()
}

// ─── IP Allowlist ─────────────────────────────────────────────────────────────

// IPPolicy defines allowed CIDR ranges for admin access.
type IPPolicy struct {
	AllowedCIDRs []string
	parsed       []*net.IPNet
}

func NewIPPolicy(cidrs []string) (*IPPolicy, error) {
	p := &IPPolicy{AllowedCIDRs: cidrs}
	for _, cidr := range cidrs {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("invalid CIDR %q: %w", cidr, err)
		}
		p.parsed = append(p.parsed, network)
	}
	return p, nil
}

// Allows returns true if the IP is within any allowed CIDR.
// If no CIDRs are configured, all IPs are allowed.
func (p *IPPolicy) Allows(rawIP string) bool {
	if len(p.parsed) == 0 {
		return true
	}
	ip := net.ParseIP(rawIP)
	if ip == nil {
		return false
	}
	for _, network := range p.parsed {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// ─── Access Policy ────────────────────────────────────────────────────────────

// AccessContext carries runtime context for a policy decision.
type AccessContext struct {
	Admin     *Admin
	IPAddress string
	UserAgent string
	MFADone   bool
	Resource  string
	Action    string
}

// PolicyDecision is the result of a policy evaluation.
type PolicyDecision struct {
	Allowed bool
	Reason  string
}

// Allowed is a shortcut constructor.
func Allowed() PolicyDecision { return PolicyDecision{Allowed: true} }

// Denied constructs a denial decision.
func Denied(reason string) PolicyDecision { return PolicyDecision{Allowed: false, Reason: reason} }

// PolicyEngine evaluates access decisions combining RBAC + IP + MFA.
type PolicyEngine struct {
	ipPolicy    *IPPolicy
	mfaRequired bool
}

func NewPolicyEngine(ipPolicy *IPPolicy, mfaRequired bool) *PolicyEngine {
	return &PolicyEngine{ipPolicy: ipPolicy, mfaRequired: mfaRequired}
}

// Evaluate runs all policy checks for an access context.
func (pe *PolicyEngine) Evaluate(ctx AccessContext) PolicyDecision {
	// 1. Admin must be active
	if ctx.Admin == nil {
		return Denied("admin not found")
	}
	if ctx.Admin.Status != StatusActive {
		return Denied(fmt.Sprintf("admin account is %s", ctx.Admin.Status))
	}

	// 2. IP allowlist check
	if pe.ipPolicy != nil && !pe.ipPolicy.Allows(ctx.IPAddress) {
		return Denied(fmt.Sprintf("IP %s not in allowlist", ctx.IPAddress))
	}

	// 3. MFA check for sensitive operations
	if pe.mfaRequired && ctx.Admin.MFAEnabled && !ctx.MFADone {
		sensitivePerms := []Permission{
			PermMemberDelete, PermCouponCreate, PermPricingUpdate,
			PermMemberGrant, PermSuperAdmin,
		}
		for _, sp := range sensitivePerms {
			if Permission(ctx.Action) == sp {
				return Denied("MFA verification required for this action")
			}
		}
	}

	// 4. RBAC permission check
	perm := Permission(ctx.Resource + ":" + ctx.Action)
	if !ctx.Admin.Can(perm) {
		return Denied(fmt.Sprintf("missing permission: %s", perm))
	}

	return Allowed()
}

// ─── Admin Aggregate Extensions ───────────────────────────────────────────────

// PasswordResetRequest is a domain-level value object for password resets.
type PasswordResetRequest struct {
	Token     string
	AdminID   uuid.UUID
	ExpiresAt time.Time
	Used      bool
}

func NewPasswordResetRequest(adminID uuid.UUID) *PasswordResetRequest {
	return &PasswordResetRequest{
		Token:     uuid.New().String(),
		AdminID:   adminID,
		ExpiresAt: time.Now().UTC().Add(30 * time.Minute),
		Used:      false,
	}
}

func (r *PasswordResetRequest) IsValid() bool {
	return !r.Used && time.Now().UTC().Before(r.ExpiresAt)
}

func (r *PasswordResetRequest) Consume() error {
	if !r.IsValid() {
		return apperrors.New(apperrors.ErrPreconditionFailed, "password reset token expired or already used")
	}
	r.Used = true
	return nil
}

// ─── Audit Context Value Object ───────────────────────────────────────────────

// AuditContext carries actor information for audit trail.
type AuditContext struct {
	ActorID       uuid.UUID
	ActorEmail    string
	IPAddress     string
	UserAgent     string
	CorrelationID string
	SessionID     string
}

// MFAMethod defines available 2FA methods.
type MFAMethod string

const (
	MFAMethodTOTP   MFAMethod = "totp" // Google Authenticator etc.
	MFAMethodSMS    MFAMethod = "sms"
	MFAMethodEmail  MFAMethod = "email"
	MFAMethodBackup MFAMethod = "backup_code"
)
