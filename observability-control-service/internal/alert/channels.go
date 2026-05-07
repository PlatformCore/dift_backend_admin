package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/smtp"
	"strings"
	"time"

	"github.com/observability-control/internal/config"
	"go.uber.org/zap"
)

// ── HTTP client shared across channels ──────────────────────────────────────

var httpClient = &http.Client{Timeout: 15 * time.Second}

func postJSON(ctx context.Context, url string, payload any, headers map[string]string) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("http post: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	return nil
}

// ── Slack ────────────────────────────────────────────────────────────────────

type SlackChannel struct {
	cfg config.SlackConfig
	log *zap.Logger
}

func NewSlackChannel(cfg config.SlackConfig, log *zap.Logger) *SlackChannel {
	return &SlackChannel{cfg: cfg, log: log}
}

func (s *SlackChannel) Name() string { return "slack" }

func (s *SlackChannel) Send(ctx context.Context, group *AlertGroup) error {
	var blocks []map[string]any

	// Header block
	blocks = append(blocks, map[string]any{
		"type": "header",
		"text": map[string]any{
			"type": "plain_text",
			"text": fmt.Sprintf("%s [%d alerts]", s.icon(group), len(group.Alerts)),
		},
	})

	for _, a := range group.Alerts {
		emoji := ":red_circle:"
		if a.State == StateResolved {
			emoji = ":white_check_mark:"
		} else if a.Severity == SeverityWarning {
			emoji = ":warning:"
		}

		blocks = append(blocks, map[string]any{
			"type": "section",
			"fields": []map[string]any{
				{"type": "mrkdwn", "text": fmt.Sprintf("*Alert:*\n%s %s", emoji, a.Name)},
				{"type": "mrkdwn", "text": fmt.Sprintf("*Severity:*\n%s", a.Severity)},
				{"type": "mrkdwn", "text": fmt.Sprintf("*State:*\n%s", a.State)},
				{"type": "mrkdwn", "text": fmt.Sprintf("*Tenant:*\n%s", a.TenantID)},
			},
		})

		if desc, ok := a.Annotations["description"]; ok {
			blocks = append(blocks, map[string]any{
				"type": "context",
				"elements": []map[string]any{
					{"type": "mrkdwn", "text": desc},
				},
			})
		}
		blocks = append(blocks, map[string]any{"type": "divider"})
	}

	payload := map[string]any{
		"channel":    s.cfg.Channel,
		"icon_emoji": s.cfg.IconEmoji,
		"username":   "OCS Alert",
		"blocks":     blocks,
	}
	return postJSON(ctx, s.cfg.WebhookURL, payload, nil)
}

func (s *SlackChannel) icon(g *AlertGroup) string {
	for _, a := range g.Alerts {
		if a.Severity == SeverityCritical && a.State == StateFiring {
			return "🔴 CRITICAL"
		}
	}
	return "⚠️  WARNING"
}

// ── PagerDuty ────────────────────────────────────────────────────────────────

type PagerDutyChannel struct {
	cfg config.PagerDutyConfig
	log *zap.Logger
}

func NewPagerDutyChannel(cfg config.PagerDutyConfig, log *zap.Logger) *PagerDutyChannel {
	return &PagerDutyChannel{cfg: cfg, log: log}
}

func (p *PagerDutyChannel) Name() string { return "pagerduty" }

func (p *PagerDutyChannel) Send(ctx context.Context, group *AlertGroup) error {
	const eventsAPI = "https://events.pagerduty.com/v2/enqueue"

	for _, a := range group.Alerts {
		action := "trigger"
		if a.State == StateResolved {
			action = "resolve"
		}

		payload := map[string]any{
			"routing_key":  p.cfg.RoutingKey,
			"event_action": action,
			"dedup_key":    a.Fingerprint,
			"payload": map[string]any{
				"summary":   fmt.Sprintf("[%s] %s", strings.ToUpper(string(a.Severity)), a.Name),
				"source":    a.TenantID,
				"severity":  mapPDSeverity(a.Severity),
				"timestamp": a.StartsAt.Format(time.RFC3339),
				"custom_details": map[string]any{
					"labels":      a.Labels,
					"annotations": a.Annotations,
				},
			},
			"client":     "observability-control-service",
			"client_url": a.GeneratorURL,
		}

		if err := postJSON(ctx, eventsAPI, payload, nil); err != nil {
			return fmt.Errorf("PagerDuty alert %q: %w", a.Name, err)
		}
	}
	return nil
}

func mapPDSeverity(s Severity) string {
	switch s {
	case SeverityCritical:
		return "critical"
	case SeverityWarning:
		return "warning"
	default:
		return "info"
	}
}

// ── OpsGenie ─────────────────────────────────────────────────────────────────

type OpsGenieChannel struct {
	cfg config.OpsGenieConfig
	log *zap.Logger
}

