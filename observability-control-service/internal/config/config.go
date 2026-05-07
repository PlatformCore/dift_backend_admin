package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config is the root configuration for the entire service.
type Config struct {
	Env     string `mapstructure:"env"`
	Version string `mapstructure:"version"`

	Server      ServerConfig      `mapstructure:"server"`
	Logger      LoggerConfig      `mapstructure:"logger"`
	Tracing     TracingConfig     `mapstructure:"tracing"`
	Metrics     MetricsConfig     `mapstructure:"metrics"`
	Collector   CollectorConfig   `mapstructure:"collector"`
	Alert       AlertConfig       `mapstructure:"alert"`
	Auth        AuthConfig        `mapstructure:"auth"`
	Storage     StorageConfig     `mapstructure:"storage"`
	MultiTenant MultiTenantConfig `mapstructure:"multi_tenant"`
}

type ServerConfig struct {
	Addr            string          `mapstructure:"addr"`
	GRPCAddr        string          `mapstructure:"grpc_addr"`
	ReadTimeout     time.Duration   `mapstructure:"read_timeout"`
	WriteTimeout    time.Duration   `mapstructure:"write_timeout"`
	ShutdownTimeout time.Duration   `mapstructure:"shutdown_timeout"`
	TLS             TLSConfig       `mapstructure:"tls"`
	RateLimit       RateLimitConfig `mapstructure:"rate_limit"`
}

type TLSConfig struct {
	Enabled  bool   `mapstructure:"enabled"`
	CertFile string `mapstructure:"cert_file"`
	KeyFile  string `mapstructure:"key_file"`
	CAFile   string `mapstructure:"ca_file"`
}

type RateLimitConfig struct {
	Enabled           bool    `mapstructure:"enabled"`
	RequestsPerSecond float64 `mapstructure:"requests_per_second"`
	Burst             int     `mapstructure:"burst"`
}

type LoggerConfig struct {
	Level       string            `mapstructure:"level"`        // debug|info|warn|error
	Format      string            `mapstructure:"format"`       // json|console
	OutputPaths []string          `mapstructure:"output_paths"` // stdout, /var/log/ocs.log
	Sampling    LogSamplingConfig `mapstructure:"sampling"`
}

type LogSamplingConfig struct {
	Initial    int `mapstructure:"initial"`
	Thereafter int `mapstructure:"thereafter"`
}

type TracingConfig struct {
	Enabled       bool          `mapstructure:"enabled"`
	ServiceName   string        `mapstructure:"service_name"`
	Endpoint      string        `mapstructure:"endpoint"`       // OTLP gRPC endpoint
	SamplingRatio float64       `mapstructure:"sampling_ratio"` // 0.0 – 1.0
	Propagators   []string      `mapstructure:"propagators"`    // tracecontext,baggage,b3
	Timeout       time.Duration `mapstructure:"timeout"`
	Insecure      bool          `mapstructure:"insecure"`
}

type MetricsConfig struct {
	Enabled      bool          `mapstructure:"enabled"`
	Path         string        `mapstructure:"path"`      // /metrics
	Namespace    string        `mapstructure:"namespace"` // ocs
	Subsystem    string        `mapstructure:"subsystem"`
	PushGateway  string        `mapstructure:"push_gateway"`
	PushInterval time.Duration `mapstructure:"push_interval"`
	Retention    time.Duration `mapstructure:"retention"`
}

type CollectorConfig struct {
	// Log ingestion
	LogIngestion LogIngestionConfig `mapstructure:"log_ingestion"`
	// Metrics scrape targets
	ScrapeTargets []ScrapeTarget `mapstructure:"scrape_targets"`
	// Trace pipeline
	TracePipeline TracePipelineConfig `mapstructure:"trace_pipeline"`
	// Pipeline processors
	Processors ProcessorsConfig `mapstructure:"processors"`
	// Exporters
	Exporters ExportersConfig `mapstructure:"exporters"`
	// Buffer
	BufferSize    int           `mapstructure:"buffer_size"`
	FlushInterval time.Duration `mapstructure:"flush_interval"`
}

