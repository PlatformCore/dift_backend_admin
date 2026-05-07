package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type ControlPlaneAdapter struct {
	client      *http.Client
	adminSecret string
}

func NewControlPlaneAdapter(adminSecret string) *ControlPlaneAdapter {
	return &ControlPlaneAdapter{
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
		adminSecret: adminSecret,
	}
}

type ExecuteRequest struct {
	Service        string         `json:"service"`
	BaseURL        string         `json:"base_url"`
	IdempotencyKey string         `json:"idempotency_key"`
	Action         string         `json:"action"`
	Payload        map[string]any `json:"payload"`
}

type ExecuteResponse struct {
	Service    string         `json:"service"`
	StatusCode int            `json:"status_code"`
	Data       map[string]any `json:"data"`
	RawBody    string         `json:"raw_body"`
}

type ProbeResponse struct {
	Service    string `json:"service"`
	URL        string `json:"url"`
	StatusCode int    `json:"status_code"`
	Healthy    bool   `json:"healthy"`
	Error      string `json:"error,omitempty"`
}

func (a *ControlPlaneAdapter) Execute(ctx context.Context, req ExecuteRequest) (*ExecuteResponse, error) {
	target := strings.TrimRight(req.BaseURL, "/") + "/internal/admin/control"
	body := map[string]any{
		"action": req.Action,
	}
	for k, v := range req.Payload {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if req.IdempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	}
	if a.adminSecret != "" {
		httpReq.Header.Set("X-Admin-Secret", a.adminSecret)
		httpReq.Header.Set("X-Admin-Token", a.adminSecret)
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("service=%s call failed: %w", req.Service, err)
	}
	defer resp.Body.Close()
	respRaw, _ := io.ReadAll(resp.Body)
	out := &ExecuteResponse{
		Service:    req.Service,
		StatusCode: resp.StatusCode,
		RawBody:    string(respRaw),
	}
	_ = json.Unmarshal(respRaw, &out.Data)
	return out, nil
}

func (a *ControlPlaneAdapter) Probe(ctx context.Context, service, baseURL string) ProbeResponse {
	for _, path := range []string{"/health", "/healthz"} {
		target := strings.TrimRight(baseURL, "/") + path
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return ProbeResponse{Service: service, URL: target, Healthy: false, Error: err.Error()}
		}
		resp, err := a.client.Do(httpReq)
		if err != nil {
			if path == "/healthz" {
				return ProbeResponse{Service: service, URL: target, Healthy: false, Error: err.Error()}
			}
			continue
		}
		defer resp.Body.Close()
		return ProbeResponse{
			Service:    service,
			URL:        target,
			StatusCode: resp.StatusCode,
			Healthy:    resp.StatusCode >= 200 && resp.StatusCode < 300,
		}
	}
	return ProbeResponse{Service: service, URL: strings.TrimRight(baseURL, "/") + "/healthz", Healthy: false, Error: "probe failed"}
}
