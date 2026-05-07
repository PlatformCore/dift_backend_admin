// internal/infrastructure/repository/member_repo.go
// PostgreSQL implementation of member User and Driver repositories.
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

	domainmember "github.com/yourorg/ride-admin-service/internal/domain/member"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── User Repository ──────────────────────────────────────────────────────────

type UserRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewUserRepo(db *pgxpool.Pool, log *zap.Logger) *UserRepo {
	return &UserRepo{db: db, log: log}
}

func (r *UserRepo) FindByID(id uuid.UUID) (*domainmember.User, error) {
	return r.findUserByID(context.Background(), id)
}

func (r *UserRepo) FindByEmail(email string) (*domainmember.User, error) {
	row := r.db.QueryRow(context.Background(),
		`SELECT `+userSelectCols+` FROM member_users WHERE email = $1 AND deleted_at IS NULL`, email)
	return scanUser(row)
}

func (r *UserRepo) FindByPhone(phone string) (*domainmember.User, error) {
	row := r.db.QueryRow(context.Background(),
		`SELECT `+userSelectCols+` FROM member_users WHERE phone = $1 AND deleted_at IS NULL`, phone)
	u, err := scanUser(row)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (r *UserRepo) Search(filter domainmember.UserFilter, page, limit int) ([]*domainmember.User, int, error) {
	ctx := context.Background()
	conds, args := buildUserFilter(filter)

	countQ := "SELECT COUNT(*) FROM member_users WHERE " + conds
	var total int
	if err := r.db.QueryRow(ctx, countQ, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count users: %w", err)
	}

	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	offset := (page - 1) * limit
	args = append(args, limit, offset)

	dataQ := fmt.Sprintf(
		`SELECT `+userSelectCols+` FROM member_users WHERE %s
		 ORDER BY created_at DESC LIMIT $%d OFFSET $%d`,
		conds, len(args)-1, len(args),
	)

	rows, err := r.db.Query(ctx, dataQ, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var users []*domainmember.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		users = append(users, u)
	}
	return users, total, rows.Err()
}

func (r *UserRepo) Save(u *domainmember.User) error {
	_, err := r.db.Exec(context.Background(), `
		INSERT INTO member_users (
			id, status, email, phone, full_name, country_code,
			total_trips, privileged_coupons,
			blocked_at, blocked_by, blocked_reason,
			deleted_at, last_active_at, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (id) DO UPDATE SET
			status             = EXCLUDED.status,
			email              = EXCLUDED.email,
			phone              = EXCLUDED.phone,
			full_name          = EXCLUDED.full_name,
			total_trips        = EXCLUDED.total_trips,
			privileged_coupons = EXCLUDED.privileged_coupons,
			blocked_at         = EXCLUDED.blocked_at,
			blocked_by         = EXCLUDED.blocked_by,
			blocked_reason     = EXCLUDED.blocked_reason,
			deleted_at         = EXCLUDED.deleted_at,
			last_active_at     = EXCLUDED.last_active_at,
			updated_at         = EXCLUDED.updated_at
	`,
		u.ID, string(u.Status), u.Email, u.Phone, u.FullName, u.CountryCode,
		u.TotalTrips, uuidSlice(u.PrivilegedCoupons),
		u.BlockedAt, u.BlockedBy, u.BlockedReason,
		u.DeletedAt, u.LastActiveAt, u.CreatedAt, u.UpdatedAt,
	)
	return err
}

func (r *UserRepo) Delete(id uuid.UUID) error {
	now := time.Now().UTC()
	_, err := r.db.Exec(context.Background(),
		`UPDATE member_users SET deleted_at=$2, status='deleted', updated_at=$2 WHERE id=$1`, id, now)
	return err
}

func (r *UserRepo) findUserByID(ctx context.Context, id uuid.UUID) (*domainmember.User, error) {
	row := r.db.QueryRow(ctx,
		`SELECT `+userSelectCols+` FROM member_users WHERE id = $1 AND deleted_at IS NULL`, id)
	u, err := scanUser(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("user", id.String())
	}
	return u, err
}

const userSelectCols = `
	id, status, email, phone, full_name, country_code,
	total_trips, privileged_coupons,
	blocked_at, blocked_by, blocked_reason,
	deleted_at, last_active_at, created_at, updated_at
`

func scanUser(row scannable) (*domainmember.User, error) {
	u := &domainmember.User{}
	var status string
	err := row.Scan(
		&u.ID, &status, &u.Email, &u.Phone, &u.FullName, &u.CountryCode,
		&u.TotalTrips, &u.PrivilegedCoupons,
		&u.BlockedAt, &u.BlockedBy, &u.BlockedReason,
		&u.DeletedAt, &u.LastActiveAt, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	u.Status = domainmember.MemberStatus(status)
	u.Type = domainmember.MemberTypeUser
	return u, nil
}

func buildUserFilter(f domainmember.UserFilter) (string, []any) {
	conds := []string{"deleted_at IS NULL"}
	args := []any{}
	i := 1

	add := func(cond string, val any) {
		conds = append(conds, fmt.Sprintf(cond, i))
		args = append(args, val)
		i++
	}

	if f.Status != nil {
		add("status = $%d", string(*f.Status))
	}
	if f.Email != nil {
		add("email ILIKE $%d", "%"+*f.Email+"%")
	}
	if f.Phone != nil {
		add("phone ILIKE $%d", "%"+*f.Phone+"%")
	}
	if f.Name != nil {
		add("full_name ILIKE $%d", "%"+*f.Name+"%")
	}
	if f.CountryCode != nil {
		add("country_code = $%d", *f.CountryCode)
	}
	if f.MinTrips != nil {
		add("total_trips >= $%d", *f.MinTrips)
	}
	if f.MaxTrips != nil {
		add("total_trips <= $%d", *f.MaxTrips)
	}
	if f.CreatedFrom != nil {
		add("created_at >= $%d", *f.CreatedFrom)
	}
	if f.CreatedTo != nil {
		add("created_at <= $%d", *f.CreatedTo)
	}

	return strings.Join(conds, " AND "), args
}

// ─── Driver Repository ────────────────────────────────────────────────────────

type DriverRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewDriverRepo(db *pgxpool.Pool, log *zap.Logger) *DriverRepo {
	return &DriverRepo{db: db, log: log}
}

func (r *DriverRepo) FindByID(id uuid.UUID) (*domainmember.Driver, error) {
	row := r.db.QueryRow(context.Background(),
		`SELECT `+driverSelectCols+` FROM member_drivers WHERE id = $1 AND deleted_at IS NULL`, id)
	d, err := scanDriver(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("driver", id.String())
	}
	return d, err
}

func (r *DriverRepo) FindByLicense(license string) (*domainmember.Driver, error) {
	row := r.db.QueryRow(context.Background(),
		`SELECT `+driverSelectCols+` FROM member_drivers WHERE license_number = $1 AND deleted_at IS NULL`, license)
	d, err := scanDriver(row)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return d, err
}

func (r *DriverRepo) Search(filter domainmember.DriverFilter, page, limit int) ([]*domainmember.Driver, int, error) {
	ctx := context.Background()
	conds, args := buildDriverFilter(filter)

	var total int
	if err := r.db.QueryRow(ctx,
		"SELECT COUNT(*) FROM member_drivers WHERE "+conds, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	offset := (page - 1) * limit
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, fmt.Sprintf(
		`SELECT `+driverSelectCols+` FROM member_drivers WHERE %s
		 ORDER BY created_at DESC LIMIT $%d OFFSET $%d`,
		conds, len(args)-1, len(args),
	), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var drivers []*domainmember.Driver
	for rows.Next() {
		d, err := scanDriver(rows)
		if err != nil {
			return nil, 0, err
		}
		drivers = append(drivers, d)
	}
	return drivers, total, rows.Err()
}

func (r *DriverRepo) FindPendingVerification(page, limit int) ([]*domainmember.Driver, int, error) {
	return r.Search(domainmember.DriverFilter{
		VerificationStatus: ptr(domainmember.VerifPending),
	}, page, limit)
}

func (r *DriverRepo) Save(d *domainmember.Driver) error {
	docsJSON, _ := jsonMarshal(d.Documents)
	_, err := r.db.Exec(context.Background(), `
		INSERT INTO member_drivers (
			id, status, email, phone, full_name,
			license_number, license_expiry, national_id,
			vehicle_type, vehicle_plate, primary_zone_id,
			verification_status, verification_note, verified_at, verified_by,
			total_trips, rating, acceptance_rate, cancellation_rate,
			privileged_coupons, documents,
			blocked_at, blocked_reason, deleted_at, created_at, updated_at
		) VALUES (
			$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,
			$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26
		)
		ON CONFLICT (id) DO UPDATE SET
			status              = EXCLUDED.status,
			email               = EXCLUDED.email,
			phone               = EXCLUDED.phone,
			full_name           = EXCLUDED.full_name,
			license_expiry      = EXCLUDED.license_expiry,
			vehicle_plate       = EXCLUDED.vehicle_plate,
			primary_zone_id     = EXCLUDED.primary_zone_id,
			verification_status = EXCLUDED.verification_status,
			verification_note   = EXCLUDED.verification_note,
			verified_at         = EXCLUDED.verified_at,
			verified_by         = EXCLUDED.verified_by,
			total_trips         = EXCLUDED.total_trips,
			rating              = EXCLUDED.rating,
			acceptance_rate     = EXCLUDED.acceptance_rate,
			cancellation_rate   = EXCLUDED.cancellation_rate,
			privileged_coupons  = EXCLUDED.privileged_coupons,
			documents           = EXCLUDED.documents,
			blocked_at          = EXCLUDED.blocked_at,
			blocked_reason      = EXCLUDED.blocked_reason,
			deleted_at          = EXCLUDED.deleted_at,
			updated_at          = EXCLUDED.updated_at
	`,
		d.ID, string(d.Status), d.Email, d.Phone, d.FullName,
		d.LicenseNumber, d.LicenseExpiry, d.NationalID,
		d.Vehicle.Type, d.Vehicle.PlateNumber, d.PrimaryZoneID,
		string(d.VerificationStatus), d.VerificationNote, d.VerifiedAt, d.VerifiedBy,
		d.TotalTripsCompleted, d.Rating, d.AcceptanceRate, d.CancellationRate,
		uuidSlice(d.PrivilegedCoupons), docsJSON,
		d.BlockedAt, d.BlockedReason, d.DeletedAt, d.CreatedAt, d.UpdatedAt,
	)
	return err
}

func (r *DriverRepo) Delete(id uuid.UUID) error {
	now := time.Now().UTC()
	_, err := r.db.Exec(context.Background(),
		`UPDATE member_drivers SET deleted_at=$2, status='deleted', updated_at=$2 WHERE id=$1`, id, now)
	return err
}

const driverSelectCols = `
	id, status, email, phone, full_name,
	license_number, license_expiry, national_id,
	vehicle_type, vehicle_plate, primary_zone_id,
	verification_status, verification_note, verified_at, verified_by,
	total_trips, rating, acceptance_rate, cancellation_rate,
	privileged_coupons, documents,
	blocked_at, blocked_reason, deleted_at, created_at, updated_at
`

func scanDriver(row scannable) (*domainmember.Driver, error) {
	d := &domainmember.Driver{}
	var (
		status      string
		verifStatus string
		docsJSON    []byte
	)
	err := row.Scan(
		&d.ID, &status, &d.Email, &d.Phone, &d.FullName,
		&d.LicenseNumber, &d.LicenseExpiry, &d.NationalID,
		&d.Vehicle.Type, &d.Vehicle.PlateNumber, &d.PrimaryZoneID,
		&verifStatus, &d.VerificationNote, &d.VerifiedAt, &d.VerifiedBy,
		&d.TotalTripsCompleted, &d.Rating, &d.AcceptanceRate, &d.CancellationRate,
		&d.PrivilegedCoupons, &docsJSON,
		&d.BlockedAt, &d.BlockedReason, &d.DeletedAt, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	d.Status = domainmember.MemberStatus(status)
	d.VerificationStatus = domainmember.DriverVerificationStatus(verifStatus)
	d.Type = domainmember.MemberTypeDriver
	if len(docsJSON) > 0 {
		jsonUnmarshal(docsJSON, &d.Documents)
	}
	return d, nil
}

func buildDriverFilter(f domainmember.DriverFilter) (string, []any) {
	conds := []string{"deleted_at IS NULL"}
	args := []any{}
	i := 1

	add := func(cond string, val any) {
		conds = append(conds, fmt.Sprintf(cond, i))
		args = append(args, val)
		i++
	}

	if f.Status != nil {
		add("status = $%d", string(*f.Status))
	}
	if f.VerificationStatus != nil {
		add("verification_status = $%d", string(*f.VerificationStatus))
	}
	if f.ZoneID != nil {
		add("primary_zone_id = $%d", *f.ZoneID)
	}
	if f.VehicleType != nil {
		add("vehicle_type = $%d", *f.VehicleType)
	}
	if f.Name != nil {
		add("full_name ILIKE $%d", "%"+*f.Name+"%")
	}
	if f.CreatedFrom != nil {
		add("created_at >= $%d", *f.CreatedFrom)
	}
	if f.CreatedTo != nil {
		add("created_at <= $%d", *f.CreatedTo)
	}

	return strings.Join(conds, " AND "), args
}

func ptr[T any](v T) *T { return &v }
