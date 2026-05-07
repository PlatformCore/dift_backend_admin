// internal/infrastructure/repository/admin_repo.go
// PostgreSQL implementation of admin and session repositories.
package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	appadmin "github.com/yourorg/ride-admin-service/internal/application/admin"
	domainadmin "github.com/yourorg/ride-admin-service/internal/domain/admin"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Admin Repository ─────────────────────────────────────────────────────────

type AdminRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewAdminRepo(db *pgxpool.Pool, log *zap.Logger) *AdminRepo {
	return &AdminRepo{db: db, log: log}
}

const adminSelectCols = `
	id, email, username, password_hash, full_name,
	roles, extra_permissions, revoked_permissions,
	status, mfa_enabled, mfa_secret,
	last_login_at, created_by, created_at, updated_at
`

func (r *AdminRepo) FindByID(ctx context.Context, id uuid.UUID) (*domainadmin.Admin, error) {
	row := r.db.QueryRow(ctx,
		`SELECT `+adminSelectCols+` FROM admins WHERE id = $1 AND status != 'deleted'`, id)
	a, err := scanAdmin(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("admin", id.String())
	}
	return a, err
}

func (r *AdminRepo) FindByEmail(ctx context.Context, email string) (*domainadmin.Admin, error) {
	row := r.db.QueryRow(ctx,
		`SELECT `+adminSelectCols+` FROM admins WHERE email = $1`, email)
	a, err := scanAdmin(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("admin", email)
	}
	return a, err
}

func (r *AdminRepo) FindByUsername(ctx context.Context, username string) (*domainadmin.Admin, error) {
	row := r.db.QueryRow(ctx,
		`SELECT `+adminSelectCols+` FROM admins WHERE username = $1`, username)
	a, err := scanAdmin(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("admin", username)
	}
	return a, err
}

func (r *AdminRepo) List(ctx context.Context, filter appadmin.ListFilter) ([]*domainadmin.Admin, int, error) {
	conds := []string{"status != 'deleted'"}
	args := []any{}
	i := 1

	add := func(cond string, val any) {
		conds = append(conds, fmt.Sprintf(cond, i))
		args = append(args, val)
		i++
	}

	if filter.Status != nil {
		add("status = $%d", string(*filter.Status))
	}
	if filter.Email != nil {
		add("email ILIKE $%d", "%"+*filter.Email+"%")
	}
	if filter.RoleID != nil {
		add("$%d = ANY(roles)", string(*filter.RoleID))
	}

	where := strings.Join(conds, " AND ")
	var total int
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*) FROM admins WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	page := filter.Page
	if page < 1 {
		page = 1
	}
	limit := filter.Limit
	if limit < 1 {
		limit = 20
	}
	offset := (page - 1) * limit
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, fmt.Sprintf(
		`SELECT `+adminSelectCols+` FROM admins WHERE %s ORDER BY created_at DESC LIMIT $%d OFFSET $%d`,
		where, i, i+1,
	), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var admins []*domainadmin.Admin
	for rows.Next() {
		a, err := scanAdmin(rows)
		if err != nil {
			return nil, 0, err
		}
		admins = append(admins, a)
	}
	return admins, total, rows.Err()
}

func (r *AdminRepo) Save(ctx context.Context, a *domainadmin.Admin) error {
	roles := make([]string, len(a.Roles))
	for i, role := range a.Roles {
		roles[i] = string(role)
	}
	extraPerms := make([]string, len(a.ExtraPermissions))
	for i, p := range a.ExtraPermissions {
		extraPerms[i] = string(p)
	}
	revokedPerms := make([]string, len(a.RevokedPermissions))
	for i, p := range a.RevokedPermissions {
		revokedPerms[i] = string(p)
	}

	_, err := r.db.Exec(ctx, `
		INSERT INTO admins (
			id, email, username, password_hash, full_name,
			roles, extra_permissions, revoked_permissions,
			status, mfa_enabled, mfa_secret,
			last_login_at, created_by, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (id) DO UPDATE SET
			email               = EXCLUDED.email,
			username            = EXCLUDED.username,
			password_hash       = EXCLUDED.password_hash,
			full_name           = EXCLUDED.full_name,
			roles               = EXCLUDED.roles,
			extra_permissions   = EXCLUDED.extra_permissions,
			revoked_permissions = EXCLUDED.revoked_permissions,
			status              = EXCLUDED.status,
			mfa_enabled         = EXCLUDED.mfa_enabled,
			mfa_secret          = EXCLUDED.mfa_secret,
			last_login_at       = EXCLUDED.last_login_at,
			updated_at          = EXCLUDED.updated_at
	`,
		a.ID, a.Email, a.Username, a.PasswordHash, a.FullName,
		roles, extraPerms, revokedPerms,
		string(a.Status), a.MFAEnabled, a.MFASecret,
		a.LastLoginAt, a.CreatedBy, a.CreatedAt, a.UpdatedAt,
	)
	if err != nil {
		r.log.Error("save admin failed", zap.String("id", a.ID.String()), zap.Error(err))
		return fmt.Errorf("save admin: %w", err)
	}
	return nil
}