type LogIngestionConfig struct {
	Enabled      bool     `mapstructure:"enabled"`
	Sources      []string `mapstructure:"sources"` // kafka,http,file,syslog
	KafkaBrokers []string `mapstructure:"kafka_brokers"`
	KafkaTopics  []string `mapstructure:"kafka_topics"`
	KafkaGroup   string   `mapstructure:"kafka_group"`
	MaxBatchSize int      `mapstructure:"max_batch_size"`
}

type ScrapeTarget struct {
	Name     string            `mapstructure:"name"`
	URL      string            `mapstructure:"url"`
	Interval time.Duration     `mapstructure:"interval"`
	Timeout  time.Duration     `mapstructure:"timeout"`
	Labels   map[string]string `mapstructure:"labels"`
	TLS      TLSConfig         `mapstructure:"tls"`
}

type TracePipelineConfig struct {
	Enabled        bool `mapstructure:"enabled"`
	ReceiverPort   int  `mapstructure:"receiver_port"`
	MaxSpansPerSec int  `mapstructure:"max_spans_per_sec"`
}

type ProcessorsConfig struct {
	// Redact sensitive fields from logs/spans
	Redaction RedactionConfig `mapstructure:"redaction"`
	// Tail-based sampling
	TailSampling TailSamplingConfig `mapstructure:"tail_sampling"`
	// Attribute enrichment
	Enrichment EnrichmentConfig `mapstructure:"enrichment"`
}

type RedactionConfig struct {
	Enabled bool     `mapstructure:"enabled"`
	Fields  []string `mapstructure:"fields"` // password, token, credit_card
}

type TailSamplingConfig struct {
	Enabled      bool             `mapstructure:"enabled"`
	DecisionWait time.Duration    `mapstructure:"decision_wait"`
	NumTraces    int              `mapstructure:"num_traces"`
	Policies     []SamplingPolicy `mapstructure:"policies"`
}

type SamplingPolicy struct {
	Name string  `mapstructure:"name"`
	Type string  `mapstructure:"type"` // always_sample|rate_limiting|latency|status_code
	Rate float64 `mapstructure:"rate"`
}

type EnrichmentConfig struct {
	Enabled    bool              `mapstructure:"enabled"`
	Attributes map[string]string `mapstructure:"attributes"`
}

type ExportersConfig struct {
	Loki          LokiConfig          `mapstructure:"loki"`
	Prometheus    PrometheusRemote    `mapstructure:"prometheus_remote"`
	Tempo         TempoConfig         `mapstructure:"tempo"`
	Elasticsearch ElasticsearchConfig `mapstructure:"elasticsearch"`
	S3            S3Config            `mapstructure:"s3"`
}

type LokiConfig struct {
	Enabled   bool          `mapstructure:"enabled"`
	URL       string        `mapstructure:"url"`
	TenantID  string        `mapstructure:"tenant_id"`
	Timeout   time.Duration `mapstructure:"timeout"`
	BatchSize int           `mapstructure:"batch_size"`
}

type PrometheusRemote struct {
	Enabled bool   `mapstructure:"enabled"`
	URL     string `mapstructure:"url"`
}

type TempoConfig struct {
	Enabled  bool   `mapstructure:"enabled"`
	Endpoint string `mapstructure:"endpoint"`
	Insecure bool   `mapstructure:"insecure"`
}

type ElasticsearchConfig struct {
	Enabled   bool     `mapstructure:"enabled"`
	Addresses []string `mapstructure:"addresses"`
	Index     string   `mapstructure:"index"`
	Username  string   `mapstructure:"username"`
	Password  string   `mapstructure:"password"`
}

