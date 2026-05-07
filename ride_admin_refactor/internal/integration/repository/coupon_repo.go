// internal/infrastructure/repository/coupon_repo.go
// PostgreSQL implementation of coupon.Repository using pgx v5.
package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	appcoupon "github.com/yourorg/ride-admin-service/internal/application/coupon"
	domaincoupon "github.com/yourorg/ride-admin-service/internal/domain/coupon"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

type CouponRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewCouponRepo(db *pgxpool.Pool, log *zap.Logger) *CouponRepo {
	return &CouponRepo{db: db, log: log}
}

// ─── Queries ──────────────────────────────────────────────────────────────────

const couponSelectCols = `
	id, code, name, description, campaign_id,
	discount_type, discount_amount, max_discount,
	total_quota, per_user_quota, total_used,
	rules,
	targeting_scope, targeting_users, targeting_segment,
	status, start_at, expires_at,
	created_by, updated_by, created_at, updated_at
`

// FindByID retrieves a coupon by primary key.
func (r *CouponRepo) FindByID(ctx context.Context, id uuid.UUID) (*domaincoupon.Coupon, error) {
	query := fmt.Sprintf(`SELECT %s FROM coupons WHERE id = $1 AND status != 'deleted'`, couponSelectCols)
	row := r.db.QueryRow(ctx, query, id)
	c, err := scanCoupon(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("coupon", id.String())
	}
	return c, err
}

// FindByCode retrieves a coupon by its unique code.
func (r *CouponRepo) FindByCode(ctx context.Context, code string) (*domaincoupon.Coupon, error) {
	query := fmt.Sprintf(`SELECT %s FROM coupons WHERE code = $1 AND status != 'deleted'`, couponSelectCols)
	row := r.db.QueryRow(ctx, query, code)
	c, err := scanCoupon(row)
	if err == pgx.ErrNoRows {
		return nil, nil // not found — caller checks nil
	}
	return c, err
}

// List returns a paginated, filtered list of coupons.
func (r *CouponRepo) List(ctx context.Context, filter appcoupon.ListFilter) ([]*domaincoupon.Coupon, int, error) {
	args := []any{}
	where := "status != 'deleted'"
	i := 1

	if filter.Status != nil {
		where += fmt.Sprintf(" AND status = $%d", i)
		args = append(args, string(*filter.Status))
		i++
	}
	if filter.Type != nil {
		where += fmt.Sprintf(" AND discount_type = $%d", i)
		args = append(args, string(*filter.Type))
		i++
	}
	if filter.Code != nil {
		where += fmt.Sprintf(" AND code ILIKE $%d", i)
		args = append(args, "%"+*filter.Code+"%")
		i++
	}
	if filter.CampaignID != nil {
		where += fmt.Sprintf(" AND campaign_id = $%d", i)
		args = append(args, *filter.CampaignID)
		i++
	}

	// Total count
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM coupons WHERE %s", where)
	var total int
	if err := r.db.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count coupons: %w", err)
	}

	// Pagination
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
	dataQuery := fmt.Sprintf(
		`SELECT %s FROM coupons WHERE %s ORDER BY created_at DESC LIMIT $%d OFFSET $%d`,
		couponSelectCols, where, i, i+1,
	)

	rows, err := r.db.Query(ctx, dataQuery, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list coupons: %w", err)
	}
	defer rows.Close()

	var coupons []*domaincoupon.Coupon
	for rows.Next() {
		c, err := scanCoupon(rows)
		if err != nil {
			return nil, 0, err
		}
		coupons = append(coupons, c)
	}
	return coupons, total, rows.Err()
}

