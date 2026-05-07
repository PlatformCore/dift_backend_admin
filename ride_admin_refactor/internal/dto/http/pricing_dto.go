package httpdto

import "github.com/yourorg/ride-admin-service/internal/domain/pricing"

type UpdateConfigRequest struct {
	BaseFare             *float64                  `json:"base_fare"`
	PricePerKm           *float64                  `json:"price_per_km"`
	PricePerMin          *float64                  `json:"price_per_min"`
	MinFare              *float64                  `json:"min_fare"`
	CancelFee            *float64                  `json:"cancel_fee"`
	PlatformFeePct       *float64                  `json:"platform_fee_pct"`
	DriverSharePct       *float64                  `json:"driver_share_pct"`
	FuelSurcharge        *float64                  `json:"fuel_surcharge"`
	FuelMultiplier       *float64                  `json:"fuel_multiplier"`
	PromotionDiscountPct *float64                  `json:"promotion_discount_pct"`
	WeatherRules         []pricing.WeatherRule     `json:"weather_rules"`
	TrafficRules         []pricing.TrafficRule     `json:"traffic_rules"`
	TimeOfDayRules       []pricing.TimeOfDayRule   `json:"time_of_day_rules"`
	DemandSupply         *pricing.DemandSupplyRule `json:"demand_supply"`
}
