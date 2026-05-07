// Package config loads all gateway configuration from environment variables.
// Convention: WHG_ prefix for all env vars.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config is the root configuration tree.
type Config struct {
	Server    ServerConfig
	NATS      NATSConfig
	Redis     RedisConfig
	RateLimit RateLimitConfig
	Tracing   TracingConfig
	Providers ProvidersConfig
}

type ServerConfig struct {
	Addr      string // default :8080
	AdminAddr string // default :9090 — never expose to internet
}

type NATSConfig struct {
	URL            string
	CredFile       string
	TLSCert        string
	TLSKey         string
	TLSCA          string
	StreamName     string
	MaxStreamBytes int64
	Replicas       int
	MaxReconnects  int
	ReconnectWait  time.Duration
	ConnectTimeout time.Duration
}

type RedisConfig struct {
	Addr              string
	Password          string
	DB                int
	IdempotencyWindow time.Duration
}

type RateLimitConfig struct {
	RequestsPerSecond float64
	Burst             int
}

type TracingConfig struct {
	OTLPEndpoint string // gRPC, e.g. "localhost:4317"
}

type ProvidersConfig struct {
	Cloudflare CloudflareConfig
	Payment    PaymentConfig
	Stripe     StripeConfig
	Omise      OmiseConfig
	LINE       LINEConfig
	GitHub     GitHubConfig
}

type CloudflareConfig struct {
	Enabled       bool
	WebhookSecret string
	AccountID     string
}

type PaymentConfig struct {
	Enabled    bool
	SigningKey string
	Gateway    string
}

type StripeConfig struct {
	Enabled       bool
	WebhookSecret string // starts with whsec_
}

type OmiseConfig struct {
	Enabled       bool
	WebhookSecret string
}

type LINEConfig struct {
	Enabled       bool
	ChannelSecret string
	BotUserID     string
}

type GitHubConfig struct {
	Enabled       bool
	WebhookSecret string
}

// Load reads configuration from environment variables with sane defaults.
func Load() (*Config, error) {
	cfg := &Config{
		Server: ServerConfig{
			Addr:      env("WHG_ADDR", ":8080"),
			AdminAddr: env("WHG_ADMIN_ADDR", ":9090"),
		},
		NATS: NATSConfig{
			URL:            requireEnv("WHG_NATS_URL"),
			CredFile:       env("WHG_NATS_CRED_FILE", ""),
			TLSCert:        env("WHG_NATS_TLS_CERT", ""),
			TLSKey:         env("WHG_NATS_TLS_KEY", ""),
			TLSCA:          env("WHG_NATS_TLS_CA", ""),
			StreamName:     env("WHG_NATS_STREAM", "WEBHOOKS"),
			MaxStreamBytes: envInt64("WHG_NATS_MAX_STREAM_BYTES", 1<<30),
			Replicas:       envInt("WHG_NATS_REPLICAS", 1),
			MaxReconnects:  envInt("WHG_NATS_MAX_RECONNECTS", -1),
			ReconnectWait:  envDuration("WHG_NATS_RECONNECT_WAIT", 2*time.Second),
			ConnectTimeout: envDuration("WHG_NATS_CONNECT_TIMEOUT", 5*time.Second),
		},
		Redis: RedisConfig{
			Addr:              env("WHG_REDIS_ADDR", ""),
			Password:          env("WHG_REDIS_PASSWORD", ""),
			DB:                envInt("WHG_REDIS_DB", 0),
			IdempotencyWindow: envDuration("WHG_IDEM_WINDOW", 24*time.Hour),
		},
		RateLimit: RateLimitConfig{
			RequestsPerSecond: envFloat64("WHG_RATE_LIMIT_RPS", 500),
			Burst:             envInt("WHG_RATE_LIMIT_BURST", 1000),
		},
		Tracing: TracingConfig{
			OTLPEndpoint: env("WHG_OTLP_ENDPOINT", ""),
		},
		Providers: ProvidersConfig{
			Cloudflare: CloudflareConfig{
				Enabled:       envBool("WHG_CF_ENABLED", false),
				WebhookSecret: env("WHG_CF_WEBHOOK_SECRET", ""),
				AccountID:     env("WHG_CF_ACCOUNT_ID", ""),
			},
			Payment: PaymentConfig{
				Enabled:    envBool("WHG_PAYMENT_ENABLED", false),
				SigningKey: env("WHG_PAYMENT_SIGNING_KEY", ""),
				Gateway:    env("WHG_PAYMENT_GATEWAY", "generic"),
			},
			Stripe: StripeConfig{
				Enabled:       envBool("WHG_STRIPE_ENABLED", false),
				WebhookSecret: env("WHG_STRIPE_WEBHOOK_SECRET", ""),
			},
			Omise: OmiseConfig{
				Enabled:       envBool("WHG_OMISE_ENABLED", false),
				WebhookSecret: env("WHG_OMISE_WEBHOOK_SECRET", ""),
			},
			LINE: LINEConfig{
				Enabled:       envBool("WHG_LINE_ENABLED", false),
				ChannelSecret: env("WHG_LINE_CHANNEL_SECRET", ""),
				BotUserID:     env("WHG_LINE_BOT_USER_ID", ""),
			},
			GitHub: GitHubConfig{
				Enabled:       envBool("WHG_GITHUB_ENABLED", false),
				WebhookSecret: env("WHG_GITHUB_WEBHOOK_SECRET", ""),
			},
		},
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	p := c.Providers
	if p.Cloudflare.Enabled && p.Cloudflare.WebhookSecret == "" {
		return fmt.Errorf("WHG_CF_WEBHOOK_SECRET required when Cloudflare provider is enabled")
	}
	if p.Payment.Enabled && p.Payment.SigningKey == "" {
		return fmt.Errorf("WHG_PAYMENT_SIGNING_KEY required when Payment provider is enabled")
	}
	if p.Stripe.Enabled && p.Stripe.WebhookSecret == "" {
		return fmt.Errorf("WHG_STRIPE_WEBHOOK_SECRET required when Stripe provider is enabled")
	}
	if p.Omise.Enabled && p.Omise.WebhookSecret == "" {
		return fmt.Errorf("WHG_OMISE_WEBHOOK_SECRET required when Omise provider is enabled")
	}
	if p.LINE.Enabled && p.LINE.ChannelSecret == "" {
		return fmt.Errorf("WHG_LINE_CHANNEL_SECRET required when LINE provider is enabled")
	}
	if p.GitHub.Enabled && p.GitHub.WebhookSecret == "" {
		return fmt.Errorf("WHG_GITHUB_WEBHOOK_SECRET required when GitHub provider is enabled")
	}
	return nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func requireEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		panic(fmt.Sprintf("required env var %q is not set", key))
	}
	return v
}

func envBool(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, _ := strconv.ParseBool(v)
	return b
}

func envInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return i
}

func envInt64(key string, def int64) int64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	i, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return i
}

func envFloat64(key string, def float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return f
}

func envDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}