func (r *AdminRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE admins SET status='deleted', updated_at=$2 WHERE id=$1`, id, time.Now().UTC())
	return err
}

func scanAdmin(row scannable) (*domainadmin.Admin, error) {
	a := &domainadmin.Admin{}
	var (
		status     string
		roles      []string
		extraPerms []string
		revoked    []string
		mfaSecret  *string
	)
	err := row.Scan(
		&a.ID, &a.Email, &a.Username, &a.PasswordHash, &a.FullName,
		&roles, &extraPerms, &revoked,
		&status, &a.MFAEnabled, &mfaSecret,
		&a.LastLoginAt, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	a.Status = domainadmin.Status(status)
	a.Roles = make([]domainadmin.RoleID, len(roles))
	for i, r := range roles {
		a.Roles[i] = domainadmin.RoleID(r)
	}
	a.ExtraPermissions = make([]domainadmin.Permission, len(extraPerms))
	for i, p := range extraPerms {
		a.ExtraPermissions[i] = domainadmin.Permission(p)
	}
	a.RevokedPermissions = make([]domainadmin.Permission, len(revoked))
	for i, p := range revoked {
		a.RevokedPermissions[i] = domainadmin.Permission(p)
	}
	if mfaSecret != nil {
		a.MFASecret = *mfaSecret
	}
	return a, nil
}

// ─── Session Repository ───────────────────────────────────────────────────────

type SessionRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewSessionRepo(db *pgxpool.Pool, log *zap.Logger) *SessionRepo {
	return &SessionRepo{db: db, log: log}
}

func (r *SessionRepo) Save(ctx context.Context, s *domainadmin.Session) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO admin_sessions (
			id, admin_id, token_id, ip_address, user_agent,
			created_at, expires_at, last_seen_at,
			mfa_verified, revoked, revoked_at, revoked_reason
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (token_id) DO UPDATE SET
			last_seen_at   = EXCLUDED.last_seen_at,
			revoked        = EXCLUDED.revoked,
			revoked_at     = EXCLUDED.revoked_at,
			revoked_reason = EXCLUDED.revoked_reason
	`,
		s.ID, s.AdminID, s.TokenID, s.IPAddress, s.UserAgent,
		s.CreatedAt, s.ExpiresAt, s.LastSeenAt,
		s.MFAVerified, s.Revoked, s.RevokedAt, s.RevokedReason,
	)
	return err
}

func (r *SessionRepo) FindByTokenID(ctx context.Context, tokenID string) (*domainadmin.Session, error) {
	row := r.db.QueryRow(ctx, `
		SELECT id, admin_id, token_id, ip_address, user_agent,
		       created_at, expires_at, last_seen_at,
		       mfa_verified, revoked, revoked_at, revoked_reason
		FROM admin_sessions WHERE token_id = $1
	`, tokenID)

	s := &domainadmin.Session{}
	err := row.Scan(
		&s.ID, &s.AdminID, &s.TokenID, &s.IPAddress, &s.UserAgent,
		&s.CreatedAt, &s.ExpiresAt, &s.LastSeenAt,
		&s.MFAVerified, &s.Revoked, &s.RevokedAt, &s.RevokedReason,
	)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (r *SessionRepo) RevokeAll(ctx context.Context, adminID uuid.UUID) error {
	now := time.Now().UTC()
	_, err := r.db.Exec(ctx, `
		UPDATE admin_sessions
		SET revoked=TRUE, revoked_at=$2, revoked_reason='all sessions revoked'
		WHERE admin_id=$1 AND revoked=FALSE
	`, adminID, now)
	return err
}

func (r *SessionRepo) DeleteExpired(ctx context.Context) error {
	_, err := r.db.Exec(ctx, `DELETE FROM admin_sessions WHERE expires_at < $1`, time.Now().UTC())
	return err
}
