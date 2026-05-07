// ============================================================================
// middleware/security.rs — Security Middleware Stack
//
// Layers (applied in order):
//   1. TLS enforcement / HTTPS redirect
//   2. Security headers (CSP, HSTS, X-Frame, etc.)
//   3. Request size limiting
//   4. Input sanitization & injection detection
//   5. Rate limiting (IP + principal)
//   6. Threat detection (anomaly scoring)
//   7. Request ID injection (for tracing)
// ============================================================================

use axum::{
    body::Body,
    extract::Request,
    http::{header, HeaderMap, HeaderName, HeaderValue, StatusCode},
    middleware::Next,
    response::{IntoResponse, Response},
    Json,
};
use serde_json::json;
use std::sync::Arc;
use uuid::Uuid;
use tracing::{warn, error, debug};

use crate::ratelimit::engine::{RateLimiter, RateLimitError};

// ─── Security Header Names ────────────────────────────────────────────────────

static X_REQUEST_ID:             HeaderName = HeaderName::from_static("x-request-id");
static X_CONTENT_TYPE_OPTIONS:   HeaderName = HeaderName::from_static("x-content-type-options");
static X_FRAME_OPTIONS:          HeaderName = HeaderName::from_static("x-frame-options");
static X_XSS_PROTECTION:         HeaderName = HeaderName::from_static("x-xss-protection");
static STRICT_TRANSPORT:         HeaderName = HeaderName::from_static("strict-transport-security");
static CONTENT_SECURITY_POLICY:  HeaderName = HeaderName::from_static("content-security-policy");
static REFERRER_POLICY:          HeaderName = HeaderName::from_static("referrer-policy");
static PERMISSIONS_POLICY:       HeaderName = HeaderName::from_static("permissions-policy");
static CACHE_CONTROL:            HeaderName = HeaderName::from_static("cache-control");
static X_ROBOTS_TAG:             HeaderName = HeaderName::from_static("x-robots-tag");
static X_RATELIMIT_LIMIT:        HeaderName = HeaderName::from_static("x-ratelimit-limit");
static X_RATELIMIT_REMAINING:    HeaderName = HeaderName::from_static("x-ratelimit-remaining");
static X_RATELIMIT_RESET:        HeaderName = HeaderName::from_static("x-ratelimit-reset");

// ─── Request ID Middleware ────────────────────────────────────────────────────

pub async fn request_id_middleware(
    mut req: Request,
    next: Next,
) -> Response {
    let request_id = req.headers()
        .get(&X_REQUEST_ID)
        .and_then(|v| v.to_str().ok())
        .map(String::from)
        .unwrap_or_else(|| Uuid::new_v4().to_string());

    req.headers_mut().insert(
        X_REQUEST_ID.clone(),
        HeaderValue::from_str(&request_id).unwrap(),
    );

    // Inject for downstream use
    req.extensions_mut().insert(RequestId(request_id.clone()));

    let mut response = next.run(req).await;
    response.headers_mut().insert(
        X_REQUEST_ID.clone(),
        HeaderValue::from_str(&request_id).unwrap(),
    );
    response
}

#[derive(Clone, Debug)]
pub struct RequestId(pub String);

// ─── Security Headers Middleware ──────────────────────────────────────────────

pub async fn security_headers_middleware(
    req: Request,
    next: Next,
) -> Response {
    let mut response = next.run(req).await;
    let headers = response.headers_mut();

    // Prevent MIME sniffing
    headers.insert(&X_CONTENT_TYPE_OPTIONS, HeaderValue::from_static("nosniff"));

    // Prevent clickjacking
    headers.insert(&X_FRAME_OPTIONS, HeaderValue::from_static("DENY"));

    // Legacy XSS filter
    headers.insert(&X_XSS_PROTECTION, HeaderValue::from_static("1; mode=block"));

    // HSTS: force HTTPS for 1 year, include subdomains
    headers.insert(
        &STRICT_TRANSPORT,
        HeaderValue::from_static("max-age=31536000; includeSubDomains; preload"),
    );

    // CSP: this is an API service, no HTML rendering needed
    headers.insert(
        &CONTENT_SECURITY_POLICY,
        HeaderValue::from_static("default-src 'none'; frame-ancestors 'none'"),
    );

    // Don't leak referrer
    headers.insert(&REFERRER_POLICY, HeaderValue::from_static("no-referrer"));

    // Disable browser features
    headers.insert(
        &PERMISSIONS_POLICY,
        HeaderValue::from_static("camera=(), microphone=(), geolocation=(), payment=()"),
    );

    // Never cache secret responses
    headers.insert(
        &CACHE_CONTROL,
        HeaderValue::from_static("no-store, no-cache, must-revalidate, private"),
    );

    // Tell crawlers to stay away
    headers.insert(&X_ROBOTS_TAG, HeaderValue::from_static("noindex, nofollow, noarchive"));

    // Remove server fingerprint
    headers.remove(header::SERVER);
    headers.remove("x-powered-by");

    response
}

