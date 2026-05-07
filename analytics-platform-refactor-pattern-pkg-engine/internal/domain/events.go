package domain

import (
	"time"
)

// ─────────────────────────────────────────────
//  Base Event Contract
// ─────────────────────────────────────────────

type EventSource string

const (
	SourcePayment    EventSource = "payment_service"
	SourceBilling    EventSource = "billing_service"
	SourceOrder      EventSource = "order_service"
	SourceRouting    EventSource = "routing_service"
	SourceUser       EventSource = "user_service"
	SourceUserDriver EventSource = "user_driver_service"
	SourceOrderHist  EventSource = "order_history"
	SourceTripHist   EventSource = "trip_history"
	SourceCoupon     EventSource = "coupon_service"
	SourcePromotion  EventSource = "promotion_service"
	SourceUserCoupon EventSource = "user_coupon_service"
	SourceUserReward EventSource = "user_reward_service"
	SourceReward     EventSource = "reward_service"
)

type EventType string

const (
	// Payment
	EvtPaymentCreated   EventType = "payment.created"
	EvtPaymentCompleted EventType = "payment.completed"
	EvtPaymentFailed    EventType = "payment.failed"
	EvtPaymentRefunded  EventType = "payment.refunded"

	// Billing
	EvtBillingInvoiced    EventType = "billing.invoice_created"
	EvtBillingDebtUpdated EventType = "billing.debt_updated"
	EvtBillingCommission  EventType = "billing.commission_recorded"
	EvtBillingSettlement  EventType = "billing.settlement_done"

	// Order
	EvtOrderCreated   EventType = "order.created"
	EvtOrderAccepted  EventType = "order.accepted"
	EvtOrderPickedUp  EventType = "order.picked_up"
	EvtOrderCompleted EventType = "order.completed"
	EvtOrderCancelled EventType = "order.cancelled"

	// Routing
	EvtRoutingMatched   EventType = "routing.driver_matched"
	EvtRoutingRouteCalc EventType = "routing.route_calculated"
	EvtRoutingETA       EventType = "routing.eta_updated"
	EvtRoutingNoDriver  EventType = "routing.no_driver_found"

	// User
	EvtUserRegistered EventType = "user.registered"
	EvtUserUpdated    EventType = "user.profile_updated"
	EvtUserBanned     EventType = "user.banned"
	EvtUserDeleted    EventType = "user.deleted"

	// Driver
	EvtDriverOnline   EventType = "driver.went_online"
	EvtDriverOffline  EventType = "driver.went_offline"
	EvtDriverRated    EventType = "driver.rated"
	EvtDriverInactive EventType = "driver.inactivity_flag"

	// History
	EvtOrderHistSnapshot EventType = "order_history.snapshot"
	EvtTripHistSnapshot  EventType = "trip_history.snapshot"

	// Coupon / Promotion
	EvtCouponCreated    EventType = "coupon.created"
	EvtCouponApplied    EventType = "coupon.applied"
	EvtCouponExpired    EventType = "coupon.expired"
	EvtPromoActivated   EventType = "promotion.activated"
	EvtPromoDeactivated EventType = "promotion.deactivated"

	// User Coupon / Reward
	EvtUserCouponClaimed    EventType = "user_coupon.claimed"
	EvtUserCouponUsed       EventType = "user_coupon.used"
	EvtUserRewardEarned     EventType = "user_reward.earned"
	EvtUserRewardRedeemed   EventType = "user_reward.redeemed"
	EvtRewardCatalogUpdated EventType = "reward.catalog_updated"
)

// ─────────────────────────────────────────────
//  Raw Inbound Event (envelope from message bus)
// ─────────────────────────────────────────────

type RawEvent struct {
	EventID    string                 `json:"event_id"`
	Source     EventSource            `json:"source"`
	Type       EventType              `json:"type"`
	OccurredAt time.Time              `json:"occurred_at"`
	ReceivedAt time.Time              `json:"received_at"`
	Version    string                 `json:"version"`
	TraceID    string                 `json:"trace_id"`
	Payload    map[string]interface{} `json:"payload"`
}

// ─────────────────────────────────────────────
//  Strongly-typed Payloads per domain
// ─────────────────────────────────────────────

