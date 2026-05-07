// internal/infrastructure/repository/pricing_repo.go
// PostgreSQL implementation of pricing config and zone repositories.
package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	domainpricing "github.com/yourorg/ride-admin-service/internal/domain/pricing"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Pricing Config Repository ────────────────────────────────────────────────

type PricingConfigRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewPricingConfigRepo(db *pgxpool.Pool, log *zap.Logger) *PricingConfigRepo {
	return &PricingConfigRepo{db: db, log: log}
}

func (r *PricingConfigRepo) FindByID(ctx context.Context, id uuid.UUID) (*domainpricing.PricingConfig, error) {
	row := r.db.QueryRow(ctx, `SELECT `+pricingSelectCols+` FROM pricing_configs WHERE id = $1`, id)
	cfg, err := scanPricingConfig(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("pricing_config", id.String())
	}
	return cfg, err
}

// FindByZone retrieves the config for a specific zone. Pass nil for global config.
func (r *PricingConfigRepo) FindByZone(ctx context.Context, zoneID *uuid.UUID) (*domainpricing.PricingConfig, error) {
	var row pgx.Row
	if zoneID == nil {
		row = r.db.QueryRow(ctx,
			`SELECT `+pricingSelectCols+` FROM pricing_configs WHERE zone_id IS NULL`)
	} else {
		row = r.db.QueryRow(ctx,
			`SELECT `+pricingSelectCols+` FROM pricing_configs WHERE zone_id = $1`, zoneID)
	}
	cfg, err := scanPricingConfig(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("pricing_config", "zone")
	}
	return cfg, err
}

