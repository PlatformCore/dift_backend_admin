// ============================================================================
// main.rs — Secret Config Service Entry Point
// Enterprise-grade secret/config/token/API key management service
//
// Architecture:
//   ┌──────────────────────────────────────────────────────┐
//   │                  HTTP API (Axum)                     │
//   │  POST /auth/login  GET /v1/{ns}/secrets/{name} ...   │
//   ├──────────────┬───────────────┬───────────────────────┤
//   │  AuthEngine  │  AuditLogger  │   SecretVault         │
//   │  JWT + RBAC  │  Hash-chained │   CRUD + versioning   │
//   ├──────────────┴───────────────┴───────────────────────┤
//   │               CryptoEngine                           │
//   │  AES-256-GCM KEK + ChaCha20-Poly1305 DEK + Argon2id │
//   ├───────────────────────────────────────────────────────┤
//   │               SQLite (WAL mode)                       │
//   └───────────────────────────────────────────────────────┘
// ============================================================================

mod api;
mod auth;
mod audit;
mod crypto;
mod storage;
mod config;
mod ratelimit;
mod middleware;
mod security;
mod tls;
mod hsm;

use std::sync::Arc;
use axum::{
    Router,
    routing::{get, post, put, delete},
    middleware,
    extract::Request,
    response::Response,
};
use tower_http::{
    cors::{CorsLayer, Any},
    trace::TraceLayer,
    compression::CompressionLayer,
};
use sqlx::sqlite::{SqlitePool, SqliteConnectOptions};
use std::str::FromStr;
use tracing::{info, warn};
use tracing_subscriber::{EnvFilter, fmt};

use auth::engine::AuthEngine;
use audit::logger::AuditLogger;
use storage::vault::SecretVault;
use config::ServiceConfig;
use ratelimit::engine::RateLimiter;

// ─── App State ────────────────────────────────────────────────────────────────

#[derive(Clone, Debug)]
pub struct AppState {
    pub db_pool:     SqlitePool,
    pub vault:       SecretVault,
    pub auth:        AuthEngine,
    pub audit:       AuditLogger,
    pub config:      ServiceConfig,
    pub rate_limiter: Arc<RateLimiter>,
}

// ─── Entry Point ─────────────────────────────────────────────────────────────

