// internal/application/pricing/service.go
// Pricing config service — admin writes config; pricing microservice reads from cache.
package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	domainpricing "github.com/yourorg/ride-admin-service/internal/domain/pricing"
	"github.com/yourorg/ride-admin-service/pkg/errors"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

// ─── Port Interfaces ──────────────────────────────────────────────────────────

type Repository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*domainpricing.PricingConfig, error)
	FindByZone(ctx context.Context, zoneID *uuid.UUID) (*domainpricing.PricingConfig, error)
	ListAll(ctx context.Context) ([]*domainpricing.PricingConfig, error)
	Save(ctx context.Context, cfg *domainpricing.PricingConfig) error
}

type ZoneRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*domainpricing.Zone, error)
	ListAll(ctx context.Context) ([]*domainpricing.Zone, error)
	FindContaining(ctx context.Context, lat, lng float64) (*domainpricing.Zone, error)
	Save(ctx context.Context, z *domainpricing.Zone) error
	Delete(ctx context.Context, id uuid.UUID) error
}

// CacheStore is the Redis/Valkey write interface.
type CacheStore interface {
	// SetHash writes a hash (map) to a key with optional TTL.
	SetHash(ctx context.Context, key string, fields map[string]float64, ttl time.Duration) error
	// SetJSON writes a JSON blob to a key with optional TTL.
	SetJSON(ctx context.Context, key string, value any, ttl time.Duration) error
	// Delete removes a key.
	Delete(ctx context.Context, key string) error
	// Publish sends a Redis pub/sub message (for cache invalidation).
	Publish(ctx context.Context, channel, message string) error
}

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

// PricingServiceClient is a gRPC client to notify the pricing service to re-read config.
type PricingServiceClient interface {
	InvalidateConfig(ctx context.Context, zoneID *uuid.UUID) error
}

// ─── Commands ─────────────────────────────────────────────────────────────────

type UpdateConfigCmd struct {
	ZoneID  *uuid.UUID // nil = global
	Patch   ConfigPatch
	ActorID uuid.UUID
	TraceID string
}

// ConfigPatch is a partial update — only non-nil fields are applied.
type ConfigPatch struct {
	BaseFare             *float64
	PricePerKm           *float64
	PricePerMin          *float64
	MinFare              *float64
	CancelFee            *float64
	PlatformFeePct       *float64
	DriverSharePct       *float64
	FuelSurcharge        *float64
	FuelMultiplier       *float64
	PromotionDiscountPct *float64
	WeatherRules         []domainpricing.WeatherRule
	TrafficRules         []domainpricing.TrafficRule
	TimeOfDayRules       []domainpricing.TimeOfDayRule
	DemandSupply         *domainpricing.DemandSupplyRule
	EffectiveAt          *time.Time
}

type UpsertZoneCmd struct {
	ZoneID      *uuid.UUID // nil = create new
	Name        string
	Code        string
	Description string
	Boundary    []domainpricing.GeoPoint
	ParentID    *uuid.UUID
	ActorID     uuid.UUID
	TraceID     string
}

// ─── Service ──────────────────────────────────────────────────────────────────

type Service struct {
	repo          Repository
	zoneRepo      ZoneRepository
	cache         CacheStore
	publisher     EventPublisher
	pricingClient PricingServiceClient
	log           *zap.Logger
}

func NewService(
	repo Repository,
	zoneRepo ZoneRepository,
	cache CacheStore,
	publisher EventPublisher,
	pricingClient PricingServiceClient,
	log *zap.Logger,
) *Service {
	return &Service{repo: repo, zoneRepo: zoneRepo, cache: cache, publisher: publisher, pricingClient: pricingClient, log: log}
}

