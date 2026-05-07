// ============================================================================
// config/mod.rs — Service Configuration
// Loads from environment variables with sensible defaults
// ============================================================================

use thiserror::Error;

#[derive(Error, Debug)]
pub enum ConfigError {
    #[error("Missing required env var: {0}")]
    Missing(String),
    #[error("Invalid value for {0}: {1}")]
    Invalid(String, String),
}

#[derive(Debug, Clone)]
pub struct ServiceConfig {
    pub bind_addr:                String,
    pub database_url:             String,
    pub master_password:          String,    // KEK derivation password — NEVER log this
    pub jwt_secret_hex:           String,    // 64 hex chars = 32 bytes
    pub kek_id:                   String,
    pub token_ttl_secs:           i64,
    pub bootstrap_admin_password: Option<String>,
    pub max_secret_size_bytes:    usize,
    pub log_level:                String,
}

impl ServiceConfig {
    pub fn from_env() -> Result<Self, ConfigError> {
        Ok(Self {
            bind_addr: std::env::var("BIND_ADDR")
                .unwrap_or_else(|_| "0.0.0.0:8080".into()),

            database_url: std::env::var("DATABASE_URL")
                .unwrap_or_else(|_| "sqlite://./scs.db".into()),

            master_password: std::env::var("MASTER_PASSWORD")
                .map_err(|_| ConfigError::Missing("MASTER_PASSWORD".into()))?,

            jwt_secret_hex: std::env::var("JWT_SECRET_HEX")
                .map_err(|_| ConfigError::Missing("JWT_SECRET_HEX".into()))?,

            kek_id: std::env::var("KEK_ID")
                .unwrap_or_else(|_| "kek-v1".into()),

            token_ttl_secs: std::env::var("TOKEN_TTL_SECS")
                .unwrap_or_else(|_| "3600".into())
                .parse()
                .map_err(|e| ConfigError::Invalid("TOKEN_TTL_SECS".into(), format!("{}", e)))?,

            bootstrap_admin_password: std::env::var("BOOTSTRAP_ADMIN_PASSWORD").ok(),

            max_secret_size_bytes: std::env::var("MAX_SECRET_SIZE_BYTES")
                .unwrap_or_else(|_| "65536".into())
                .parse()
                .map_err(|e| ConfigError::Invalid("MAX_SECRET_SIZE_BYTES".into(), format!("{}", e)))?,

            log_level: std::env::var("LOG_LEVEL")
                .unwrap_or_else(|_| "info".into()),
        })
    }
}
