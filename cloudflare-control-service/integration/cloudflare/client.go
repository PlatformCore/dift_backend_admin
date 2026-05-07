package cloudflare

import (
	"context"
	"fmt"
	"net/http"
	"time"

	cf "github.com/cloudflare/cloudflare-go"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/singleflight"

	"github.com/org/cloudflare-control-service/config"
)

// Client wraps cloudflare-go with retry, timeout, and request coalescing
type Client struct {
	api *cf.API
	cfg *config.CloudflareConfig
	sfg singleflight.Group // coalesces identical concurrent reads
}

// NewClient creates an authenticated Cloudflare client
func NewClient(cfg *config.CloudflareConfig) (*Client, error) {
	httpClient := &http.Client{
		Timeout: cfg.RequestTimeout,
		Transport: &retryTransport{
			base:       http.DefaultTransport,
			maxRetries: cfg.RetryMax,
			retryDelay: cfg.RetryDelay,
		},
	}

	var (
		api *cf.API
		err error
	)

	// Prefer API token (scoped), fallback to Global API Key
	if cfg.APIToken != "" {
		api, err = cf.NewWithAPIToken(cfg.APIToken, cf.HTTPClient(httpClient))
	} else {
		api, err = cf.New(cfg.APIKey, cfg.Email, cf.HTTPClient(httpClient))
	}

	if err != nil {
		return nil, fmt.Errorf("cloudflare client init: %w", err)
	}

	return &Client{api: api, cfg: cfg}, nil
}

// API exposes the underlying cloudflare-go API (for services that need direct access)
func (c *Client) API() *cf.API { return c.api }

// AccountID returns configured account ID
func (c *Client) AccountID() string { return c.cfg.AccountID }

// ─── Singleflight read coalescing ────────────────────────────────────────────

// Do coalesces concurrent identical requests (same key) into one real call
func (c *Client) Do(key string, fn func() (interface{}, error)) (interface{}, error) {
	v, err, _ := c.sfg.Do(key, fn)
	return v, err
}

// ─── Retry Transport ─────────────────────────────────────────────────────────

type retryTransport struct {
	base       http.RoundTripper
	maxRetries int
	retryDelay time.Duration
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var (
		resp *http.Response
		err  error
	)

	for attempt := 0; attempt <= t.maxRetries; attempt++ {
		if attempt > 0 {
			delay := t.retryDelay * time.Duration(1<<uint(attempt-1)) // exponential backoff
			log.Debug().
				Int("attempt", attempt).
				Dur("delay", delay).
				Str("url", req.URL.String()).
				Msg("retrying cloudflare request")
			time.Sleep(delay)

			// Clone request for retry (body already read)
			req = req.Clone(req.Context())
		}

		resp, err = t.base.RoundTrip(req)
		if err != nil {
			if isContextError(err) {
				return nil, err // don't retry context errors
			}
			continue
		}

		// Retry on 429 (rate limit) and 5xx
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			resp.Body.Close()
			continue
		}

		return resp, nil
	}

	return resp, err
}

func isContextError(err error) bool {
	select {
	case <-context.Background().Done():
		return true
	default:
		return err == context.Canceled || err == context.DeadlineExceeded
	}
}
