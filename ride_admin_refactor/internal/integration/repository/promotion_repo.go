// internal/infrastructure/repository/promotion_repo.go
// PostgreSQL implementation of promotion.Repository.
package repository

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	apppromo "github.com/yourorg/ride-admin-service/internal/application/promotion"
	domainpromo "github.com/yourorg/ride-admin-service/internal/domain/promotion"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

type PromotionRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewPromotionRepo(db *pgxpool.Pool, log *zap.Logger) *PromotionRepo {
	return &PromotionRepo{db: db, log: log}
}

func (r *PromotionRepo) FindByID(ctx context.Context, id uuid.UUID) (*domainpromo.Promotion, error) {
	promo, err := r.findPromoByID(ctx, id)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("promotion", id.String())
	}
	if err != nil {
		return nil, err
	}

	// Load banners
	banners, err := r.findBanners(ctx, id)
	if err != nil {
		return nil, err
	}
	promo.Banners = banners
	return promo, nil
}

func (r *PromotionRepo) List(ctx context.Context, filter apppromo.ListFilter) ([]*domainpromo.Promotion, int, error) {
	args := []any{}
	where := "p.status != 'deleted'"
	i := 1

	if filter.Status != nil {
		where += fmt.Sprintf(" AND p.status = $%d", i)
		args = append(args, string(*filter.Status))
		i++
	}
	if filter.Type != nil {
		where += fmt.Sprintf(" AND p.type = $%d", i)
		args = append(args, string(*filter.Type))
		i++
	}

	var total int
	if err := r.db.QueryRow(ctx, fmt.Sprintf("SELECT COUNT(*) FROM promotions p WHERE %s", where), args...).Scan(&total); err != nil {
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

	rows, err := r.db.Query(ctx, fmt.Sprintf(`
		SELECT p.id, p.type, p.status, p.title, p.description, p.terms_url,
		       p.action_url, p.action_label, p.coupon_id, p.targeting,
		       p.display_order, p.is_highlighted, p.tags,
		       p.start_at, p.end_at,
		       p.created_by, p.updated_by, p.created_at, p.updated_at
		FROM promotions p WHERE %s
		ORDER BY p.display_order ASC, p.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, i, i+1), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var promos []*domainpromo.Promotion
	for rows.Next() {
		p, err := scanPromoRow(rows)
		if err != nil {
			return nil, 0, err
		}
		promos = append(promos, p)
	}

	// Load banners for each promo (batch query to avoid N+1)
	if len(promos) > 0 {
		ids := make([]uuid.UUID, len(promos))
		for i, p := range promos {
			ids[i] = p.ID
		}
		bannerMap, err := r.findBannersBatch(ctx, ids)
		if err != nil {
			return nil, 0, err
		}
		for _, p := range promos {
			p.Banners = bannerMap[p.ID]
		}
	}

	return promos, total, rows.Err()
}

func (r *PromotionRepo) Save(ctx context.Context, p *domainpromo.Promotion) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	targetingJSON, _ := jsonMarshal(p.Targeting)

	_, err = tx.Exec(ctx, `
		INSERT INTO promotions (
			id, type, status, title, description, terms_url,
			action_url, action_label, coupon_id, targeting,
			display_order, is_highlighted, tags,
			start_at, end_at,
			created_by, updated_by, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		ON CONFLICT (id) DO UPDATE SET
			status         = EXCLUDED.status,
			title          = EXCLUDED.title,
			description    = EXCLUDED.description,
			terms_url      = EXCLUDED.terms_url,
			action_url     = EXCLUDED.action_url,
			action_label   = EXCLUDED.action_label,
			coupon_id      = EXCLUDED.coupon_id,
			targeting      = EXCLUDED.targeting,
			display_order  = EXCLUDED.display_order,
			is_highlighted = EXCLUDED.is_highlighted,
			tags           = EXCLUDED.tags,
			end_at         = EXCLUDED.end_at,
			updated_by     = EXCLUDED.updated_by,
			updated_at     = EXCLUDED.updated_at
	`,
		p.ID, string(p.Type), string(p.Status), p.Title, p.Description, p.TermsURL,
		p.ActionURL, p.ActionLabel, p.CouponID, targetingJSON,
		p.DisplayOrder, p.IsHighlighted, p.Tags,
		p.StartAt, p.EndAt,
		p.CreatedBy, p.UpdatedBy, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert promotion: %w", err)
	}

	// Save banners (delete removed + upsert current)
	if _, err := tx.Exec(ctx, `
		DELETE FROM promotion_banners WHERE promotion_id = $1
		  AND id NOT IN (SELECT unnest($2::uuid[]))
	`, p.ID, uuidSlice(bannerIDs(p.Banners))); err != nil {
		return fmt.Errorf("sync banners: %w", err)
	}

	for _, b := range p.Banners {
		if _, err := tx.Exec(ctx, `
			INSERT INTO promotion_banners (
				id, promotion_id, media_type, s3_key, public_url,
				width, height, size_bytes, mime_type, alt_text,
				deep_link, sort_order, is_active, uploaded_by, uploaded_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
			ON CONFLICT (id) DO UPDATE SET
				public_url  = EXCLUDED.public_url,
				alt_text    = EXCLUDED.alt_text,
				deep_link   = EXCLUDED.deep_link,
				sort_order  = EXCLUDED.sort_order,
				is_active   = EXCLUDED.is_active
		`,
			b.ID, p.ID, string(b.MediaType), b.S3Key, b.PublicURL,
			b.Width, b.Height, b.SizeBytes, b.MimeType, b.AltText,
			b.DeepLink, b.Order, b.IsActive, b.UploadedBy, b.UploadedAt,
		); err != nil {
			return fmt.Errorf("upsert banner: %w", err)
		}
	}

	return tx.Commit(ctx)
}

func (r *PromotionRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE promotions SET status='deleted', updated_at=NOW() WHERE id=$1`, id)
	return err
}

// ─── Internal helpers ─────────────────────────────────────────────────────────

func (r *PromotionRepo) findPromoByID(ctx context.Context, id uuid.UUID) (*domainpromo.Promotion, error) {
	row := r.db.QueryRow(ctx, `
		SELECT id, type, status, title, description, terms_url,
		       action_url, action_label, coupon_id, targeting,
		       display_order, is_highlighted, tags,
		       start_at, end_at,
		       created_by, updated_by, created_at, updated_at
		FROM promotions WHERE id = $1 AND status != 'deleted'
	`, id)
	return scanPromoRow(row)
}

func (r *PromotionRepo) findBanners(ctx context.Context, promoID uuid.UUID) ([]domainpromo.Banner, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, media_type, s3_key, public_url,
		       width, height, size_bytes, mime_type, alt_text,
		       deep_link, sort_order, is_active, uploaded_by, uploaded_at
		FROM promotion_banners WHERE promotion_id = $1
		ORDER BY sort_order ASC, uploaded_at DESC
	`, promoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBanners(rows)
}

func (r *PromotionRepo) findBannersBatch(ctx context.Context, promoIDs []uuid.UUID) (map[uuid.UUID][]domainpromo.Banner, error) {
	rows, err := r.db.Query(ctx, `
		SELECT promotion_id, id, media_type, s3_key, public_url,
		       width, height, size_bytes, mime_type, alt_text,
		       deep_link, sort_order, is_active, uploaded_by, uploaded_at
		FROM promotion_banners WHERE promotion_id = ANY($1)
		ORDER BY promotion_id, sort_order ASC
	`, uuidSlice(promoIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[uuid.UUID][]domainpromo.Banner)
	for rows.Next() {
		var promoID uuid.UUID
		var b domainpromo.Banner
		var mediaType string
		if err := rows.Scan(&promoID, &b.ID, &mediaType, &b.S3Key, &b.PublicURL,
			&b.Width, &b.Height, &b.SizeBytes, &b.MimeType, &b.AltText,
			&b.DeepLink, &b.Order, &b.IsActive, &b.UploadedBy, &b.UploadedAt); err != nil {
			return nil, err
		}
		b.MediaType = domainpromo.MediaType(mediaType)
		result[promoID] = append(result[promoID], b)
	}
	return result, rows.Err()
}

func scanPromoRow(row scannable) (*domainpromo.Promotion, error) {
	p := &domainpromo.Promotion{}
	var (
		promoType     string
		status        string
		targetingJSON []byte
	)
	err := row.Scan(
		&p.ID, &promoType, &status, &p.Title, &p.Description, &p.TermsURL,
		&p.ActionURL, &p.ActionLabel, &p.CouponID, &targetingJSON,
		&p.DisplayOrder, &p.IsHighlighted, &p.Tags,
		&p.StartAt, &p.EndAt,
		&p.CreatedBy, &p.UpdatedBy, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Type = domainpromo.PromotionType(promoType)
	p.Status = domainpromo.PromotionStatus(status)
	if len(targetingJSON) > 0 {
		jsonUnmarshal(targetingJSON, &p.Targeting)
	}
	return p, nil
}

func scanBanners(rows pgx.Rows) ([]domainpromo.Banner, error) {
	var banners []domainpromo.Banner
	for rows.Next() {
		var b domainpromo.Banner
		var mediaType string
		if err := rows.Scan(&b.ID, &mediaType, &b.S3Key, &b.PublicURL,
			&b.Width, &b.Height, &b.SizeBytes, &b.MimeType, &b.AltText,
			&b.DeepLink, &b.Order, &b.IsActive, &b.UploadedBy, &b.UploadedAt); err != nil {
			return nil, err
		}
		b.MediaType = domainpromo.MediaType(mediaType)
		banners = append(banners, b)
	}
	return banners, rows.Err()
}

func bannerIDs(banners []domainpromo.Banner) []uuid.UUID {
	ids := make([]uuid.UUID, len(banners))
	for i, b := range banners {
		ids[i] = b.ID
	}
	return ids
}
