// internal/domain/pricing/entity.go
// PricingConfig aggregate — manages all dynamic price variables.
// The admin service writes to cache; the pricing service reads from it.
package pricing

import (
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Pricing Variable Keys ────────────────────────────────────────────────────
// These are the cache keys written to Redis that the pricing service reads.

const (
	VarBaseFare          = "base_fare"
	VarFuelSurcharge     = "fuel_surcharge"     // absolute amount added
	VarFuelMultiplier    = "fuel_multiplier"    // multiplier based on fuel index
	VarDemandMultiplier  = "demand_multiplier"  // surge: >1.0 = surge, 1.0 = base
	VarSupplyFactor      = "supply_factor"      // driver supply adjustment
	VarWeatherMultiplier = "weather_multiplier" // rain, storm etc.
	VarTrafficMultiplier = "traffic_multiplier" // congestion factor
	VarTimeOfDayFactor   = "time_of_day_factor" // peak hour factor
	VarPromotionDiscount = "promotion_discount" // % discount from active promo
	VarPricePerKm        = "price_per_km"
	VarPricePerMin       = "price_per_min"
	VarMinFare           = "min_fare"
	VarCancelFee         = "cancel_fee"
	VarPlatformFee       = "platform_fee_pct" // % cut for platform
	VarDriverShare       = "driver_share_pct" // % paid to driver
)

// ─── Zone (Geofence) ──────────────────────────────────────────────────────────

type GeoPoint struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// Zone represents a geofenced pricing area (province, district, etc.)
type Zone struct {
	ID          uuid.UUID
	Name        string
	Code        string // e.g. "TH-BKK"
	Description string
	Boundary    []GeoPoint // polygon boundary points (closed polygon)
	ParentID    *uuid.UUID // for hierarchical zones (province > district)
	IsActive    bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ContainsPoint checks if a lat/lng point is inside the zone polygon.
// Uses ray-casting algorithm — O(n) where n = boundary points.
func (z *Zone) ContainsPoint(p GeoPoint) bool {
	if len(z.Boundary) < 3 {
		return false
	}
	inside := false
	j := len(z.Boundary) - 1
	for i := 0; i < len(z.Boundary); i++ {
		pi, pj := z.Boundary[i], z.Boundary[j]
		if ((pi.Lng > p.Lng) != (pj.Lng > p.Lng)) &&
			(p.Lat < (pj.Lat-pi.Lat)*(p.Lng-pi.Lng)/(pj.Lng-pi.Lng)+pi.Lat) {
			inside = !inside
		}
		j = i
	}
	return inside
}

func (z *Zone) Validate() error {
	if z.Name == "" {
		return apperrors.ValidationError("name", "zone name required")
	}
	if len(z.Boundary) < 3 {
		return apperrors.ValidationError("boundary", "polygon requires at least 3 points")
	}
	// Ensure closed polygon (first == last)
	first, last := z.Boundary[0], z.Boundary[len(z.Boundary)-1]
	if first.Lat != last.Lat || first.Lng != last.Lng {
		z.Boundary = append(z.Boundary, first)
	}
	return nil
}

// ─── Weather Condition ────────────────────────────────────────────────────────

type WeatherCondition string

const (
	WeatherClear     WeatherCondition = "clear"
	WeatherCloudy    WeatherCondition = "cloudy"
	WeatherRain      WeatherCondition = "rain"
	WeatherHeavyRain WeatherCondition = "heavy_rain"
	WeatherStorm     WeatherCondition = "storm"
	WeatherFog       WeatherCondition = "fog"
)

type WeatherRule struct {
	Condition  WeatherCondition `json:"condition"`
	Multiplier float64          `json:"multiplier"` // e.g., 1.3 = 30% increase
}

// ─── Traffic Rule ─────────────────────────────────────────────────────────────

type TrafficLevel string

const (
	TrafficFree     TrafficLevel = "free"
	TrafficLight    TrafficLevel = "light"
	TrafficModerate TrafficLevel = "moderate"
	TrafficHeavy    TrafficLevel = "heavy"
	TrafficJam      TrafficLevel = "jam"
)

type TrafficRule struct {
	Level      TrafficLevel `json:"level"`
	Multiplier float64      `json:"multiplier"`
}

// ─── Time-of-Day Rule ─────────────────────────────────────────────────────────

type TimeOfDayRule struct {
	Name       string  `json:"name"` // "morning_peak", "evening_peak", "late_night"
	StartHour  int     `json:"start_hour"`
	EndHour    int     `json:"end_hour"`
	DaysOfWeek []int   `json:"days_of_week"` // 0=Sun, 6=Sat; empty = all days
	Multiplier float64 `json:"multiplier"`
}

func (r TimeOfDayRule) IsActive(t time.Time) bool {
	h := t.Hour()
	if h < r.StartHour || h >= r.EndHour {
		return false
	}
	if len(r.DaysOfWeek) == 0 {
		return true
	}
	dow := int(t.Weekday())
	for _, d := range r.DaysOfWeek {
		if d == dow {
			return true
		}
	}
	return false
}

// ─── Demand/Supply Rule ───────────────────────────────────────────────────────

type DemandSupplyRule struct {
	// Surge tiers: ratio of demand/supply → multiplier
	Tiers         []DSRuleTier `json:"tiers"`
	MaxMultiplier float64      `json:"max_multiplier"` // cap
}

type DSRuleTier struct {
	MinRatio   float64 `json:"min_ratio"` // demand/supply ratio lower bound
	MaxRatio   float64 `json:"max_ratio"` // upper bound (-1 = infinity)
	Multiplier float64 `json:"multiplier"`
}

func (dsr *DemandSupplyRule) ComputeMultiplier(demand, supply int) float64 {
	if supply == 0 {
		return dsr.MaxMultiplier
	}
	ratio := float64(demand) / float64(supply)
	for _, tier := range dsr.Tiers {
		if ratio >= tier.MinRatio && (tier.MaxRatio == -1 || ratio < tier.MaxRatio) {
			if tier.Multiplier > dsr.MaxMultiplier {
				return dsr.MaxMultiplier
			}
			return tier.Multiplier
		}
	}
	return 1.0 // fallback: no surge
}

// ─── Pricing Config Aggregate ─────────────────────────────────────────────────

// PricingConfig is the master config pushed to cache by admin.
// The pricing service reads these values from Redis.
type PricingConfig struct {
	ID       uuid.UUID
	ZoneID   *uuid.UUID // nil = global default
	ZoneName string

	// Base fare parameters
	BaseFare    float64 `json:"base_fare"`
	PricePerKm  float64 `json:"price_per_km"`
	PricePerMin float64 `json:"price_per_min"`
	MinFare     float64 `json:"min_fare"`
	CancelFee   float64 `json:"cancel_fee"`

	// Revenue split
	PlatformFeePct float64 `json:"platform_fee_pct"` // 0-100
	DriverSharePct float64 `json:"driver_share_pct"` // 0-100

	// Dynamic factors
	FuelSurcharge  float64          `json:"fuel_surcharge"`
	FuelMultiplier float64          `json:"fuel_multiplier"`
	WeatherRules   []WeatherRule    `json:"weather_rules"`
	TrafficRules   []TrafficRule    `json:"traffic_rules"`
	TimeOfDayRules []TimeOfDayRule  `json:"time_of_day_rules"`
	DemandSupply   DemandSupplyRule `json:"demand_supply"`

	// Promotion variable (controlled by marketing)
	PromotionDiscountPct float64 `json:"promotion_discount_pct"` // 0 = no promo

	// Cache metadata
	CacheKey    string     `json:"cache_key"`    // Redis key for this config
	Version     int        `json:"version"`      // increment on every save
	EffectiveAt time.Time  `json:"effective_at"` // when this config becomes active
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`

	CreatedBy uuid.UUID
	UpdatedBy uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CacheKey returns the Redis key pattern: pricing:config:{zone_id|global}
func (pc *PricingConfig) BuildCacheKey() string {
	if pc.ZoneID == nil {
		return "pricing:config:global"
	}
	return "pricing:config:zone:" + pc.ZoneID.String()
}

// Validate enforces invariants on the config.
func (pc *PricingConfig) Validate() error {
	if pc.BaseFare < 0 {
		return apperrors.ValidationError("base_fare", "must be non-negative")
	}
	if pc.PricePerKm < 0 {
		return apperrors.ValidationError("price_per_km", "must be non-negative")
	}
	if pc.PlatformFeePct+pc.DriverSharePct > 100 {
		return apperrors.ValidationError("revenue_split", "platform fee + driver share cannot exceed 100%")
	}
	if pc.PromotionDiscountPct < 0 || pc.PromotionDiscountPct > 100 {
		return apperrors.ValidationError("promotion_discount_pct", "must be 0-100")
	}
	if pc.MinFare < 0 {
		return apperrors.ValidationError("min_fare", "must be non-negative")
	}
	for _, wr := range pc.WeatherRules {
		if wr.Multiplier < 1.0 {
			return apperrors.ValidationError("weather_rules.multiplier", "multiplier must be >= 1.0")
		}
	}
	for _, tr := range pc.TimeOfDayRules {
		if tr.StartHour < 0 || tr.StartHour > 23 || tr.EndHour < 0 || tr.EndHour > 24 {
			return apperrors.ValidationError("time_of_day_rules", "hour must be 0-23")
		}
	}
	return nil
}

// BumpVersion increments the config version — call before saving.
func (pc *PricingConfig) BumpVersion(by uuid.UUID) {
	pc.Version++
	pc.UpdatedBy = by
	pc.UpdatedAt = time.Now().UTC()
	pc.CacheKey = pc.BuildCacheKey()
}

// ToFlatMap serializes to a flat string→float64 map for Redis HSET.
func (pc *PricingConfig) ToFlatMap() map[string]float64 {
	return map[string]float64{
		VarBaseFare:          pc.BaseFare,
		VarFuelSurcharge:     pc.FuelSurcharge,
		VarFuelMultiplier:    pc.FuelMultiplier,
		VarPricePerKm:        pc.PricePerKm,
		VarPricePerMin:       pc.PricePerMin,
		VarMinFare:           pc.MinFare,
		VarCancelFee:         pc.CancelFee,
		VarPlatformFee:       pc.PlatformFeePct,
		VarDriverShare:       pc.DriverSharePct,
		VarPromotionDiscount: pc.PromotionDiscountPct,
	}
}
