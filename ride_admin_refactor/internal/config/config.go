// internal/config/config.go
// Centralized config — loads from env vars, YAML file, and defaults.
// Uses Viper for 12-factor app config management.
package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config is the top-level application config.
type Config struct {
	App      AppConfig
	HTTP     HTTPConfig
	GRPC     GRPCConfig
	Database DBConfig
	Redis    RedisConfig
	Kafka    KafkaConfig
	AWS      AWSConfig
	JWT      JWTConfig
	Services ServicesConfig
	Logging  LoggingConfig
}

type AppConfig struct {
	Name      string `mapstructure:"name"`
	Env       string `mapstructure:"env"` // "development" | "staging" | "production"
	Version   string `mapstructure:"version"`
	ServiceID string `mapstructure:"service_id"`
}

type HTTPConfig struct {
	Addr            string        `mapstructure:"addr"`
	ReadTimeout     time.Duration `mapstructure:"read_timeout"`
	WriteTimeout    time.Duration `mapstructure:"write_timeout"`
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout"`
	RateLimit       int           `mapstructure:"rate_limit"`
	RateLimitWindow time.Duration `mapstructure:"rate_limit_window"`
	CORSOrigins     []string      `mapstructure:"cors_origins"`
}

type GRPCConfig struct {
	Addr string `mapstructure:"addr"`
}

type DBConfig struct {
	DSN             string        `mapstructure:"dsn"`
	MaxConns        int32         `mapstructure:"max_conns"`
	MinConns        int32         `mapstructure:"min_conns"`
	MaxConnLifetime time.Duration `mapstructure:"max_conn_lifetime"`
	MaxConnIdleTime time.Duration `mapstructure:"max_conn_idle_time"`
}

type RedisConfig struct {
	Addrs    []string `mapstructure:"addrs"`
	Password string   `mapstructure:"password"`
	DB       int      `mapstructure:"db"`
	PoolSize int      `mapstructure:"pool_size"`
	Cluster  bool     `mapstructure:"cluster"`
}

type KafkaConfig struct {
	Brokers    []string `mapstructure:"brokers"`
	GroupID    string   `mapstructure:"group_id"`
	MaxRetries int      `mapstructure:"max_retries"`
}

type AWSConfig struct {
	Region          string `mapstructure:"region"`
	AccessKeyID     string `mapstructure:"access_key_id"`
	SecretAccessKey string `mapstructure:"secret_access_key"`
	S3Bucket        string `mapstructure:"s3_bucket"`
	S3Endpoint      string `mapstructure:"s3_endpoint"` // MinIO endpoint for local dev
	CDNBaseURL      string `mapstructure:"cdn_base_url"`
}

type JWTConfig struct {
	Secret      string        `mapstructure:"secret"`
	Issuer      string        `mapstructure:"issuer"`
	Expiry      time.Duration `mapstructure:"expiry"`
	MFARequired bool          `mapstructure:"mfa_required"`
}

// ServicesConfig holds gRPC / HTTP addresses for downstream microservices.
type ServicesConfig struct {
	CouponService          string `mapstructure:"coupon_service"`
	PromotionService       string `mapstructure:"promotion_service"`
	UserCouponService      string `mapstructure:"user_coupon_service"`
	UserRewardService      string `mapstructure:"user_reward_service"`
	RewardService          string `mapstructure:"reward_service"`
	GatewayInsentive       string `mapstructure:"gateway_insentive_service"`
	MemberService          string `mapstructure:"member_service"`
	PricingService         string `mapstructure:"pricing_service"`
	PricingPolicyService   string `mapstructure:"pricing_policy_service"`
	PricingSignalsService  string `mapstructure:"pricing_signals_service"`
	PartnerService         string `mapstructure:"partner_service"`
	NotifService           string `mapstructure:"notification_service"`
	MassengerService       string `mapstructure:"massenger_service"`
	ElixirService          string `mapstructure:"elixir_service"`
	UserTripHistory        string `mapstructure:"user_trip_history_service"`
	UserTransactionHistory string `mapstructure:"user_transaction_history_service"`
	UserProfileService     string `mapstructure:"user_profile_service"`
	UserOrderHistory       string `mapstructure:"user_order_history_service"`
	UserMemberService      string `mapstructure:"user_member_service"`
	UserInsentiveHistory   string `mapstructure:"user_insentive_history_service"`
	DriverRewardsService   string `mapstructure:"driver_rewards_service"`
	DriverProfileService   string `mapstructure:"driver_profile_service"`
	DriverHistoryService   string `mapstructure:"driver_history_service"`
	AuthService            string `mapstructure:"auth_service"`
	AccessControlService   string `mapstructure:"access_control_service"`
	AnalysService          string `mapstructure:"analys_service"`
}

type LoggingConfig struct {
	Level  string `mapstructure:"level"`  // "debug" | "info" | "warn" | "error"
	Format string `mapstructure:"format"` // "json" | "console"
}

// Load reads config from file + environment variables.
func Load(configPath string) (*Config, error) {
	v := viper.New()

	// Defaults
	v.SetDefault("app.name", "ride-admin-service")
	v.SetDefault("app.env", "development")
	v.SetDefault("http.addr", ":8080")
	v.SetDefault("http.read_timeout", "15s")
	v.SetDefault("http.write_timeout", "30s")
	v.SetDefault("http.shutdown_timeout", "10s")
	v.SetDefault("http.rate_limit", 100)
	v.SetDefault("http.rate_limit_window", "1m")
	v.SetDefault("grpc.addr", ":9090")
	v.SetDefault("database.max_conns", 20)
	v.SetDefault("database.min_conns", 2)
	v.SetDefault("database.max_conn_lifetime", "30m")
	v.SetDefault("database.max_conn_idle_time", "5m")
	v.SetDefault("redis.pool_size", 20)
	v.SetDefault("redis.db", 0)
	v.SetDefault("kafka.group_id", "ride-admin-service")
	v.SetDefault("kafka.max_retries", 3)
	v.SetDefault("jwt.expiry", "24h")
	v.SetDefault("jwt.issuer", "ride-admin-service")
	v.SetDefault("logging.level", "info")
	v.SetDefault("logging.format", "json")
	v.SetDefault("aws.region", "ap-southeast-1")

	// Config file
	if configPath != "" {
		v.SetConfigFile(configPath)
	} else {
		v.SetConfigName("config")
		v.SetConfigType("yaml")
		v.AddConfigPath("./configs")
		v.AddConfigPath(".")
	}

	// Environment variables override file — e.g., DATABASE_DSN maps to database.dsn
	v.SetEnvPrefix("")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, fmt.Errorf("read config file: %w", err)
		}
		// Config file is optional — env vars are sufficient
	}

	cfg := &Config{}
	if err := v.Unmarshal(cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}

func (c *Config) validate() error {
	if c.JWT.Secret == "" || c.JWT.Secret == "change-me-in-production" {
		if c.App.Env == "production" {
			return fmt.Errorf("jwt.secret must be set in production")
		}
	}
	if len(c.Kafka.Brokers) == 0 {
		return fmt.Errorf("kafka.brokers is required")
	}
	if len(c.Redis.Addrs) == 0 {
		return fmt.Errorf("redis.addrs is required")
	}
	return nil
}

// IsProd returns true if running in production.
func (c *Config) IsProd() bool { return c.App.Env == "production" }
