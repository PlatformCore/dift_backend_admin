package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	Env       string          `mapstructure:"env"`
	Server    ServerConfig    `mapstructure:"server"`
	Storage   StorageConfig   `mapstructure:"storage"`
	Redis     RedisConfig     `mapstructure:"redis"`
	Worker    WorkerConfig    `mapstructure:"worker"`
	Log       LogConfig       `mapstructure:"log"`
	CORS      CORSConfig      `mapstructure:"cors"`
	RateLimit RateLimitConfig `mapstructure:"rate_limit"`
	Auth      AuthConfig      `mapstructure:"auth"`
	Image     ImageConfig     `mapstructure:"image"`
	Upload    UploadConfig    `mapstructure:"upload"`
	Telemetry TelemetryConfig `mapstructure:"telemetry"`
	Retry     RetryConfig     `mapstructure:"retry"`
	Breaker   BreakerConfig   `mapstructure:"circuit_breaker"`
}

type ServerConfig struct {
	Port         int           `mapstructure:"port"`
	ReadTimeout  time.Duration `mapstructure:"read_timeout"`
	WriteTimeout time.Duration `mapstructure:"write_timeout"`
	IdleTimeout  time.Duration `mapstructure:"idle_timeout"`
}

type StorageConfig struct {
	Provider        string `mapstructure:"provider"` // s3|r2|gcs|azure|firebase|local|memory
	Bucket          string `mapstructure:"bucket"`
	Region          string `mapstructure:"region"`
	Endpoint        string `mapstructure:"endpoint"`
	AccessKeyID     string `mapstructure:"access_key_id"`
	SecretAccessKey string `mapstructure:"secret_access_key"`
	SessionToken    string `mapstructure:"session_token"`
	AccountID       string `mapstructure:"account_id"` // R2
	PublicBaseURL   string `mapstructure:"public_base_url"`
	UsePathStyle    bool   `mapstructure:"use_path_style"`

	// GCS / Firebase
	GCSCredentialsFile    string `mapstructure:"gcs_credentials_file"`
	GCSCredentialsJSON    string `mapstructure:"gcs_credentials_json"`
	FirebaseProjectID     string `mapstructure:"firebase_project_id"`
	FirebaseStorageBucket string `mapstructure:"firebase_storage_bucket"`

	// Azure
	AzureAccountName      string `mapstructure:"azure_account_name"`
	AzureConnectionString string `mapstructure:"azure_connection_string"`

	// Local
	LocalRootPath string `mapstructure:"local_root_path"`

	// Multipart
	MultipartThresholdBytes int64 `mapstructure:"multipart_threshold_bytes"`
	MultipartChunkBytes     int64 `mapstructure:"multipart_chunk_bytes"`
	MultipartConcurrency    int   `mapstructure:"multipart_concurrency"`
}

type RedisConfig struct {
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
	PoolSize int    `mapstructure:"pool_size"`
}

type WorkerConfig struct {
	Concurrency int           `mapstructure:"concurrency"`
	JobTimeout  time.Duration `mapstructure:"job_timeout"`
	MaxRetries  int           `mapstructure:"max_retries"`
}

type LogConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

type CORSConfig struct {
	AllowedOrigins []string `mapstructure:"allowed_origins"`
	AllowedMethods []string `mapstructure:"allowed_methods"`
	AllowedHeaders []string `mapstructure:"allowed_headers"`
	MaxAge         int      `mapstructure:"max_age"`
}

type RateLimitConfig struct {
	Enabled           bool          `mapstructure:"enabled"`
	RequestsPerSecond float64       `mapstructure:"requests_per_second"`
	BurstSize         int           `mapstructure:"burst_size"`
	TTL               time.Duration `mapstructure:"ttl"`
}

type AuthConfig struct {
	JWTSecret           string        `mapstructure:"jwt_secret"`
	SignedURLSecret     string        `mapstructure:"signed_url_secret"`
	SignedURLDefaultTTL time.Duration `mapstructure:"signed_url_default_ttl"`
	SignedURLMaxTTL     time.Duration `mapstructure:"signed_url_max_ttl"`
}

type ImageVariant struct {
	Name    string `mapstructure:"name"`
	Width   int    `mapstructure:"width"`
	Height  int    `mapstructure:"height"`
	Quality int    `mapstructure:"quality"`
	Format  string `mapstructure:"format"`
	Fit     string `mapstructure:"fit"`
}

type ImageConfig struct {
	MaxWidth         int            `mapstructure:"max_width"`
	MaxHeight        int            `mapstructure:"max_height"`
	MaxFileSizeBytes int64          `mapstructure:"max_file_size_bytes"`
	DefaultQuality   int            `mapstructure:"default_quality"`
	AllowedFormats   []string       `mapstructure:"allowed_formats"`
	AutoConvertWebP  bool           `mapstructure:"auto_convert_webp"`
	StripExif        bool           `mapstructure:"strip_exif"`
	Variants         []ImageVariant `mapstructure:"variants"`
}

type UploadConfig struct {
	MaxFileSizeBytes    int64         `mapstructure:"max_file_size_bytes"`
	AllowedMimeTypes    []string      `mapstructure:"allowed_mime_types"`
	TempDir             string        `mapstructure:"temp_dir"`
	KeyPrefixTemplate   string        `mapstructure:"key_prefix_template"`
	GenerateOriginalKey bool          `mapstructure:"generate_original_key"`
	EnableDeduplication bool          `mapstructure:"enable_deduplication"`
	MultipartEnabled    bool          `mapstructure:"multipart_enabled"`
	ChunkSizeBytes      int64         `mapstructure:"chunk_size_bytes"`
	ChunkExpiryDuration time.Duration `mapstructure:"chunk_expiry_duration"`
}

