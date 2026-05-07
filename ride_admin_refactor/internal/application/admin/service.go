// internal/application/admin/service.go
// Admin service — authentication, admin user management, session lifecycle, MFA.
package admin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"

	domainadmin "github.com/yourorg/ride-admin-service/internal/domain/admin"
	"github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Ports ────────────────────────────────────────────────────────────────────

type Repository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*domainadmin.Admin, error)
	FindByEmail(ctx context.Context, email string) (*domainadmin.Admin, error)
	FindByUsername(ctx context.Context, username string) (*domainadmin.Admin, error)
	List(ctx context.Context, filter ListFilter) ([]*domainadmin.Admin, int, error)
	Save(ctx context.Context, a *domainadmin.Admin) error
	Delete(ctx context.Context, id uuid.UUID) error
}

type SessionRepository interface {
	Save(ctx context.Context, s *domainadmin.Session) error
	FindByTokenID(ctx context.Context, tokenID string) (*domainadmin.Session, error)
	RevokeAll(ctx context.Context, adminID uuid.UUID) error
	DeleteExpired(ctx context.Context) error
}

type CacheStore interface {
	CacheAdmin(ctx context.Context, adminID string, data any) error
	GetCachedAdmin(ctx context.Context, adminID string, dest any) error
	InvalidateAdmin(ctx context.Context, adminID string) error
	SetSession(ctx context.Context, tokenID string, payload any, ttl time.Duration) error
	DeleteSession(ctx context.Context, tokenID string) error
}

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

// ─── Commands / DTOs ──────────────────────────────────────────────────────────

type CreateAdminCmd struct {
	Email    string
	Username string
	Password string
	FullName string
	Roles    []domainadmin.RoleID
	ActorID  uuid.UUID
}

type UpdateAdminCmd struct {
	AdminID            uuid.UUID
	FullName           *string
	Roles              []domainadmin.RoleID
	ExtraPermissions   []domainadmin.Permission
	RevokedPermissions []domainadmin.Permission
	ActorID            uuid.UUID
}

type LoginCmd struct {
	EmailOrUsername string
	Password        string
	IPAddress       string
	UserAgent       string
	MFACode         string
}

type LoginResult struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
	Admin        *domainadmin.Admin
	RequiresMFA  bool
}

type ListFilter struct {
	Status      *domainadmin.Status
	RoleID      *domainadmin.RoleID
	Email       *string
	Page, Limit int
}

// ─── JWT Claims ───────────────────────────────────────────────────────────────

type AdminClaims struct {
	AdminID string               `json:"aid"`
	Email   string               `json:"email"`
	Roles   []domainadmin.RoleID `json:"roles"`
	MFADone bool                 `json:"mfa"`
	jwt.RegisteredClaims
}

// ─── Service ──────────────────────────────────────────────────────────────────

type Service struct {
	repo        Repository
	sessionRepo SessionRepository
	cache       CacheStore
	publisher   EventPublisher
	jwtSecret   []byte
	jwtIssuer   string
	jwtExpiry   time.Duration
	log         *zap.Logger
}

func NewService(
	repo Repository,
	sessionRepo SessionRepository,
	cache CacheStore,
	publisher EventPublisher,
	jwtSecret []byte,
	jwtIssuer string,
	jwtExpiry time.Duration,
	log *zap.Logger,
) *Service {
	return &Service{
		repo: repo, sessionRepo: sessionRepo,
		cache: cache, publisher: publisher,
		jwtSecret: jwtSecret, jwtIssuer: jwtIssuer, jwtExpiry: jwtExpiry,
		log: log,
	}
}