func NewOpsGenieChannel(cfg config.OpsGenieConfig, log *zap.Logger) *OpsGenieChannel {
	return &OpsGenieChannel{cfg: cfg, log: log}
}

func (o *OpsGenieChannel) Name() string { return "opsgenie" }

func (o *OpsGenieChannel) Send(ctx context.Context, group *AlertGroup) error {
	baseURL := "https://api.opsgenie.com"
	if o.cfg.Region == "eu" {
		baseURL = "https://api.eu.opsgenie.com"
	}

	headers := map[string]string{
		"Authorization": "GenieKey " + o.cfg.APIKey,
	}

	for _, a := range group.Alerts {
		if a.State == StateResolved {
			url := fmt.Sprintf("%s/v2/alerts/%s/close", baseURL, a.Fingerprint)
			payload := map[string]any{"note": "Resolved by OCS"}
			if err := postJSON(ctx, url, payload, headers); err != nil {
				return fmt.Errorf("OpsGenie close %q: %w", a.Name, err)
			}
			continue
		}

		payload := map[string]any{
			"message":     fmt.Sprintf("[%s] %s", strings.ToUpper(string(a.Severity)), a.Name),
			"alias":       a.Fingerprint,
			"description": a.Annotations["description"],
			"priority":    mapOGPriority(a.Severity),
			"source":      "observability-control-service",
			"tags":        []string{string(a.Severity), a.TenantID},
			"details":     a.Labels,
		}
		if err := postJSON(ctx, baseURL+"/v2/alerts", payload, headers); err != nil {
			return fmt.Errorf("OpsGenie create %q: %w", a.Name, err)
		}
	}
	return nil
}

func mapOGPriority(s Severity) string {
	switch s {
	case SeverityCritical:
		return "P1"
	case SeverityWarning:
		return "P3"
	default:
		return "P5"
	}
}

// ── Email ────────────────────────────────────────────────────────────────────

type EmailChannel struct {
	cfg config.EmailConfig
	log *zap.Logger
}

func NewEmailChannel(cfg config.EmailConfig, log *zap.Logger) *EmailChannel {
	return &EmailChannel{cfg: cfg, log: log}
}

func (e *EmailChannel) Name() string { return "email" }

func (e *EmailChannel) Send(_ context.Context, group *AlertGroup) error {
	var body strings.Builder
	body.WriteString("MIME-version: 1.0;\nContent-Type: text/html; charset=\"UTF-8\";\n\n")
	body.WriteString("<html><body>")
	body.WriteString(fmt.Sprintf("<h2>🚨 Alert Group: %s (%d alerts)</h2>", group.GroupKey, len(group.Alerts)))
	body.WriteString("<table border='1' cellpadding='8'>")
	body.WriteString("<tr><th>Name</th><th>Severity</th><th>State</th><th>Tenant</th><th>Started</th></tr>")

	for _, a := range group.Alerts {
		color := "#ff4444"
		if a.State == StateResolved {
			color = "#44bb44"
		} else if a.Severity == SeverityWarning {
			color = "#ffaa00"
		}
		body.WriteString(fmt.Sprintf(
			"<tr style='color:%s'><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>",
			color, a.Name, a.Severity, a.State, a.TenantID, a.StartsAt.Format(time.RFC3339),
		))
	}
	body.WriteString("</table></body></html>")

	subject := fmt.Sprintf("[OCS] %s", group.GroupKey)
	msg := "From: " + e.cfg.From + "\r\n" +
		"To: " + strings.Join(e.cfg.To, ",") + "\r\n" +
		"Subject: " + subject + "\r\n" + body.String()

	auth := smtp.PlainAuth("", e.cfg.Username, e.cfg.Password, e.cfg.SMTPHost)
	addr := fmt.Sprintf("%s:%d", e.cfg.SMTPHost, e.cfg.SMTPPort)
	return smtp.SendMail(addr, auth, e.cfg.From, e.cfg.To, []byte(msg))
}

// ── Webhook ──────────────────────────────────────────────────────────────────

type WebhookChannel struct {
	cfg config.WebhookConfig
	log *zap.Logger
}

func NewWebhookChannel(cfg config.WebhookConfig, log *zap.Logger) *WebhookChannel {
	return &WebhookChannel{cfg: cfg, log: log}
}

func (w *WebhookChannel) Name() string { return "webhook" }

func (w *WebhookChannel) Send(ctx context.Context, group *AlertGroup) error {
	payload := map[string]any{
		"group_key": group.GroupKey,
		"alerts":    group.Alerts,
		"sent_at":   time.Now().UTC(),
	}

	headers := map[string]string{}
	if w.cfg.Secret != "" {
		body, _ := json.Marshal(payload)
		sig := hmacSHA256(w.cfg.Secret, body)
		headers["X-OCS-Signature"] = sig
	}

	return postJSON(ctx, w.cfg.URL, payload, headers)
}

func hmacSHA256(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return fmt.Sprintf("sha256=%x", mac.Sum(nil))
}