// Save upserts a coupon (insert or update on conflict).
func (r *CouponRepo) Save(ctx context.Context, c *domaincoupon.Coupon) error {
	query := `
		INSERT INTO coupons (
			id, code, name, description, campaign_id,
			discount_type, discount_amount, max_discount,
			total_quota, per_user_quota, total_used,
			rules,
			targeting_scope, targeting_users, targeting_segment,
			status, start_at, expires_at,
			created_by, updated_by, created_at, updated_at
		) VALUES (
			$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22
		)
		ON CONFLICT (id) DO UPDATE SET
			name              = EXCLUDED.name,
			description       = EXCLUDED.description,
			discount_amount   = EXCLUDED.discount_amount,
			max_discount      = EXCLUDED.max_discount,
			total_quota       = EXCLUDED.total_quota,
			per_user_quota    = EXCLUDED.per_user_quota,
			total_used        = EXCLUDED.total_used,
			rules             = EXCLUDED.rules,
			targeting_scope   = EXCLUDED.targeting_scope,
			targeting_users   = EXCLUDED.targeting_users,
			targeting_segment = EXCLUDED.targeting_segment,
			status            = EXCLUDED.status,
			expires_at        = EXCLUDED.expires_at,
			updated_by        = EXCLUDED.updated_by,
			updated_at        = EXCLUDED.updated_at
	`

	// Build rules JSON
	rulesJSON := buildRulesJSON(c.Rules)
	// Build targeting segment JSON
	var segJSON []byte
	if c.Targeting.Segment != nil {
		segJSON, _ = jsonMarshal(c.Targeting.Segment)
	}

	_, err := r.db.Exec(ctx, query,
		c.ID, c.Code, c.Name, c.Description, c.CampaignID,
		string(c.Discount.Type), c.Discount.Amount, c.Discount.MaxDiscount,
		c.Limit.TotalQuota, c.Limit.PerUserQuota, c.Limit.TotalUsed,
		rulesJSON,
		string(c.Targeting.Scope), uuidSlice(c.Targeting.UserIDs), segJSON,
		string(c.Status), c.StartAt, c.ExpiresAt,
		c.CreatedBy, c.UpdatedBy, c.CreatedAt, c.UpdatedAt,
	)
	if err != nil {
		r.log.Error("save coupon failed", zap.String("id", c.ID.String()), zap.Error(err))
		return fmt.Errorf("save coupon: %w", err)
	}
	return nil
}

// Delete hard-deletes a coupon (use only for admin purge; normal flow uses SoftDelete).
func (r *CouponRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE coupons SET status = 'deleted', updated_at = $2 WHERE id = $1`, id, time.Now().UTC())
	return err
}

// ─── Scanner ──────────────────────────────────────────────────────────────────

type scannable interface {
	Scan(dest ...any) error
}

func scanCoupon(row scannable) (*domaincoupon.Coupon, error) {
	c := &domaincoupon.Coupon{}
	var (
		campaignID     *uuid.UUID
		maxDiscount    *float64
		rulesJSON      []byte
		targetingUsers []uuid.UUID
		segJSON        []byte
		discountType   string
		targetScope    string
		status         string
	)

	err := row.Scan(
		&c.ID, &c.Code, &c.Name, &c.Description, &campaignID,
		&discountType, &c.Discount.Amount, &maxDiscount,
		&c.Limit.TotalQuota, &c.Limit.PerUserQuota, &c.Limit.TotalUsed,
		&rulesJSON,
		&targetScope, &targetingUsers, &segJSON,
		&status, &c.StartAt, &c.ExpiresAt,
		&c.CreatedBy, &c.UpdatedBy, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	c.CampaignID = campaignID
	c.Discount.Type = domaincoupon.Type(discountType)
	c.Discount.MaxDiscount = maxDiscount
	c.Status = domaincoupon.Status(status)
	c.Targeting.Scope = domaincoupon.TargetScope(targetScope)
	c.Targeting.UserIDs = targetingUsers

	if len(rulesJSON) > 0 {
		jsonUnmarshal(rulesJSON, &c.Rules)
	}
	if len(segJSON) > 0 {
		jsonUnmarshal(segJSON, &c.Targeting.Segment)
	}
	return c, nil
}