// Login authenticates an admin and issues a JWT.
func (s *Service) Login(ctx context.Context, cmd LoginCmd) (*LoginResult, error) {
	// Find admin by email or username
	var admin *domainadmin.Admin
	var err error

	admin, err = s.repo.FindByEmail(ctx, cmd.EmailOrUsername)
	if err != nil {
		admin, err = s.repo.FindByUsername(ctx, cmd.EmailOrUsername)
		if err != nil {
			return nil, errors.New(errors.ErrUnauthenticated, "invalid credentials")
		}
	}

	if admin.Status != domainadmin.StatusActive {
		return nil, errors.New(errors.ErrUnauthenticated,
			fmt.Sprintf("account is %s", admin.Status))
	}

	// Verify password
	if err := bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(cmd.Password)); err != nil {
		s.log.Warn("login failed — bad password", zap.String("email", cmd.EmailOrUsername))
		return nil, errors.New(errors.ErrUnauthenticated, "invalid credentials")
	}

	// MFA check
	mfaDone := false
	if admin.MFAEnabled {
		if cmd.MFACode == "" {
			// Signal that MFA is required — client should prompt
			return &LoginResult{RequiresMFA: true, Admin: admin}, nil
		}
		// Verify TOTP code (integrate with totp library in production)
		if !verifyTOTP(admin.MFASecret, cmd.MFACode) {
			return nil, errors.New(errors.ErrUnauthenticated, "invalid MFA code")
		}
		mfaDone = true
	}

	// Issue JWT
	tokenID := uuid.New().String()
	now := time.Now().UTC()
	expiresAt := now.Add(s.jwtExpiry)

	claims := AdminClaims{
		AdminID: admin.ID.String(),
		Email:   admin.Email,
		Roles:   admin.Roles,
		MFADone: mfaDone,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.jwtIssuer,
			Subject:   admin.ID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			ID:        tokenID,
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	accessToken, err := token.SignedString(s.jwtSecret)
	if err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "failed to sign token", err)
	}

	// Persist session
	session := domainadmin.NewSession(admin.ID, tokenID, cmd.IPAddress, cmd.UserAgent, s.jwtExpiry)
	session.MFAVerified = mfaDone
	if err := s.sessionRepo.Save(ctx, session); err != nil {
		s.log.Error("failed to save session", zap.Error(err))
	}

	// Cache session for fast lookup
	_ = s.cache.SetSession(ctx, tokenID, map[string]any{
		"admin_id": admin.ID, "roles": admin.Roles, "mfa_done": mfaDone,
	}, s.jwtExpiry)

	admin.RecordLogin()
	_ = s.repo.Save(ctx, admin)

	// Issue refresh token (long-lived, stored separately)
	refreshToken := generateSecureToken()

	s.log.Info("admin login successful",
		zap.String("admin_id", admin.ID.String()),
		zap.String("email", admin.Email),
		zap.String("ip", cmd.IPAddress),
	)

	return &LoginResult{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresAt:    expiresAt,
		Admin:        admin,
	}, nil
}

// Logout revokes the admin's session.
func (s *Service) Logout(ctx context.Context, tokenID string, adminID uuid.UUID) error {
	session, err := s.sessionRepo.FindByTokenID(ctx, tokenID)
	if err == nil && session != nil {
		session.Revoke("user logout")
		_ = s.sessionRepo.Save(ctx, session)
	}
	_ = s.cache.DeleteSession(ctx, tokenID)
	s.log.Info("admin logout", zap.String("admin_id", adminID.String()))
	return nil
}

// LogoutAll revokes all active sessions for an admin (e.g., after password change).
func (s *Service) LogoutAll(ctx context.Context, adminID uuid.UUID) error {
	if err := s.sessionRepo.RevokeAll(ctx, adminID); err != nil {
		return errors.Wrap(errors.ErrInternal, "revoke all sessions", err)
	}
	_ = s.cache.InvalidateAdmin(ctx, adminID.String())
	return nil
}

// CreateAdmin creates a new admin user.
func (s *Service) CreateAdmin(ctx context.Context, cmd CreateAdminCmd) (*domainadmin.Admin, error) {
	// Uniqueness checks
	if existing, _ := s.repo.FindByEmail(ctx, cmd.Email); existing != nil {
		return nil, errors.New(errors.ErrAlreadyExists, "email already in use")
	}
	if existing, _ := s.repo.FindByUsername(ctx, cmd.Username); existing != nil {
		return nil, errors.New(errors.ErrAlreadyExists, "username already taken")
	}

	// Hash password
	hash, err := bcrypt.GenerateFromPassword([]byte(cmd.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "hash password", err)
	}

	now := time.Now().UTC()
	a := &domainadmin.Admin{
		ID:           uuid.New(),
		Email:        cmd.Email,
		Username:     cmd.Username,
		PasswordHash: string(hash),
		FullName:     cmd.FullName,
		Roles:        cmd.Roles,
		Status:       domainadmin.StatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
		CreatedBy:    cmd.ActorID,
	}

	if len(a.Roles) == 0 {
		a.Roles = []domainadmin.RoleID{domainadmin.RoleReadOnly}
	}

	if err := s.repo.Save(ctx, a); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "save admin", err)
	}

	s.log.Info("admin created",
		zap.String("admin_id", a.ID.String()),
		zap.String("email", a.Email),
		zap.Any("roles", a.Roles),
	)
	return a, nil
}

