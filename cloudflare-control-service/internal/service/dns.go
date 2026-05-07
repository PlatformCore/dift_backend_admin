package service

import (
	"context"
	"fmt"

	cf "github.com/cloudflare/cloudflare-go"
	"github.com/rs/zerolog/log"

	cfc "github.com/org/cloudflare-control-service/integration/cloudflare"
	"github.com/org/cloudflare-control-service/internal/adapter/outbound/repository"
	"github.com/org/cloudflare-control-service/internal/models"
)

type DNSService struct {
	client *cfc.Client
	repo   *repository.DNSRepository
	cache  CacheService
	audit  *AuditService
}

func NewDNSService(client *cfc.Client, repo *repository.DNSRepository, cache CacheService, audit *AuditService) *DNSService {
	return &DNSService{client: client, repo: repo, cache: cache, audit: audit}
}

// ListRecords returns all DNS records for a zone (cache-first)
func (s *DNSService) ListRecords(ctx context.Context, zoneID string) ([]*models.DNSRecord, error) {
	cacheKey := fmt.Sprintf("dns:records:%s", zoneID)

	if cached, err := s.cache.Get(ctx, cacheKey); err == nil {
		if records, ok := cached.([]*models.DNSRecord); ok {
			return records, nil
		}
	}

	raw, err, _ := s.client.Do(cacheKey, func() (interface{}, error) {
		recs, _, err := s.client.API().ListDNSRecords(ctx, cf.ZoneIdentifier(zoneID), cf.ListDNSRecordsParams{})
		return recs, err
	})
	if err != nil {
		return nil, fmt.Errorf("list dns records: %w", err)
	}

	cfRecords := raw.([]cf.DNSRecord)
	records := make([]*models.DNSRecord, 0, len(cfRecords))
	for _, r := range cfRecords {
		records = append(records, mapCFDNSRecord(r, zoneID))
	}

	_ = s.cache.Set(ctx, cacheKey, records)
	return records, nil
}

// GetRecord returns a single DNS record
func (s *DNSService) GetRecord(ctx context.Context, zoneID, recordID string) (*models.DNSRecord, error) {
	r, err := s.client.API().GetDNSRecord(ctx, cf.ZoneIdentifier(zoneID), recordID)
	if err != nil {
		return nil, fmt.Errorf("get dns record: %w", err)
	}
	return mapCFDNSRecord(r, zoneID), nil
}

// CreateRecord creates a new DNS record
func (s *DNSService) CreateRecord(ctx context.Context, zoneID string, params *CreateDNSParams, actor Actor) (*models.DNSRecord, error) {
	rec, err := s.client.API().CreateDNSRecord(ctx, cf.ZoneIdentifier(zoneID), cf.CreateDNSRecordParams{
		Type:    params.Type,
		Name:    params.Name,
		Content: params.Content,
		TTL:     params.TTL,
		Proxied: &params.Proxied,
		Comment: params.Comment,
	})
	if err != nil {
		return nil, fmt.Errorf("create dns record: %w", err)
	}

	record := mapCFDNSRecord(rec, zoneID)
	s.invalidateCache(ctx, zoneID)

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "dns",
		Action:     "create",
		Resource:   "dns_record",
		ResourceID: rec.ID,
		Actor:      actor,
		ZoneID:     zoneID,
		After:      record,
		Status:     "success",
	})

	log.Info().Str("zone", zoneID).Str("type", rec.Type).Str("name", rec.Name).Msg("DNS record created")
	return record, nil
}

// UpdateRecord updates an existing DNS record
func (s *DNSService) UpdateRecord(ctx context.Context, zoneID, recordID string, params *UpdateDNSParams, actor Actor) (*models.DNSRecord, error) {
	before, _ := s.GetRecord(ctx, zoneID, recordID)

	rec, err := s.client.API().UpdateDNSRecord(ctx, cf.ZoneIdentifier(zoneID), cf.UpdateDNSRecordParams{
		ID:      recordID,
		Type:    params.Type,
		Name:    params.Name,
		Content: params.Content,
		TTL:     params.TTL,
		Proxied: &params.Proxied,
		Comment: params.Comment,
	})
	if err != nil {
		return nil, fmt.Errorf("update dns record: %w", err)
	}

	record := mapCFDNSRecord(rec, zoneID)
	s.invalidateCache(ctx, zoneID)

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "dns",
		Action:     "update",
		Resource:   "dns_record",
		ResourceID: recordID,
		Actor:      actor,
		ZoneID:     zoneID,
		Before:     before,
		After:      record,
		Status:     "success",
	})

	return record, nil
}

