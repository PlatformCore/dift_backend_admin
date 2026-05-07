// internal/domain/report/entity.go
// Report definitions and builder — supports PDF & Excel export.
package report

import (
	"time"

	"github.com/google/uuid"
	apperrors "github.com/yourorg/ride-admin-service/pkg/errors"
)

// ─── Report Types ─────────────────────────────────────────────────────────────

type ReportType string

const (
	ReportRevenue         ReportType = "revenue"
	ReportTrips           ReportType = "trips"
	ReportDriverPerf      ReportType = "driver_performance"
	ReportUserGrowth      ReportType = "user_growth"
	ReportCouponUsage     ReportType = "coupon_usage"
	ReportPartnerSales    ReportType = "partner_sales"
	ReportPromoROI        ReportType = "promotion_roi"
	ReportSupportSLA      ReportType = "support_sla"
	ReportPricingImpact   ReportType = "pricing_impact"
	ReportAuditTrail      ReportType = "audit_trail"
	ReportFinancialLedger ReportType = "financial_ledger"
)

type ExportFormat string

const (
	FormatPDF   ExportFormat = "pdf"
	FormatExcel ExportFormat = "xlsx"
	FormatCSV   ExportFormat = "csv"
	FormatJSON  ExportFormat = "json"
)

type ReportStatus string

const (
	ReportPending    ReportStatus = "pending"
	ReportProcessing ReportStatus = "processing"
	ReportReady      ReportStatus = "ready"
	ReportFailed     ReportStatus = "failed"
)

type Granularity string

const (
	GranularityHour  Granularity = "hour"
	GranularityDay   Granularity = "day"
	GranularityWeek  Granularity = "week"
	GranularityMonth Granularity = "month"
)

// ─── Report Request ───────────────────────────────────────────────────────────

// ReportRequest defines a report generation request.
type ReportRequest struct {
	ID          uuid.UUID
	Type        ReportType
	Format      ExportFormat
	Title       string
	Description string

	// Date range
	From        time.Time
	To          time.Time
	Granularity Granularity

	// Filters
	ZoneIDs      []uuid.UUID
	PartnerIDs   []uuid.UUID
	UserIDs      []uuid.UUID
	DriverIDs    []uuid.UUID
	ServiceTypes []string
	Tags         []string

	// Additional dimensions
	GroupBy []string // "zone", "service_type", "driver", "partner"

	// Scheduling
	IsScheduled bool
	CronExpr    string // "" = one-time
	NextRunAt   *time.Time

	// Output
	Status    ReportStatus
	OutputURL string // S3 URL once generated
	ErrorMsg  string
	FileSize  int64

	RequestedBy uuid.UUID
	CreatedAt   time.Time
	UpdatedAt   time.Time
	CompletedAt *time.Time
}

func NewReportRequest(
	reportType ReportType,
	format ExportFormat,
	title string,
	from, to time.Time,
	gran Granularity,
	requestedBy uuid.UUID,
) (*ReportRequest, error) {
	if to.Before(from) {
		return nil, apperrors.ValidationError("date_range", "end date must be after start date")
	}
	maxRange := 366 * 24 * time.Hour
	if to.Sub(from) > maxRange {
		return nil, apperrors.ValidationError("date_range", "report range cannot exceed 1 year")
	}
	return &ReportRequest{
		ID:          uuid.New(),
		Type:        reportType,
		Format:      format,
		Title:       title,
		From:        from,
		To:          to,
		Granularity: gran,
		Status:      ReportPending,
		RequestedBy: requestedBy,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}, nil
}

func (r *ReportRequest) MarkProcessing() {
	r.Status = ReportProcessing
	r.UpdatedAt = time.Now().UTC()
}

func (r *ReportRequest) MarkReady(outputURL string, fileSize int64) {
	now := time.Now().UTC()
	r.Status = ReportReady
	r.OutputURL = outputURL
	r.FileSize = fileSize
	r.CompletedAt = &now
	r.UpdatedAt = now
}

func (r *ReportRequest) MarkFailed(reason string) {
	r.Status = ReportFailed
	r.ErrorMsg = reason
	r.UpdatedAt = time.Now().UTC()
}