// UpdateAdmin modifies admin roles and permissions.
func (s *Service) UpdateAdmin(ctx context.Context, cmd UpdateAdminCmd) (*domainadmin.Admin, error) {
	a, err := s.repo.FindByID(ctx, cmd.AdminID)
	if err != nil {
		return nil, err
	}

	if cmd.FullName != nil {
		a.FullName = *cmd.FullName
	}
	if cmd.Roles != nil {
		a.Roles = cmd.Roles
	}
	if cmd.ExtraPermissions != nil {
		a.ExtraPermissions = cmd.ExtraPermissions
	}
	if cmd.RevokedPermissions != nil {
		a.RevokedPermissions = cmd.RevokedPermissions
	}
	a.UpdatedAt = time.Now().UTC()

	if err := s.repo.Save(ctx, a); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "save admin", err)
	}

	// Invalidate cache so RBAC middleware picks up new roles
	_ = s.cache.InvalidateAdmin(ctx, cmd.AdminID.String())
	return a, nil
}

// SuspendAdmin suspends an admin account.
func (s *Service) SuspendAdmin(ctx context.Context, adminID, actorID uuid.UUID) error {
	a, err := s.repo.FindByID(ctx, adminID)
	if err != nil {
		return err
	}

	if adminID == actorID {
		return errors.New(errors.ErrValidation, "cannot suspend yourself")
	}

	if err := a.Suspend(); err != nil {
		return err
	}
	if err := s.repo.Save(ctx, a); err != nil {
		return errors.Wrap(errors.ErrInternal, "save admin", err)
	}

	// Force logout all sessions
	_ = s.LogoutAll(ctx, adminID)
	return nil
}

// ChangePassword changes admin password and revokes all sessions.
func (s *Service) ChangePassword(ctx context.Context, adminID uuid.UUID, oldPwd, newPwd string) error {
	a, err := s.repo.FindByID(ctx, adminID)
	if err != nil {
		return err
	}

	if err := bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte(oldPwd)); err != nil {
		return errors.New(errors.ErrUnauthenticated, "incorrect current password")
	}

	if len(newPwd) < 12 {
		return errors.ValidationError("password", "must be at least 12 characters")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(newPwd), bcrypt.DefaultCost)
	if err != nil {
		return errors.Wrap(errors.ErrInternal, "hash password", err)
	}
	a.PasswordHash = string(hash)
	a.UpdatedAt = time.Now().UTC()

	if err := s.repo.Save(ctx, a); err != nil {
		return errors.Wrap(errors.ErrInternal, "save admin", err)
	}

	// Revoke all sessions after password change
	return s.LogoutAll(ctx, adminID)
}

// GetAdmin returns an admin by ID, using cache-first strategy.
func (s *Service) GetAdmin(ctx context.Context, id uuid.UUID) (*domainadmin.Admin, error) {
	var cached domainadmin.Admin
	if err := s.cache.GetCachedAdmin(ctx, id.String(), &cached); err == nil {
		return &cached, nil
	}

	a, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}

	_ = s.cache.CacheAdmin(ctx, id.String(), a)
	return a, nil
}

// ListAdmins returns a paginated admin list.
func (s *Service) ListAdmins(ctx context.Context, filter ListFilter) ([]*domainadmin.Admin, int, error) {
	return s.repo.List(ctx, filter)
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func generateSecureToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.URLEncoding.EncodeToString(b)
}

// verifyTOTP validates a TOTP code against a secret.
// In production use: github.com/pquerna/otp/totp
func verifyTOTP(secret, code string) bool {
	// Stub — replace with real TOTP verification:
	// return totp.Validate(code, secret)
	return code == "000000" // dev stub only
}
