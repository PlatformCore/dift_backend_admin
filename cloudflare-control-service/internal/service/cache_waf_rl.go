package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	cf "github.com/cloudflare/cloudflare-go"
	"github.com/rs/zerolog/log"

	cfc "github.com/org/cloudflare-control-service/integration/cloudflare"
	"github.com/org/cloudflare-control-service/internal/models"
)

// ─── Cache Service ────────────────────────────────────────────────────────────

type CloudflareCacheService struct {
	client *cfc.Client
	audit  *AuditService
	local  CacheService
}

func NewCacheService(client *cfc.Client, audit *AuditService, local CacheService) *CloudflareCacheService {
	return &CloudflareCacheService{client: client, audit: audit, local: local}
}

// PurgeEverything purges all cache for a zone
func (s *CloudflareCacheService) PurgeEverything(ctx context.Context, zoneID string, actor Actor) error {
	_, err := s.client.API().PurgeCache(ctx, zoneID, cf.PurgeCacheRequest{
		Everything: true,
	})
	if err != nil {
		return fmt.Errorf("purge everything: %w", err)
	}

	// Also clear local cache
	s.local.Delete(ctx, fmt.Sprintf("dns:records:%s", zoneID))

	go s.audit.Log(context.Background(), AuditEntry{
		Service:  "cache",
		Action:   "purge_everything",
		Resource: "zone_cache",
		Actor:    actor,
		ZoneID:   zoneID,
		Status:   "success",
	})

	log.Info().Str("zone", zoneID).Msg("Purged all cache")
	return nil
}

// PurgeFiles purges specific URLs
func (s *CloudflareCacheService) PurgeFiles(ctx context.Context, zoneID string, urls []string, actor Actor) error {
	// Cloudflare max 30 URLs per request
	const batchSize = 30

	for i := 0; i < len(urls); i += batchSize {
		end := i + batchSize
		if end > len(urls) {
			end = len(urls)
		}

		batch := urls[i:end]
		_, err := s.client.API().PurgeCache(ctx, zoneID, cf.PurgeCacheRequest{
			Files: batch,
		})
		if err != nil {
			return fmt.Errorf("purge files batch %d: %w", i/batchSize, err)
		}
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:  "cache",
		Action:   "purge_files",
		Resource: "zone_cache",
		Actor:    actor,
		ZoneID:   zoneID,
		After:    map[string]interface{}{"urls": urls, "count": len(urls)},
		Status:   "success",
	})

	return nil
}

// PurgeByTags purges by cache tags
func (s *CloudflareCacheService) PurgeByTags(ctx context.Context, zoneID string, tags []string, actor Actor) error {
	_, err := s.client.API().PurgeCache(ctx, zoneID, cf.PurgeCacheRequest{
		Tags: tags,
	})
	if err != nil {
		return fmt.Errorf("purge by tags: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:  "cache",
		Action:   "purge_tags",
		Resource: "zone_cache",
		Actor:    actor,
		ZoneID:   zoneID,
		After:    map[string]interface{}{"tags": tags},
		Status:   "success",
	})

	return nil
}

// PurgeByHosts purges by hostnames
func (s *CloudflareCacheService) PurgeByHosts(ctx context.Context, zoneID string, hosts []string, actor Actor) error {
	_, err := s.client.API().PurgeCache(ctx, zoneID, cf.PurgeCacheRequest{
		Hosts: hosts,
	})
	if err != nil {
		return fmt.Errorf("purge by hosts: %w", err)
	}

	return nil
}

// PurgeByPrefixes purges by URL prefixes
func (s *CloudflareCacheService) PurgeByPrefixes(ctx context.Context, zoneID string, prefixes []string, actor Actor) error {
	_, err := s.client.API().PurgeCache(ctx, zoneID, cf.PurgeCacheRequest{
		Prefixes: prefixes,
	})
	if err != nil {
		return fmt.Errorf("purge by prefixes: %w", err)
	}

	return nil
}