#[tokio::main]
async fn main() -> anyhow::Result<()> {
    // Load .env if present
    let _ = dotenvy::dotenv();

    // Tracing
    tracing_subscriber::fmt()
        .with_env_filter(
            EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| EnvFilter::new("info,secret_config_service=debug"))
        )
        .json()
        .init();

    let config = ServiceConfig::from_env()?;
    info!("Starting secret-config-service v{}", env!("CARGO_PKG_VERSION"));
    info!("Listening on {}", config.bind_addr);

    // ── Database ──────────────────────────────────────────────────────────────
    let db_opts = SqliteConnectOptions::from_str(&config.database_url)?
        .create_if_missing(true)
        .journal_mode(sqlx::sqlite::SqliteJournalMode::Wal)
        .synchronous(sqlx::sqlite::SqliteSynchronous::Normal)
        .foreign_keys(true);

    let pool = SqlitePool::connect_with(db_opts).await?;
    info!("Database connected: {}", config.database_url);

    // ── Engine Init ───────────────────────────────────────────────────────────
    let vault = SecretVault::new(pool.clone(), &config.kek_id).await?;
    let audit = AuditLogger::new(pool.clone()).await?;

    let jwt_secret = hex::decode(&config.jwt_secret_hex)
        .map_err(|e| anyhow::anyhow!("Invalid JWT_SECRET_HEX: {}", e))?;
    let auth = AuthEngine::new(jwt_secret, config.token_ttl_secs);

    // ── Bootstrap Admin (first run) ───────────────────────────────────────────
    if config.bootstrap_admin_password.is_some() {
        let password = config.bootstrap_admin_password.as_ref().unwrap();
        match auth::engine::AuthEngine::create_bootstrap_admin(password) {
            Ok(admin) => {
                auth.register_principal(admin);
                warn!("Bootstrap admin registered. Remove BOOTSTRAP_ADMIN_PASSWORD from env after first login.");
            }
            Err(e) => warn!("Failed to create bootstrap admin: {}", e),
        }
    }

    let state = Arc::new(AppState {
        db_pool: pool,
        vault,
        auth:         auth.clone(),
        audit,
        config:       config.clone(),
        rate_limiter: Arc::new(RateLimiter::new()),
    });

    // Inject auth engine into request extensions for the extractor
    let auth_arc = Arc::new(auth);

    // ── Router ────────────────────────────────────────────────────────────────
    let app = Router::new()
        // Health
        .route("/health",   get(api::handlers::health))
        .route("/readiness", get(api::handlers::readiness))

        // Auth
        .route("/auth/login",       post(api::handlers::login))
        .route("/auth/login/apikey", post(api::handlers::login_api_key))
        .route("/auth/logout",       post(api::handlers::logout))
        .route("/auth/whoami",        get(api::handlers::whoami))

        // Namespaces
        .route("/v1/namespaces",      get(api::handlers::list_namespaces))
        .route("/v1/namespaces",      post(api::handlers::create_namespace))

        // Secrets
        .route("/v1/:namespace/secrets",
               get(api::handlers::list_secrets)
               .post(api::handlers::create_secret))
        .route("/v1/:namespace/secrets/:name",
               get(api::handlers::get_secret)
               .put(api::handlers::update_secret)
               .delete(api::handlers::delete_secret))
        .route("/v1/:namespace/secrets/:name/versions",
               get(api::handlers::list_secret_versions))
        .route("/v1/:namespace/secrets/:name/versions/:version",
               get(api::handlers::get_secret_version_handler))
        .route("/v1/:namespace/secrets/batch",
               post(api::handlers::batch_get_secrets))

        // Audit
        .route("/v1/audit",         get(api::handlers::query_audit_log))
        .route("/v1/audit/verify",  get(api::handlers::verify_audit_chain))

        // Middleware stack
        .layer(
            tower::ServiceBuilder::new()
                .layer(axum::middleware::from_fn(middleware::security::request_id_middleware))
                .layer(axum::middleware::from_fn(middleware::security::security_headers_middleware))
                .layer(axum::middleware::from_fn(middleware::security::timeout_middleware))
                .layer(axum::middleware::from_fn(middleware::security::request_size_middleware))
                .layer(axum::middleware::from_fn(middleware::security::input_validation_middleware))
                .layer(axum::middleware::from_fn(middleware::security::threat_detection_middleware))
                .layer(axum::middleware::from_fn_with_state(
                    state.rate_limiter.clone(),
                    middleware::security::rate_limit_middleware,
                ))
                .layer(TraceLayer::new_for_http())
                .layer(CompressionLayer::new())
                .layer(
                    CorsLayer::new()
                        .allow_origin(Any)
                        .allow_methods(Any)
                        .allow_headers(Any)
                )
                .layer(axum::Extension(auth_arc))
        )
        .with_state(state);

    // ── Serve ─────────────────────────────────────────────────────────────────
    let listener = tokio::net::TcpListener::bind(&config.bind_addr).await?;
    info!("🔐 Secret Config Service ready at http://{}", config.bind_addr);

    axum::serve(listener, app)
        .with_graceful_shutdown(shutdown_signal())
        .await?;

    Ok(())
}

async fn shutdown_signal() {
    use tokio::signal;
    let ctrl_c = async {
        signal::ctrl_c().await.expect("failed to install CTRL+C handler");
    };

    #[cfg(unix)]
    let terminate = async {
        signal::unix::signal(signal::unix::SignalKind::terminate())
            .expect("failed to install signal handler")
            .recv()
            .await;
    };

    #[cfg(not(unix))]
    let terminate = std::future::pending::<()>();

    tokio::select! {
        _ = ctrl_c => info!("Received CTRL+C, shutting down"),
        _ = terminate => info!("Received SIGTERM, shutting down"),
    }
}