type TelemetryConfig struct {
	Enabled      bool    `mapstructure:"enabled"`
	OTLPEndpoint string  `mapstructure:"otlp_endpoint"`
	SampleRate   float64 `mapstructure:"sample_rate"`
}

type RetryConfig struct {
	MaxAttempts     int           `mapstructure:"max_attempts"`
	InitialInterval time.Duration `mapstructure:"initial_interval"`
	MaxInterval     time.Duration `mapstructure:"max_interval"`
	Multiplier      float64       `mapstructure:"multiplier"`
}

type BreakerConfig struct {
	Enabled                  bool          `mapstructure:"enabled"`
	FailureThreshold         int           `mapstructure:"failure_threshold"`
	OpenTimeout              time.Duration `mapstructure:"open_timeout"`
	HalfOpenSuccessThreshold int           `mapstructure:"half_open_success_threshold"`
}

func Load() (*Config, error) {
	v := viper.New()

	v.SetDefault("env", "development")
	v.SetDefault("server.port", 8080)
	v.SetDefault("server.read_timeout", "30s")
	v.SetDefault("server.write_timeout", "60s")
	v.SetDefault("server.idle_timeout", "120s")
	v.SetDefault("storage.provider", "s3")
	v.SetDefault("storage.region", "us-east-1")
	v.SetDefault("storage.multipart_threshold_bytes", 5*1024*1024)
	v.SetDefault("storage.multipart_chunk_bytes", 5*1024*1024)
	v.SetDefault("storage.multipart_concurrency", 4)
	v.SetDefault("storage.local_root_path", "./local-storage")
	v.SetDefault("worker.concurrency", 4)
	v.SetDefault("worker.job_timeout", "5m")
	v.SetDefault("worker.max_retries", 3)
	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "json")
	v.SetDefault("image.max_width", 8000)
	v.SetDefault("image.max_height", 8000)
	v.SetDefault("image.max_file_size_bytes", 50*1024*1024)
	v.SetDefault("image.default_quality", 85)
	v.SetDefault("image.strip_exif", true)
	v.SetDefault("image.auto_convert_webp", true)
	v.SetDefault("image.allowed_formats", []string{"jpeg", "jpg", "png", "gif", "webp", "avif"})
	v.SetDefault("upload.max_file_size_bytes", 100*1024*1024)
	v.SetDefault("upload.temp_dir", "/tmp/media-uploads")
	v.SetDefault("upload.key_prefix_template", "uploads/{year}/{month}/{uuid}")
	v.SetDefault("upload.multipart_enabled", true)
	v.SetDefault("upload.chunk_size_bytes", 5*1024*1024)
	v.SetDefault("upload.chunk_expiry_duration", "24h")
	v.SetDefault("auth.signed_url_default_ttl", "1h")
	v.SetDefault("auth.signed_url_max_ttl", "168h")
	v.SetDefault("rate_limit.enabled", true)
	v.SetDefault("rate_limit.requests_per_second", 100)
	v.SetDefault("rate_limit.burst_size", 200)
	v.SetDefault("rate_limit.ttl", "1m")
	v.SetDefault("retry.max_attempts", 4)
	v.SetDefault("retry.initial_interval", "200ms")
	v.SetDefault("retry.max_interval", "10s")
	v.SetDefault("retry.multiplier", 2.0)
	v.SetDefault("circuit_breaker.enabled", true)
	v.SetDefault("circuit_breaker.failure_threshold", 5)
	v.SetDefault("circuit_breaker.open_timeout", "30s")
	v.SetDefault("circuit_breaker.half_open_success_threshold", 2)
	v.SetDefault("telemetry.enabled", false)
	v.SetDefault("telemetry.otlp_endpoint", "localhost:4318")
	v.SetDefault("telemetry.sample_rate", 0.1)

	v.SetConfigName("config")
	v.SetConfigType("yaml")
	v.AddConfigPath(".")
	v.AddConfigPath("./config")
	v.AddConfigPath("/etc/storage-media-service")
	_ = v.ReadInConfig()

	v.SetEnvPrefix("STORAGE_MEDIA")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	if err := validate(&cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &cfg, nil
}

func validate(cfg *Config) error {
	switch cfg.Storage.Provider {
	case "s3":
		if cfg.Storage.Bucket == "" {
			return fmt.Errorf("storage.bucket required for S3")
		}
	case "r2":
		if cfg.Storage.Bucket == "" || cfg.Storage.AccountID == "" {
			return fmt.Errorf("storage.bucket and storage.account_id required for R2")
		}
	case "gcs", "firebase":
		if cfg.Storage.Bucket == "" && cfg.Storage.FirebaseStorageBucket == "" {
			return fmt.Errorf("storage.bucket required for GCS/Firebase")
		}
	case "azure":
		if cfg.Storage.AzureAccountName == "" && cfg.Storage.AzureConnectionString == "" {
			return fmt.Errorf("storage.azure_account_name or azure_connection_string required")
		}
	case "local", "memory":
		// no required fields
	default:
		return fmt.Errorf("unknown storage provider: %s", cfg.Storage.Provider)
	}
	if cfg.Auth.SignedURLSecret == "" && cfg.Storage.Provider != "memory" {
		return fmt.Errorf("auth.signed_url_secret is required")
	}
	return nil
}