// ─── Report Column Definition ─────────────────────────────────────────────────

type ColumnType string

const (
	ColText     ColumnType = "text"
	ColNumber   ColumnType = "number"
	ColCurrency ColumnType = "currency"
	ColPercent  ColumnType = "percent"
	ColDate     ColumnType = "date"
	ColBadge    ColumnType = "badge" // colored status badge in Excel
)

type Column struct {
	Key      string
	Label    string
	Type     ColumnType
	Width    int // Excel column width
	Bold     bool
	Sortable bool
}

// ReportSchema defines the columns and metadata for each report type.
var ReportSchemas = map[ReportType][]Column{
	ReportRevenue: {
		{Key: "period", Label: "Period", Type: ColDate, Width: 20},
		{Key: "total_revenue", Label: "Total Revenue", Type: ColCurrency, Width: 18, Bold: true},
		{Key: "platform_revenue", Label: "Platform Revenue", Type: ColCurrency, Width: 18},
		{Key: "driver_earnings", Label: "Driver Earnings", Type: ColCurrency, Width: 18},
		{Key: "trip_count", Label: "Trips", Type: ColNumber, Width: 12},
		{Key: "avg_fare", Label: "Avg Fare", Type: ColCurrency, Width: 14},
		{Key: "discount_given", Label: "Discount Given", Type: ColCurrency, Width: 16},
		{Key: "net_revenue", Label: "Net Revenue", Type: ColCurrency, Width: 16, Bold: true},
		{Key: "zone", Label: "Zone", Type: ColText, Width: 16},
	},
	ReportDriverPerf: {
		{Key: "driver_id", Label: "Driver ID", Type: ColText, Width: 30},
		{Key: "driver_name", Label: "Name", Type: ColText, Width: 24},
		{Key: "trips_completed", Label: "Trips", Type: ColNumber, Width: 12},
		{Key: "earnings", Label: "Earnings", Type: ColCurrency, Width: 16},
		{Key: "rating", Label: "Rating", Type: ColNumber, Width: 10},
		{Key: "acceptance_rate", Label: "Acceptance %", Type: ColPercent, Width: 16},
		{Key: "cancellation_rate", Label: "Cancel %", Type: ColPercent, Width: 14},
		{Key: "online_hours", Label: "Online Hours", Type: ColNumber, Width: 14},
		{Key: "status", Label: "Status", Type: ColBadge, Width: 14},
	},
	ReportCouponUsage: {
		{Key: "coupon_code", Label: "Code", Type: ColText, Width: 18},
		{Key: "coupon_name", Label: "Name", Type: ColText, Width: 24},
		{Key: "type", Label: "Type", Type: ColBadge, Width: 14},
		{Key: "issued", Label: "Issued", Type: ColNumber, Width: 12},
		{Key: "redeemed", Label: "Redeemed", Type: ColNumber, Width: 12},
		{Key: "redemption_rate", Label: "Redemption %", Type: ColPercent, Width: 16},
		{Key: "total_discount", Label: "Total Discount", Type: ColCurrency, Width: 16},
		{Key: "revenue_uplift", Label: "Revenue Uplift", Type: ColCurrency, Width: 16},
		{Key: "roi", Label: "ROI %", Type: ColPercent, Width: 10},
	},
}

// ─── Row Data ─────────────────────────────────────────────────────────────────

// ReportRow is a generic row — values keyed by Column.Key.
type ReportRow map[string]any

// ReportData is the in-memory report dataset.
type ReportData struct {
	Request     *ReportRequest
	Schema      []Column
	Rows        []ReportRow
	Totals      ReportRow // summary/footer row
	GeneratedAt time.Time
	RowCount    int
}

func NewReportData(req *ReportRequest) *ReportData {
	schema := ReportSchemas[req.Type]
	return &ReportData{
		Request:     req,
		Schema:      schema,
		Rows:        make([]ReportRow, 0),
		GeneratedAt: time.Now().UTC(),
	}
}

func (rd *ReportData) AddRow(row ReportRow) {
	rd.Rows = append(rd.Rows, row)
	rd.RowCount++
}

func (rd *ReportData) SetTotals(totals ReportRow) {
	rd.Totals = totals
}