func (r *PricingConfigRepo) ListAll(ctx context.Context) ([]*domainpricing.PricingConfig, error) {
	rows, err := r.db.Query(ctx, `SELECT `+pricingSelectCols+` FROM pricing_configs ORDER BY zone_id NULLS FIRST`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var cfgs []*domainpricing.PricingConfig
	for rows.Next() {
		cfg, err := scanPricingConfig(rows)
		if err != nil {
			return nil, err
		}
		cfgs = append(cfgs, cfg)
	}
	return cfgs, rows.Err()
}

func (r *PricingConfigRepo) Save(ctx context.Context, cfg *domainpricing.PricingConfig) error {
	weatherJSON, _ := jsonMarshal(cfg.WeatherRules)
	trafficJSON, _ := jsonMarshal(cfg.TrafficRules)
	todJSON, _ := jsonMarshal(cfg.TimeOfDayRules)
	dsJSON, _ := jsonMarshal(cfg.DemandSupply)

	_, err := r.db.Exec(ctx, `
		INSERT INTO pricing_configs (
			id, zone_id,
			base_fare, price_per_km, price_per_min, min_fare, cancel_fee,
			platform_fee_pct, driver_share_pct,
			fuel_surcharge, fuel_multiplier, promotion_discount_pct,
			weather_rules, traffic_rules, time_of_day_rules, demand_supply,
			version, effective_at, expires_at, cache_key,
			created_by, updated_by, created_at, updated_at
		) VALUES (
			$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24
		)
		ON CONFLICT (zone_id) DO UPDATE SET
			base_fare             = EXCLUDED.base_fare,
			price_per_km          = EXCLUDED.price_per_km,
			price_per_min         = EXCLUDED.price_per_min,
			min_fare              = EXCLUDED.min_fare,
			cancel_fee            = EXCLUDED.cancel_fee,
			platform_fee_pct      = EXCLUDED.platform_fee_pct,
			driver_share_pct      = EXCLUDED.driver_share_pct,
			fuel_surcharge        = EXCLUDED.fuel_surcharge,
			fuel_multiplier       = EXCLUDED.fuel_multiplier,
			promotion_discount_pct = EXCLUDED.promotion_discount_pct,
			weather_rules         = EXCLUDED.weather_rules,
			traffic_rules         = EXCLUDED.traffic_rules,
			time_of_day_rules     = EXCLUDED.time_of_day_rules,
			demand_supply         = EXCLUDED.demand_supply,
			version               = EXCLUDED.version,
			effective_at          = EXCLUDED.effective_at,
			expires_at            = EXCLUDED.expires_at,
			cache_key             = EXCLUDED.cache_key,
			updated_by            = EXCLUDED.updated_by,
			updated_at            = EXCLUDED.updated_at
	`,
		cfg.ID, cfg.ZoneID,
		cfg.BaseFare, cfg.PricePerKm, cfg.PricePerMin, cfg.MinFare, cfg.CancelFee,
		cfg.PlatformFeePct, cfg.DriverSharePct,
		cfg.FuelSurcharge, cfg.FuelMultiplier, cfg.PromotionDiscountPct,
		weatherJSON, trafficJSON, todJSON, dsJSON,
		cfg.Version, cfg.EffectiveAt, cfg.ExpiresAt, cfg.CacheKey,
		cfg.CreatedBy, cfg.UpdatedBy, cfg.CreatedAt, cfg.UpdatedAt,
	)
	if err != nil {
		r.log.Error("save pricing config failed", zap.Error(err))
		return fmt.Errorf("save pricing config: %w", err)
	}
	return nil
}

const pricingSelectCols = `
	id, zone_id,
	base_fare, price_per_km, price_per_min, min_fare, cancel_fee,
	platform_fee_pct, driver_share_pct,
	fuel_surcharge, fuel_multiplier, promotion_discount_pct,
	weather_rules, traffic_rules, time_of_day_rules, demand_supply,
	version, effective_at, expires_at, cache_key,
	created_by, updated_by, created_at, updated_at
`

func scanPricingConfig(row scannable) (*domainpricing.PricingConfig, error) {
	cfg := &domainpricing.PricingConfig{}
	var (
		weatherJSON, trafficJSON, todJSON, dsJSON []byte
	)
	err := row.Scan(
		&cfg.ID, &cfg.ZoneID,
		&cfg.BaseFare, &cfg.PricePerKm, &cfg.PricePerMin, &cfg.MinFare, &cfg.CancelFee,
		&cfg.PlatformFeePct, &cfg.DriverSharePct,
		&cfg.FuelSurcharge, &cfg.FuelMultiplier, &cfg.PromotionDiscountPct,
		&weatherJSON, &trafficJSON, &todJSON, &dsJSON,
		&cfg.Version, &cfg.EffectiveAt, &cfg.ExpiresAt, &cfg.CacheKey,
		&cfg.CreatedBy, &cfg.UpdatedBy, &cfg.CreatedAt, &cfg.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	jsonUnmarshal(weatherJSON, &cfg.WeatherRules)
	jsonUnmarshal(trafficJSON, &cfg.TrafficRules)
	jsonUnmarshal(todJSON, &cfg.TimeOfDayRules)
	jsonUnmarshal(dsJSON, &cfg.DemandSupply)
	return cfg, nil
}

// ─── Zone Repository ──────────────────────────────────────────────────────────

type ZoneRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewZoneRepo(db *pgxpool.Pool, log *zap.Logger) *ZoneRepo {
	return &ZoneRepo{db: db, log: log}
}

func (r *ZoneRepo) FindByID(ctx context.Context, id uuid.UUID) (*domainpricing.Zone, error) {
	row := r.db.QueryRow(ctx,
		`SELECT id, name, code, description, boundary, parent_id, is_active, created_at, updated_at
		 FROM pricing_zones WHERE id = $1`, id)
	z, err := scanZone(row)
	if err == pgx.ErrNoRows {
		return nil, apperrors.NotFound("zone", id.String())
	}
	return z, err
}

func (r *ZoneRepo) ListAll(ctx context.Context) ([]*domainpricing.Zone, error) {
	rows, err := r.db.Query(ctx,
		`SELECT id, name, code, description, boundary, parent_id, is_active, created_at, updated_at
		 FROM pricing_zones WHERE is_active = TRUE ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var zones []*domainpricing.Zone
	for rows.Next() {
		z, err := scanZone(rows)
		if err != nil {
			return nil, err
		}
		zones = append(zones, z)
	}
	return zones, rows.Err()
}

// FindContaining performs point-in-polygon check against all active zones.
// For production scale, consider PostGIS or preloading zones to memory.
func (r *ZoneRepo) FindContaining(ctx context.Context, lat, lng float64) (*domainpricing.Zone, error) {
	zones, err := r.ListAll(ctx)
	if err != nil {
		return nil, err
	}

	point := domainpricing.GeoPoint{Lat: lat, Lng: lng}
	for _, z := range zones {
		if z.ContainsPoint(point) {
			return z, nil
		}
	}
	return nil, nil // not in any zone
}

func (r *ZoneRepo) Save(ctx context.Context, z *domainpricing.Zone) error {
	boundaryJSON, _ := jsonMarshal(z.Boundary)
	_, err := r.db.Exec(ctx, `
		INSERT INTO pricing_zones (id, name, code, description, boundary, parent_id, is_active, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (id) DO UPDATE SET
			name        = EXCLUDED.name,
			code        = EXCLUDED.code,
			description = EXCLUDED.description,
			boundary    = EXCLUDED.boundary,
			parent_id   = EXCLUDED.parent_id,
			is_active   = EXCLUDED.is_active,
			updated_at  = EXCLUDED.updated_at
	`, z.ID, z.Name, z.Code, z.Description, boundaryJSON, z.ParentID, z.IsActive, z.CreatedAt, z.UpdatedAt)
	return err
}

func (r *ZoneRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx,
		`UPDATE pricing_zones SET is_active=FALSE, updated_at=$2 WHERE id=$1`, id, time.Now().UTC())
	return err
}

func scanZone(row scannable) (*domainpricing.Zone, error) {
	z := &domainpricing.Zone{}
	var boundaryJSON []byte
	err := row.Scan(&z.ID, &z.Name, &z.Code, &z.Description, &boundaryJSON,
		&z.ParentID, &z.IsActive, &z.CreatedAt, &z.UpdatedAt)
	if err != nil {
		return nil, err
	}
	jsonUnmarshal(boundaryJSON, &z.Boundary)
	return z, nil
}

// ─── Report Repository ────────────────────────────────────────────────────────

type ReportRepo struct {
	db  *pgxpool.Pool
	log *zap.Logger
}

func NewReportRepo(db *pgxpool.Pool, log *zap.Logger) *ReportRepo {
	return &ReportRepo{db: db, log: log}
}

func (r *ReportRepo) Save(ctx context.Context, req interface{ GetID() uuid.UUID }) error {
	// Generic save — in production, use typed struct
	return nil
}

func (r *ReportRepo) FindByID(ctx context.Context, id uuid.UUID) (interface{}, error) {
	return nil, nil
}