type PaymentPayload struct {
	PaymentID     string  `json:"payment_id"`
	OrderID       string  `json:"order_id"`
	UserID        string  `json:"user_id"`
	DriverID      string  `json:"driver_id"`
	Amount        float64 `json:"amount"`
	Currency      string  `json:"currency"`
	Method        string  `json:"method"` // cash | wallet | card | qr
	Status        string  `json:"status"`
	FailureReason string  `json:"failure_reason,omitempty"`
	RefundAmount  float64 `json:"refund_amount,omitempty"`
}

type BillingPayload struct {
	InvoiceID   string  `json:"invoice_id"`
	DriverID    string  `json:"driver_id"`
	Period      string  `json:"period"` // "2024-01" monthly
	GrossAmount float64 `json:"gross_amount"`
	Commission  float64 `json:"commission"`
	NetPayable  float64 `json:"net_payable"`
	DebtAmount  float64 `json:"debt_amount"`
	DebtReason  string  `json:"debt_reason,omitempty"`
	Settled     bool    `json:"settled"`
}

type OrderPayload struct {
	OrderID        string   `json:"order_id"`
	UserID         string   `json:"user_id"`
	DriverID       string   `json:"driver_id,omitempty"`
	ServiceType    string   `json:"service_type"` // bike | car | van | express
	OriginLat      float64  `json:"origin_lat"`
	OriginLng      float64  `json:"origin_lng"`
	OriginLabel    string   `json:"origin_label"`
	DestLat        float64  `json:"dest_lat"`
	DestLng        float64  `json:"dest_lng"`
	DestLabel      string   `json:"dest_label"`
	EstimatedFare  float64  `json:"estimated_fare"`
	ActualFare     float64  `json:"actual_fare,omitempty"`
	DistanceKM     float64  `json:"distance_km"`
	DurationMin    float64  `json:"duration_min"`
	CancelReason   string   `json:"cancel_reason,omitempty"`
	CouponIDs      []string `json:"coupon_ids,omitempty"`
	PromoID        string   `json:"promo_id,omitempty"`
	DiscountAmount float64  `json:"discount_amount,omitempty"`
	HourOfDay      int      `json:"hour_of_day"`
	DayOfWeek      string   `json:"day_of_week"`
}

type RoutingPayload struct {
	RequestID        string  `json:"request_id"`
	OrderID          string  `json:"order_id"`
	DriverID         string  `json:"driver_id,omitempty"`
	DriversSearched  int     `json:"drivers_searched"`
	MatchTimeMs      int64   `json:"match_time_ms"`
	DistanceToPickup float64 `json:"distance_to_pickup_km"`
	ETAMin           float64 `json:"eta_min"`
	RoutePolyline    string  `json:"route_polyline,omitempty"`
	ZoneName         string  `json:"zone_name"`
}

type UserPayload struct {
	UserID       string    `json:"user_id"`
	Phone        string    `json:"phone,omitempty"`
	RegisteredAt time.Time `json:"registered_at,omitempty"`
	Tier         string    `json:"tier"` // bronze | silver | gold | platinum
	BanReason    string    `json:"ban_reason,omitempty"`
}

type DriverPayload struct {
	DriverID      string  `json:"driver_id"`
	VehicleType   string  `json:"vehicle_type"`
	ZoneName      string  `json:"zone_name"`
	Rating        float64 `json:"rating,omitempty"`
	TotalTrips    int     `json:"total_trips,omitempty"`
	OnlineDurMin  float64 `json:"online_duration_min,omitempty"`
	InactiveHours float64 `json:"inactive_hours,omitempty"`
}

type CouponPayload struct {
	CouponID      string    `json:"coupon_id"`
	Code          string    `json:"code"`
	UserID        string    `json:"user_id,omitempty"`
	OrderID       string    `json:"order_id,omitempty"`
	DiscountType  string    `json:"discount_type"` // fixed | percent
	DiscountValue float64   `json:"discount_value"`
	MaxDiscount   float64   `json:"max_discount,omitempty"`
	ExpiredAt     time.Time `json:"expired_at,omitempty"`
	ClaimedCount  int       `json:"claimed_count,omitempty"`
}

type RewardPayload struct {
	RewardID   string  `json:"reward_id"`
	UserID     string  `json:"user_id"`
	Points     float64 `json:"points"`
	Reason     string  `json:"reason"`
	OrderID    string  `json:"order_id,omitempty"`
	TierBefore string  `json:"tier_before,omitempty"`
	TierAfter  string  `json:"tier_after,omitempty"`
}