type S3Config struct {
	Enabled  bool   `mapstructure:"enabled"`
	Bucket   string `mapstructure:"bucket"`
	Region   string `mapstructure:"region"`
	Prefix   string `mapstructure:"prefix"`
	Endpoint string `mapstructure:"endpoint"` // MinIO
}

// AlertConfig — alerting engine
type AlertConfig struct {
	Enabled            bool                `mapstructure:"enabled"`
	EvaluationInterval time.Duration       `mapstructure:"evaluation_interval"`
	RulesDir           string              `mapstructure:"rules_dir"`
	Channels           AlertChannelsConfig `mapstructure:"channels"`
	Deduplication      DedupConfig         `mapstructure:"deduplication"`
	Grouping           GroupingConfig      `mapstructure:"grouping"`
}

type AlertChannelsConfig struct {
	Slack     SlackConfig     `mapstructure:"slack"`
	PagerDuty PagerDutyConfig `mapstructure:"pager_duty"`
	Email     EmailConfig     `mapstructure:"email"`
	Webhook   WebhookConfig   `mapstructure:"webhook"`
	OpsGenie  OpsGenieConfig  `mapstructure:"ops_genie"`
}

type SlackConfig struct {
	Enabled    bool   `mapstructure:"enabled"`
	WebhookURL string `mapstructure:"webhook_url"`
	Channel    string `mapstructure:"channel"`
	IconEmoji  string `mapstructure:"icon_emoji"`
}

type PagerDutyConfig struct {
	Enabled    bool   `mapstructure:"enabled"`
	RoutingKey string `mapstructure:"routing_key"`
}

type EmailConfig struct {
	Enabled  bool     `mapstructure:"enabled"`
	SMTPHost string   `mapstructure:"smtp_host"`
	SMTPPort int      `mapstructure:"smtp_port"`
	From     string   `mapstructure:"from"`
	To       []string `mapstructure:"to"`
	Username string   `mapstructure:"username"`
	Password string   `mapstructure:"password"`
}

type WebhookConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	URL     string `mapstructure:"url"`
	Secret  string `mapstructure:"secret"`
}

type OpsGenieConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	APIKey  string `mapstructure:"api_key"`
	Region  string `mapstructure:"region"` // us|eu
}

type DedupConfig struct {
	Enabled bool          `mapstructure:"enabled"`
	Window  time.Duration `mapstructure:"window"`
}

type GroupingConfig struct {
	Enabled  bool          `mapstructure:"enabled"`
	Wait     time.Duration `mapstructure:"wait"`
	Interval time.Duration `mapstructure:"interval"`
	By       []string      `mapstructure:"by"` // alertname,env,service
}

type AuthConfig struct {
	Enabled bool       `mapstructure:"enabled"`
	JWT     JWTConfig  `mapstructure:"jwt"`
	OIDC    OIDCConfig `mapstructure:"oidc"`
	APIKeys []string   `mapstructure:"api_keys"`
}

type JWTConfig struct {
	Secret string        `mapstructure:"secret"`
	Expiry time.Duration `mapstructure:"expiry"`
	Issuer string        `mapstructure:"issuer"`
}

type OIDCConfig struct {
	Enabled      bool   `mapstructure:"enabled"`
	ProviderURL  string `mapstructure:"provider_url"`
	ClientID     string `mapstructure:"client_id"`
	ClientSecret string `mapstructure:"client_secret"`
}

type StorageConfig struct {
	Driver   string      `mapstructure:"driver"` // postgres|sqlite
	DSN      string      `mapstructure:"dsn"`
	MaxConns int         `mapstructure:"max_conns"`
	Redis    RedisConfig `mapstructure:"redis"`
}

type RedisConfig struct {
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
	PoolSize int    `mapstructure:"pool_size"`
}