// ─── Request Size Limiter ─────────────────────────────────────────────────────

pub async fn request_size_middleware(
    req: Request,
    next: Next,
) -> Response {
    const MAX_BODY_BYTES: usize = 1 * 1024 * 1024; // 1 MiB

    if let Some(content_length) = req.headers()
        .get(header::CONTENT_LENGTH)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.parse::<usize>().ok())
    {
        if content_length > MAX_BODY_BYTES {
            return (
                StatusCode::PAYLOAD_TOO_LARGE,
                Json(json!({
                    "error": "request body too large",
                    "max_bytes": MAX_BODY_BYTES,
                })),
            ).into_response();
        }
    }

    next.run(req).await
}

// ─── Input Validation Middleware ──────────────────────────────────────────────

/// Detect common injection patterns in URL path and query string
pub async fn input_validation_middleware(
    req: Request,
    next: Next,
) -> Response {
    let path = req.uri().path();
    let query = req.uri().query().unwrap_or("");
    let full = format!("{} {}", path, query);

    if contains_injection(&full) {
        warn!("Injection attempt detected in request: {} {}", req.method(), path);
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "invalid request" })),
        ).into_response();
    }

    next.run(req).await
}

fn contains_injection(input: &str) -> bool {
    let lower = input.to_lowercase();

    // SQL injection patterns
    let sql_patterns = [
        "--", "/*", "*/", "xp_", "sp_", "exec(", "execute(",
        "select ", "insert ", "update ", "delete ", "drop ",
        "union ", "or 1=1", "' or '", "1' or '1'='1",
    ];

    // Path traversal
    let path_patterns = ["../", "..\\", "%2e%2e", "%252e"];

    // Template / expression injection
    let template_patterns = ["{{", "}}", "${", "#{", "<%", "%>"];

    // Null byte injection
    let null_patterns = ["\x00", "%00"];

    for pat in sql_patterns.iter()
        .chain(path_patterns.iter())
        .chain(template_patterns.iter())
        .chain(null_patterns.iter())
    {
        if lower.contains(pat) {
            return true;
        }
    }

    false
}

// ─── Rate Limiting Middleware ─────────────────────────────────────────────────

#[derive(Clone)]
pub struct RateLimitLayer {
    pub limiter: Arc<RateLimiter>,
}

impl RateLimitLayer {
    pub fn new(limiter: Arc<RateLimiter>) -> Self {
        Self { limiter }
    }
}

pub async fn rate_limit_middleware(
    axum::extract::State(limiter): axum::extract::State<Arc<RateLimiter>>,
    req: Request,
    next: Next,
) -> Response {
    let client_ip = extract_client_ip(req.headers());
    let is_auth = req.uri().path().starts_with("/auth/");

    // Get principal from extensions if already authenticated
    let principal_id = req.extensions()
        .get::<crate::auth::engine::Claims>()
        .map(|c| c.sub.as_str())
        .map(String::from);

    match limiter.check_request(&client_ip, principal_id.as_deref(), is_auth) {
        Ok(info) => {
            let mut response = next.run(req).await;
            let headers = response.headers_mut();
            let _ = headers.insert(
                X_RATELIMIT_LIMIT.clone(),
                HeaderValue::from(info.limit),
            );
            let _ = headers.insert(
                X_RATELIMIT_REMAINING.clone(),
                HeaderValue::from(info.remaining),
            );
            let _ = headers.insert(
                X_RATELIMIT_RESET.clone(),
                HeaderValue::from(info.reset_secs),
            );
            response
        }
        Err(RateLimitError::Exceeded { retry_after_secs, limit, .. }) => {
            warn!("Rate limit exceeded for IP: {}", client_ip);
            let mut resp = (
                StatusCode::TOO_MANY_REQUESTS,
                Json(json!({
                    "error": "rate limit exceeded",
                    "retry_after_secs": retry_after_secs,
                })),
            ).into_response();
            resp.headers_mut().insert(
                header::RETRY_AFTER,
                HeaderValue::from(retry_after_secs),
            );
            resp.headers_mut().insert(
                X_RATELIMIT_LIMIT.clone(),
                HeaderValue::from(limit),
            );
            resp
        }
        Err(RateLimitError::Banned { ban_expires_at, reason }) => {
            error!("Banned IP attempted access: {} — {}", client_ip, reason);
            (
                StatusCode::FORBIDDEN,
                Json(json!({
                    "error": "access denied",
                    "ban_expires_at": ban_expires_at,
                })),
            ).into_response()
        }
    }
}