// DeleteRecord deletes a DNS record
func (s *DNSService) DeleteRecord(ctx context.Context, zoneID, recordID string, actor Actor) error {
	before, _ := s.GetRecord(ctx, zoneID, recordID)

	if err := s.client.API().DeleteDNSRecord(ctx, cf.ZoneIdentifier(zoneID), recordID); err != nil {
		return fmt.Errorf("delete dns record: %w", err)
	}

	s.invalidateCache(ctx, zoneID)

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "dns",
		Action:     "delete",
		Resource:   "dns_record",
		ResourceID: recordID,
		Actor:      actor,
		ZoneID:     zoneID,
		Before:     before,
		Status:     "success",
	})

	return nil
}

// BulkCreateRecords creates multiple DNS records concurrently
func (s *DNSService) BulkCreateRecords(ctx context.Context, zoneID string, params []*CreateDNSParams, actor Actor) ([]*models.DNSRecord, []error) {
	type result struct {
		idx    int
		record *models.DNSRecord
		err    error
	}

	ch := make(chan result, len(params))
	sem := make(chan struct{}, 5) // max 5 concurrent CF API calls

	for i, p := range params {
		go func(idx int, p *CreateDNSParams) {
			sem <- struct{}{}
			defer func() { <-sem }()
			rec, err := s.CreateRecord(ctx, zoneID, p, actor)
			ch <- result{idx: idx, record: rec, err: err}
		}(i, p)
	}

	records := make([]*models.DNSRecord, len(params))
	errs := make([]error, len(params))

	for range params {
		r := <-ch
		records[r.idx] = r.record
		errs[r.idx] = r.err
	}

	return records, errs
}

// ImportZoneFile imports a BIND-format zone file
func (s *DNSService) ImportZoneFile(ctx context.Context, zoneID, content string, actor Actor) (*DNSImportResult, error) {
	result, err := s.client.API().ImportDNSRecords(ctx, cf.ZoneIdentifier(zoneID), cf.ImportDNSRecordsParams{
		FileContent: content,
		Proxied:     false,
	})
	if err != nil {
		return nil, fmt.Errorf("import zone file: %w", err)
	}

	s.invalidateCache(ctx, zoneID)

	go s.audit.Log(context.Background(), AuditEntry{
		Service:  "dns",
		Action:   "import",
		Resource: "zone_file",
		Actor:    actor,
		ZoneID:   zoneID,
		Status:   "success",
	})

	return &DNSImportResult{
		TotalRecords:   result.TotalRecordsParsed,
		RecordsAdded:   result.RecordsAdded,
		RecordsSkipped: result.RecordsFailed,
	}, nil
}

func (s *DNSService) invalidateCache(ctx context.Context, zoneID string) {
	_ = s.cache.Delete(ctx, fmt.Sprintf("dns:records:%s", zoneID))
}

// ─── Mappers ─────────────────────────────────────────────────────────────────

func mapCFDNSRecord(r cf.DNSRecord, zoneID string) *models.DNSRecord {
	rec := &models.DNSRecord{
		ZoneID:     zoneID,
		CFRecordID: r.ID,
		Type:       r.Type,
		Name:       r.Name,
		Content:    r.Content,
		TTL:        r.TTL,
		Comment:    r.Comment,
	}
	if r.Proxied != nil {
		rec.Proxied = *r.Proxied
	}
	if r.Priority != nil {
		p := *r.Priority
		rec.Priority = &p
	}
	return rec
}

// ─── DTOs ────────────────────────────────────────────────────────────────────

type CreateDNSParams struct {
	Type    string `json:"type" binding:"required"`
	Name    string `json:"name" binding:"required"`
	Content string `json:"content" binding:"required"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
	Comment string `json:"comment"`
}

type UpdateDNSParams struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
	Comment string `json:"comment"`
}

type DNSImportResult struct {
	TotalRecords   int `json:"total_records"`
	RecordsAdded   int `json:"records_added"`
	RecordsSkipped int `json:"records_skipped"`
}