type MultiTenantConfig struct {
	Enabled        bool     `mapstructure:"enabled"`
	DefaultTenant  string   `mapstructure:"default_tenant"`
	HeaderName     string   `mapstructure:"header_name"` // X-Tenant-ID
	AllowedTenants []string `mapstructure:"allowed_tenants"`
}

// ──────────────────────────────────────────────
// Load reads config from file + env overrides
// ──────────────────────────────────────────────

func Load() (*Config, error) {
	v := viper.New()

	// ── Defaults ──────────────────────────────
	setDefaults(v)

	// ── Config file ───────────────────────────
	cfgFile := os.Getenv("OCS_CONFIG_FILE")
	if cfgFile == "" {
		cfgFile = "config/config.yaml"
	}
	v.SetConfigFile(cfgFile)
	v.SetConfigType("yaml")

	if err := v.ReadInConfig(); err != nil {
		// config file is optional if env vars set
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read config: %w", err)
		}
	}

	// ── Environment variables ─────────────────
	v.SetEnvPrefix("OCS")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}

	if err := validate(&cfg); err != nil {
		return nil, fmt.Errorf("config validation: %w", err)
	}

	return &cfg, nil
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("env", "production")
	v.SetDefault("version", "1.0.0")

	v.SetDefault("server.addr", ":8080")
	v.SetDefault("server.grpc_addr", ":9090")
	v.SetDefault("server.read_timeout", "30s")
	v.SetDefault("server.write_timeout", "30s")
	v.SetDefault("server.shutdown_timeout", "30s")
	v.SetDefault("server.rate_limit.enabled", true)
	v.SetDefault("server.rate_limit.requests_per_second", 1000)
	v.SetDefault("server.rate_limit.burst", 2000)

	v.SetDefault("logger.level", "info")
	v.SetDefault("logger.format", "json")
	v.SetDefault("logger.output_paths", []string{"stdout"})
	v.SetDefault("logger.sampling.initial", 100)
	v.SetDefault("logger.sampling.thereafter", 100)

	v.SetDefault("tracing.enabled", true)
	v.SetDefault("tracing.service_name", "observability-control-service")
	v.SetDefault("tracing.endpoint", "localhost:4317")
	v.SetDefault("tracing.sampling_ratio", 0.1)
	v.SetDefault("tracing.propagators", []string{"tracecontext", "baggage"})
	v.SetDefault("tracing.timeout", "10s")

	v.SetDefault("metrics.enabled", true)
	v.SetDefault("metrics.path", "/metrics")
	v.SetDefault("metrics.namespace", "ocs")
	v.SetDefault("metrics.push_interval", "15s")

	v.SetDefault("collector.buffer_size", 10000)
	v.SetDefault("collector.flush_interval", "5s")
	v.SetDefault("collector.log_ingestion.max_batch_size", 1000)
	v.SetDefault("collector.trace_pipeline.max_spans_per_sec", 100000)

	v.SetDefault("alert.evaluation_interval", "30s")
	v.SetDefault("alert.rules_dir", "config/rules")
	v.SetDefault("alert.deduplication.enabled", true)
	v.SetDefault("alert.deduplication.window", "5m")
	v.SetDefault("alert.grouping.enabled", true)
	v.SetDefault("alert.grouping.wait", "30s")
	v.SetDefault("alert.grouping.interval", "5m")

	v.SetDefault("multi_tenant.enabled", false)
	v.SetDefault("multi_tenant.header_name", "X-Tenant-ID")
}

func validate(cfg *Config) error {
	if cfg.Server.Addr == "" {
		return fmt.Errorf("server.addr is required")
	}
	if cfg.Tracing.Enabled && cfg.Tracing.Endpoint == "" {
		return fmt.Errorf("tracing.endpoint is required when tracing is enabled")
	}
	if cfg.Tracing.SamplingRatio < 0 || cfg.Tracing.SamplingRatio > 1 {
		return fmt.Errorf("tracing.sampling_ratio must be between 0.0 and 1.0")
	}
	return nil
}