fn extract_client_ip(headers: &HeaderMap) -> String {
    headers.get("cf-connecting-ip")         // Cloudflare
        .or_else(|| headers.get("x-forwarded-for"))
        .or_else(|| headers.get("x-real-ip"))
        .and_then(|v| v.to_str().ok())
        .and_then(|s| s.split(',').next())
        .unwrap_or("unknown")
        .trim()
        .to_string()
}

// ─── Threat Detection Middleware ──────────────────────────────────────────────

/// Score incoming requests for suspicious patterns
/// High score → log + potentially block
pub async fn threat_detection_middleware(
    req: Request,
    next: Next,
) -> Response {
    let mut threat_score: u32 = 0;
    let mut threat_reasons: Vec<&str> = Vec::new();

    let ua = req.headers()
        .get(header::USER_AGENT)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("");

    // Scanner / bot detection
    let suspicious_agents = [
        "sqlmap", "nikto", "nmap", "masscan", "zgrab",
        "nuclei", "dirsearch", "gobuster", "wfuzz", "hydra",
        "metasploit", "burpsuite", "acunetix", "nessus",
    ];
    let ua_lower = ua.to_lowercase();
    for scanner in suspicious_agents {
        if ua_lower.contains(scanner) {
            threat_score += 50;
            threat_reasons.push("known scanner user-agent");
            break;
        }
    }

    // Empty / missing User-Agent (common in automated attacks)
    if ua.is_empty() {
        threat_score += 10;
        threat_reasons.push("empty user-agent");
    }

    // Extremely long header values (header injection / overflow attempt)
    for (_, val) in req.headers().iter() {
        if val.len() > 8192 {
            threat_score += 30;
            threat_reasons.push("oversized header value");
            break;
        }
    }

    // Suspicious path components
    let path = req.uri().path();
    let suspicious_paths = [
        "/.env", "/.git", "/wp-admin", "/phpinfo",
        "/admin/config", "/.well-known/security", "/actuator",
        "/console", "/.aws", "/config.json",
    ];
    for sp in suspicious_paths {
        if path.starts_with(sp) {
            threat_score += 40;
            threat_reasons.push("suspicious path probe");
            break;
        }
    }

    if threat_score >= 50 {
        warn!(
            score = threat_score,
            reasons = ?threat_reasons,
            path = path,
            ua = ua,
            "High threat score request blocked"
        );
        return (
            StatusCode::FORBIDDEN,
            Json(json!({ "error": "access denied" })),
        ).into_response();
    }

    if threat_score >= 20 {
        warn!(
            score = threat_score,
            reasons = ?threat_reasons,
            "Suspicious request — elevated threat score"
        );
    }

    next.run(req).await
}

// ─── HTTPS Redirect Middleware ────────────────────────────────────────────────

pub async fn https_redirect_middleware(
    req: Request,
    next: Next,
) -> Response {
    // Check if we're behind a proxy and the original was HTTP
    let proto = req.headers()
        .get("x-forwarded-proto")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("https");

    if proto == "http" {
        let host = req.headers()
            .get(header::HOST)
            .and_then(|v| v.to_str().ok())
            .unwrap_or("localhost");
        let path_and_query = req.uri()
            .path_and_query()
            .map(|p| p.as_str())
            .unwrap_or("/");
        let https_url = format!("https://{}{}", host, path_and_query);

        return (
            StatusCode::PERMANENT_REDIRECT,
            [(header::LOCATION, https_url)],
        ).into_response();
    }

    next.run(req).await
}

// ─── Timeout Middleware ───────────────────────────────────────────────────────

pub async fn timeout_middleware(
    req: Request,
    next: Next,
) -> Response {
    let timeout = tokio::time::timeout(
        std::time::Duration::from_secs(30),
        next.run(req),
    );

    match timeout.await {
        Ok(response) => response,
        Err(_) => (
            StatusCode::GATEWAY_TIMEOUT,
            Json(json!({ "error": "request timeout" })),
        ).into_response(),
    }
}