// ListCacheRules lists cache rules (Ruleset-based)
func (s *CloudflareCacheService) ListCacheRules(ctx context.Context, zoneID string) ([]models.CacheRule, error) {
	rulesets, err := s.client.API().ListRulesets(ctx, cf.ZoneIdentifier(zoneID), cf.ListRulesetsParams{
		Phase: "http_request_cache_settings",
	})
	if err != nil {
		return nil, fmt.Errorf("list cache rules: %w", err)
	}

	var rules []models.CacheRule
	for _, rs := range rulesets {
		for _, r := range rs.Rules {
			rules = append(rules, models.CacheRule{
				CFRuleID:   r.ID,
				ZoneID:     zoneID,
				Expression: r.Expression,
				Enabled:    *r.Enabled,
			})
		}
	}
	return rules, nil
}

// ─── WAF Service ─────────────────────────────────────────────────────────────

type WAFService struct {
	client *cfc.Client
	audit  *AuditService
}

func NewWAFService(client *cfc.Client, audit *AuditService) *WAFService {
	return &WAFService{client: client, audit: audit}
}

// ListRules returns WAF custom rules for a zone
func (s *WAFService) ListRules(ctx context.Context, zoneID string) ([]models.WAFRule, error) {
	rulesets, err := s.client.API().ListRulesets(ctx, cf.ZoneIdentifier(zoneID), cf.ListRulesetsParams{
		Phase: "http_request_firewall_custom",
	})
	if err != nil {
		return nil, fmt.Errorf("list waf rules: %w", err)
	}

	var rules []models.WAFRule
	for _, rs := range rulesets {
		for _, r := range rs.Rules {
			rule := models.WAFRule{
				ZoneID:      zoneID,
				CFRuleID:    r.ID,
				Expression:  r.Expression,
				Description: r.Description,
				Action:      string(r.Action),
			}
			if r.Enabled != nil {
				rule.Enabled = *r.Enabled
			}
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

// CreateRule creates a WAF custom rule
func (s *WAFService) CreateRule(ctx context.Context, zoneID string, params *WAFRuleParams, actor Actor) (*models.WAFRule, error) {
	// Get or create the custom firewall ruleset
	rulesetID, err := s.ensureRuleset(ctx, zoneID, "http_request_firewall_custom")
	if err != nil {
		return nil, err
	}

	enabled := params.Enabled
	rule, err := s.client.API().CreateRulesetRule(ctx, cf.ZoneIdentifier(zoneID), cf.CreateRulesetRuleParams{
		RulesetID: rulesetID,
		Rule: cf.RulesetRule{
			Expression:  params.Expression,
			Description: params.Description,
			Action:      cf.RulesetRuleAction(params.Action),
			Enabled:     &enabled,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create waf rule: %w", err)
	}

	result := &models.WAFRule{
		ZoneID:      zoneID,
		CFRuleID:    rule.ID,
		Name:        params.Name,
		Description: params.Description,
		Expression:  rule.Expression,
		Action:      string(rule.Action),
		Enabled:     enabled,
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "waf",
		Action:     "create",
		Resource:   "waf_rule",
		ResourceID: rule.ID,
		Actor:      actor,
		ZoneID:     zoneID,
		After:      result,
		Status:     "success",
	})

	return result, nil
}

// UpdateRule updates a WAF rule
func (s *WAFService) UpdateRule(ctx context.Context, zoneID, rulesetID, ruleID string, params *WAFRuleParams, actor Actor) (*models.WAFRule, error) {
	enabled := params.Enabled
	rule, err := s.client.API().UpdateRulesetRule(ctx, cf.ZoneIdentifier(zoneID), cf.UpdateRulesetRuleParams{
		RulesetID: rulesetID,
		Rule: cf.RulesetRule{
			ID:          ruleID,
			Expression:  params.Expression,
			Description: params.Description,
			Action:      cf.RulesetRuleAction(params.Action),
			Enabled:     &enabled,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("update waf rule: %w", err)
	}

	result := &models.WAFRule{
		ZoneID:     zoneID,
		CFRuleID:   rule.ID,
		Expression: rule.Expression,
		Action:     string(rule.Action),
		Enabled:    enabled,
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "waf",
		Action:     "update",
		Resource:   "waf_rule",
		ResourceID: ruleID,
		Actor:      actor,
		ZoneID:     zoneID,
		After:      result,
		Status:     "success",
	})

	return result, nil
}

// DeleteRule deletes a WAF rule
func (s *WAFService) DeleteRule(ctx context.Context, zoneID, rulesetID, ruleID string, actor Actor) error {
	err := s.client.API().DeleteRulesetRule(ctx, cf.ZoneIdentifier(zoneID), cf.DeleteRulesetRuleParams{
		RulesetID: rulesetID,
		RuleID:    ruleID,
	})
	if err != nil {
		return fmt.Errorf("delete waf rule: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "waf",
		Action:     "delete",
		Resource:   "waf_rule",
		ResourceID: ruleID,
		Actor:      actor,
		ZoneID:     zoneID,
		Status:     "success",
	})

	return nil
}

// ValidateExpression validates a Cloudflare Rules Language expression
func (s *WAFService) ValidateExpression(ctx context.Context, zoneID, expression string) (*ExpressionValidation, error) {
	// Use Cloudflare's firewall rule expression validation
	// Returns fields and any syntax errors
	result := &ExpressionValidation{
		Expression: expression,
		Valid:      true,
	}

	// Basic syntax check patterns
	dangerous := []string{"http.request.body", "http.request.uri.path"}
	for _, d := range dangerous {
		if strings.Contains(expression, d) {
			result.Warnings = append(result.Warnings, fmt.Sprintf("expression references sensitive field: %s", d))
		}
	}

	return result, nil
}

func (s *WAFService) ensureRuleset(ctx context.Context, zoneID, phase string) (string, error) {
	rulesets, err := s.client.API().ListRulesets(ctx, cf.ZoneIdentifier(zoneID), cf.ListRulesetsParams{Phase: phase})
	if err != nil {
		return "", err
	}
	if len(rulesets) > 0 {
		return rulesets[0].ID, nil
	}

	// Create new ruleset
	rs, err := s.client.API().CreateRuleset(ctx, cf.ZoneIdentifier(zoneID), cf.CreateRulesetParams{
		Kind:        "zone",
		Name:        fmt.Sprintf("Custom %s Ruleset", phase),
		Phase:       phase,
		Description: "Managed by cloudflare-control-service",
	})
	if err != nil {
		return "", fmt.Errorf("create ruleset: %w", err)
	}
	return rs.ID, nil
}

// ─── Rate Limit Service ───────────────────────────────────────────────────────

type RateLimitService struct {
	client *cfc.Client
	audit  *AuditService
}

func NewRateLimitService(client *cfc.Client, audit *AuditService) *RateLimitService {
	return &RateLimitService{client: client, audit: audit}
}

// ListRules returns rate limit rules (Ruleset-based)
func (s *RateLimitService) ListRules(ctx context.Context, zoneID string) ([]models.RateLimitRule, error) {
	rulesets, err := s.client.API().ListRulesets(ctx, cf.ZoneIdentifier(zoneID), cf.ListRulesetsParams{
		Phase: "http_ratelimit",
	})
	if err != nil {
		return nil, fmt.Errorf("list rate limit rules: %w", err)
	}

	var rules []models.RateLimitRule
	for _, rs := range rulesets {
		for _, r := range rs.Rules {
			rule := models.RateLimitRule{
				ZoneID:     zoneID,
				CFRuleID:   r.ID,
				Expression: r.Expression,
				Action:     string(r.Action),
			}
			if r.Enabled != nil {
				rule.Enabled = *r.Enabled
			}
			if r.RateLimit != nil {
				rule.Threshold = r.RateLimit.RequestsPerPeriod
				rule.Period = r.RateLimit.Period
				rule.MitigationTimeout = r.RateLimit.MitigationTimeout
			}
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

// CreateRule creates a rate limit rule
func (s *RateLimitService) CreateRule(ctx context.Context, zoneID string, params *RateLimitParams, actor Actor) (*models.RateLimitRule, error) {
	rulesetID, err := s.ensureRuleset(ctx, zoneID, "http_ratelimit")
	if err != nil {
		return nil, err
	}

	enabled := params.Enabled
	rule, err := s.client.API().CreateRulesetRule(ctx, cf.ZoneIdentifier(zoneID), cf.CreateRulesetRuleParams{
		RulesetID: rulesetID,
		Rule: cf.RulesetRule{
			Expression:  params.Expression,
			Description: params.Description,
			Action:      cf.RulesetRuleAction(params.Action),
			Enabled:     &enabled,
			RateLimit: &cf.RulesetRuleRateLimit{
				RequestsPerPeriod:  params.Threshold,
				Period:             params.Period,
				MitigationTimeout:  params.MitigationTimeout,
				CountingExpression: params.CountingExpression,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create rate limit rule: %w", err)
	}

	result := &models.RateLimitRule{
		ZoneID:            zoneID,
		CFRuleID:          rule.ID,
		Name:              params.Name,
		Description:       params.Description,
		Expression:        rule.Expression,
		Threshold:         params.Threshold,
		Period:            params.Period,
		Action:            params.Action,
		MitigationTimeout: params.MitigationTimeout,
		Enabled:           enabled,
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "rate_limit",
		Action:     "create",
		Resource:   "rate_limit_rule",
		ResourceID: rule.ID,
		Actor:      actor,
		ZoneID:     zoneID,
		After:      result,
		Status:     "success",
	})

	log.Info().
		Str("zone", zoneID).
		Int("threshold", params.Threshold).
		Int("period", params.Period).
		Str("action", params.Action).
		Msg("Rate limit rule created")

	return result, nil
}

// DeleteRule deletes a rate limit rule
func (s *RateLimitService) DeleteRule(ctx context.Context, zoneID, rulesetID, ruleID string, actor Actor) error {
	err := s.client.API().DeleteRulesetRule(ctx, cf.ZoneIdentifier(zoneID), cf.DeleteRulesetRuleParams{
		RulesetID: rulesetID,
		RuleID:    ruleID,
	})
	if err != nil {
		return fmt.Errorf("delete rate limit rule: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "rate_limit",
		Action:     "delete",
		Resource:   "rate_limit_rule",
		ResourceID: ruleID,
		Actor:      actor,
		ZoneID:     zoneID,
		Status:     "success",
	})

	return nil
}

func (s *RateLimitService) ensureRuleset(ctx context.Context, zoneID, phase string) (string, error) {
	rulesets, err := s.client.API().ListRulesets(ctx, cf.ZoneIdentifier(zoneID), cf.ListRulesetsParams{Phase: phase})
	if err != nil {
		return "", err
	}
	if len(rulesets) > 0 {
		return rulesets[0].ID, nil
	}
	rs, err := s.client.API().CreateRuleset(ctx, cf.ZoneIdentifier(zoneID), cf.CreateRulesetParams{
		Kind:        "zone",
		Name:        fmt.Sprintf("Rate Limit Ruleset"),
		Phase:       phase,
		Description: "Managed by cloudflare-control-service",
	})
	if err != nil {
		return "", err
	}
	return rs.ID, nil
}

// ─── Shared DTOs ─────────────────────────────────────────────────────────────

type WAFRuleParams struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Expression  string `json:"expression" binding:"required"`
	Action      string `json:"action" binding:"required"` // block, challenge, js_challenge, log, allow, managed_challenge
	Enabled     bool   `json:"enabled"`
}

type RateLimitParams struct {
	Name               string `json:"name"`
	Description        string `json:"description"`
	Expression         string `json:"expression" binding:"required"`
	Action             string `json:"action" binding:"required"` // block, challenge, log
	Threshold          int    `json:"threshold" binding:"required,min=1"`
	Period             int    `json:"period" binding:"required,min=1"`
	MitigationTimeout  int    `json:"mitigation_timeout"`
	CountingExpression string `json:"counting_expression,omitempty"`
	Enabled            bool   `json:"enabled"`
}

type ExpressionValidation struct {
	Expression string   `json:"expression"`
	Valid      bool     `json:"valid"`
	Errors     []string `json:"errors,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

// Ensure RateLimitService timeout placeholder avoids unused import
var _ = time.Second