// UpdateConfig patches a pricing config and pushes it to Redis.
// The pricing service reads from Redis on every fare calculation.
func (s *Service) UpdateConfig(ctx context.Context, cmd UpdateConfigCmd) (*domainpricing.PricingConfig, error) {
	cfg, err := s.repo.FindByZone(ctx, cmd.ZoneID)
	if err != nil {
		// Create default if not found
		cfg = s.defaultConfig(cmd.ZoneID)
	}

	before := cfg.ToFlatMap()

	// Apply patch — only non-nil fields
	p := cmd.Patch
	if p.BaseFare != nil {
		cfg.BaseFare = *p.BaseFare
	}
	if p.PricePerKm != nil {
		cfg.PricePerKm = *p.PricePerKm
	}
	if p.PricePerMin != nil {
		cfg.PricePerMin = *p.PricePerMin
	}
	if p.MinFare != nil {
		cfg.MinFare = *p.MinFare
	}
	if p.CancelFee != nil {
		cfg.CancelFee = *p.CancelFee
	}
	if p.PlatformFeePct != nil {
		cfg.PlatformFeePct = *p.PlatformFeePct
	}
	if p.DriverSharePct != nil {
		cfg.DriverSharePct = *p.DriverSharePct
	}
	if p.FuelSurcharge != nil {
		cfg.FuelSurcharge = *p.FuelSurcharge
	}
	if p.FuelMultiplier != nil {
		cfg.FuelMultiplier = *p.FuelMultiplier
	}
	if p.PromotionDiscountPct != nil {
		cfg.PromotionDiscountPct = *p.PromotionDiscountPct
	}
	if p.WeatherRules != nil {
		cfg.WeatherRules = p.WeatherRules
	}
	if p.TrafficRules != nil {
		cfg.TrafficRules = p.TrafficRules
	}
	if p.TimeOfDayRules != nil {
		cfg.TimeOfDayRules = p.TimeOfDayRules
	}
	if p.DemandSupply != nil {
		cfg.DemandSupply = *p.DemandSupply
	}
	if p.EffectiveAt != nil {
		cfg.EffectiveAt = *p.EffectiveAt
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.BumpVersion(cmd.ActorID)

	// Persist to DB
	if err := s.repo.Save(ctx, cfg); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "failed to save pricing config", err)
	}

	// Write flat variables to Redis hash (pricing service reads these directly)
	cacheKey := cfg.BuildCacheKey()
	if err := s.cache.SetHash(ctx, cacheKey, cfg.ToFlatMap(), 24*time.Hour); err != nil {
		s.log.Error("failed to write pricing cache", zap.Error(err), zap.String("key", cacheKey))
		// Return error — pricing depends on this
		return nil, errors.Wrap(errors.ErrInternal, "failed to update pricing cache", err)
	}

	// Write full JSON blob for weather/traffic/time-of-day rules
	rulesKey := fmt.Sprintf("pricing:rules:%s", cfg.CacheKey)
	if err := s.cache.SetJSON(ctx, rulesKey, cfg, 24*time.Hour); err != nil {
		s.log.Warn("failed to write pricing rules cache", zap.Error(err))
	}

	// Notify pricing service via gRPC to invalidate its local cache
	go func() {
		iCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.pricingClient.InvalidateConfig(iCtx, cmd.ZoneID); err != nil {
			s.log.Warn("pricing service cache invalidation failed", zap.Error(err))
		}
	}()

	// Publish event for audit/observability
	after := cfg.ToFlatMap()
	_ = s.publisher.Publish(ctx, events.TopicPricingUpdated, events.PricingConfigUpdatedEvent{
		BaseEvent:   events.NewBase(events.TopicPricingUpdated, cmd.ActorID, cmd.TraceID),
		ConfigID:    cfg.ID,
		ZoneID:      cfg.ZoneID,
		Variables:   after,
		EffectiveAt: cfg.EffectiveAt,
	})

	s.log.Info("pricing config updated",
		zap.String("config_id", cfg.ID.String()),
		zap.String("cache_key", cacheKey),
		zap.Int("version", cfg.Version),
		zap.Any("before", before),
		zap.Any("after", after),
	)

	return cfg, nil
}

// UpsertZone creates or updates a geofence zone.
func (s *Service) UpsertZone(ctx context.Context, cmd UpsertZoneCmd) (*domainpricing.Zone, error) {
	var zone *domainpricing.Zone

	if cmd.ZoneID != nil {
		z, err := s.zoneRepo.FindByID(ctx, *cmd.ZoneID)
		if err != nil {
			return nil, err
		}
		zone = z
	} else {
		zone = &domainpricing.Zone{
			ID:        uuid.New(),
			IsActive:  true,
			CreatedAt: time.Now().UTC(),
		}
	}

	zone.Name = cmd.Name
	zone.Code = cmd.Code
	zone.Description = cmd.Description
	zone.Boundary = cmd.Boundary
	zone.ParentID = cmd.ParentID
	zone.UpdatedAt = time.Now().UTC()

	if err := zone.Validate(); err != nil {
		return nil, err
	}

	if err := s.zoneRepo.Save(ctx, zone); err != nil {
		return nil, errors.Wrap(errors.ErrInternal, "failed to save zone", err)
	}

	// Write zone boundary to cache for fast point-in-polygon by other services
	zoneKey := fmt.Sprintf("zone:boundary:%s", zone.ID.String())
	if err := s.cache.SetJSON(ctx, zoneKey, zone, 0); err != nil { // no expiry
		s.log.Warn("failed to cache zone boundary", zap.Error(err))
	}

	_ = s.publisher.Publish(ctx, events.TopicZoneUpdated, map[string]any{
		"zone_id": zone.ID, "code": zone.Code, "name": zone.Name,
	})

	return zone, nil
}

// GetEffectiveConfig reads the current config from cache, falls back to DB.
func (s *Service) GetEffectiveConfig(ctx context.Context, zoneID *uuid.UUID) (*domainpricing.PricingConfig, error) {
	return s.repo.FindByZone(ctx, zoneID)
}

// ListZones returns all geofence zones.
func (s *Service) ListZones(ctx context.Context) ([]*domainpricing.Zone, error) {
	return s.zoneRepo.ListAll(ctx)
}

// FindZoneForPoint returns which zone a coordinate belongs to.
func (s *Service) FindZoneForPoint(ctx context.Context, lat, lng float64) (*domainpricing.Zone, error) {
	return s.zoneRepo.FindContaining(ctx, lat, lng)
}

// BulkExportConfigs exports all configs as a JSON snapshot (for backup / diff).
func (s *Service) BulkExportConfigs(ctx context.Context) ([]byte, error) {
	cfgs, err := s.repo.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(cfgs, "", "  ")
}

func (s *Service) defaultConfig(zoneID *uuid.UUID) *domainpricing.PricingConfig {
	cfg := &domainpricing.PricingConfig{
		ID:             uuid.New(),
		ZoneID:         zoneID,
		BaseFare:       25.0,
		PricePerKm:     8.0,
		PricePerMin:    1.5,
		MinFare:        35.0,
		CancelFee:      20.0,
		PlatformFeePct: 20.0,
		DriverSharePct: 80.0,
		FuelSurcharge:  0.0,
		FuelMultiplier: 1.0,
		EffectiveAt:    time.Now().UTC(),
		Version:        0,
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
	cfg.CacheKey = cfg.BuildCacheKey()
	return cfg
}
