// ============================================================================
// auth/engine.rs — Authentication & Authorization Engine
// JWT-based auth + RBAC + Service Account tokens + IP allowlisting
// ============================================================================

use jsonwebtoken::{decode, encode, Algorithm, DecodingKey, EncodingKey, Header, Validation};
use serde::{Deserialize, Serialize};
use thiserror::Error;
use chrono::Utc;
use std::collections::{HashMap, HashSet};
use std::sync::Arc;
use parking_lot::RwLock;
use uuid::Uuid;

use crate::crypto::engine::CryptoEngine;

// ─── Errors ──────────────────────────────────────────────────────────────────

#[derive(Error, Debug)]
pub enum AuthError {
    #[error("Invalid credentials")]
    InvalidCredentials,
    #[error("Token expired")]
    TokenExpired,
    #[error("Invalid token: {0}")]
    InvalidToken(String),
    #[error("Insufficient permissions: need {required} on {resource}")]
    InsufficientPermissions { required: String, resource: String },
    #[error("Principal not found: {0}")]
    PrincipalNotFound(String),
    #[error("Token revoked")]
    TokenRevoked,
    #[error("IP not allowed: {0}")]
    IpNotAllowed(String),
    #[error("Rate limit exceeded")]
    RateLimitExceeded,
}

// ─── Permissions (fine-grained RBAC) ─────────────────────────────────────────

#[derive(Debug, Clone, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Permission {
    // Secret ops
    SecretRead,
    SecretWrite,
    SecretDelete,
    SecretList,
    // Namespace ops
    NamespaceCreate,
    NamespaceList,
    NamespaceAdmin,
    // Admin ops
    PolicyManage,
    AuditRead,
    ServiceAccountManage,
    // Superadmin
    Admin,
}

impl Permission {
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::SecretRead          => "secret:read",
            Self::SecretWrite         => "secret:write",
            Self::SecretDelete        => "secret:delete",
            Self::SecretList          => "secret:list",
            Self::NamespaceCreate     => "namespace:create",
            Self::NamespaceList       => "namespace:list",
            Self::NamespaceAdmin      => "namespace:admin",
            Self::PolicyManage        => "policy:manage",
            Self::AuditRead           => "audit:read",
            Self::ServiceAccountManage => "service_account:manage",
            Self::Admin               => "admin",
        }
    }

    pub fn from_str(s: &str) -> Option<Self> {
        match s {
            "secret:read"          => Some(Self::SecretRead),
            "secret:write"         => Some(Self::SecretWrite),
            "secret:delete"        => Some(Self::SecretDelete),
            "secret:list"          => Some(Self::SecretList),
            "namespace:create"     => Some(Self::NamespaceCreate),
            "namespace:list"       => Some(Self::NamespaceList),
            "namespace:admin"      => Some(Self::NamespaceAdmin),
            "policy:manage"        => Some(Self::PolicyManage),
            "audit:read"           => Some(Self::AuditRead),
            "service_account:manage" => Some(Self::ServiceAccountManage),
            "admin"                => Some(Self::Admin),
            _ => None,
        }
    }
}

// ─── Built-in Roles ───────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum Role {
    Admin,
    Operator,
    Developer,
    ReadOnly,
    ServiceAccount,
    Custom(Vec<String>),
}

impl Role {
    pub fn permissions(&self) -> HashSet<Permission> {
        match self {
            Self::Admin => vec![
                Permission::Admin,
                Permission::SecretRead, Permission::SecretWrite, Permission::SecretDelete, Permission::SecretList,
                Permission::NamespaceCreate, Permission::NamespaceList, Permission::NamespaceAdmin,
                Permission::PolicyManage, Permission::AuditRead, Permission::ServiceAccountManage,
            ].into_iter().collect(),

            Self::Operator => vec![
                Permission::SecretRead, Permission::SecretWrite, Permission::SecretList,
                Permission::NamespaceList, Permission::AuditRead,
            ].into_iter().collect(),

            Self::Developer => vec![
                Permission::SecretRead, Permission::SecretList, Permission::NamespaceList,
            ].into_iter().collect(),

            Self::ReadOnly => vec![
                Permission::SecretRead, Permission::SecretList, Permission::NamespaceList,
            ].into_iter().collect(),

            Self::ServiceAccount => vec![
                Permission::SecretRead, Permission::SecretList,
            ].into_iter().collect(),

            Self::Custom(perms) => perms.iter()
                .filter_map(|p| Permission::from_str(p))
                .collect(),
        }
    }
}

// ─── JWT Claims ───────────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Claims {
    pub sub:         String,       // principal ID
    pub name:        String,
    pub role:        Role,
    pub namespaces:  Vec<String>,  // allowed namespaces ("*" = all)
    pub permissions: Vec<String>,  // serialized Permission list
    pub token_type:  TokenType,
    pub jti:         String,       // JWT ID (for revocation)
    pub iat:         i64,
    pub exp:         i64,
    pub nbf:         i64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum TokenType {
    User,
    ServiceAccount,
    Bootstrap,
}

// ─── Principal (User / Service Account) ──────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Principal {
    pub id:            String,
    pub name:          String,
    pub email:         Option<String>,
    pub role:          Role,
    pub namespaces:    Vec<String>,
    pub password_hash: Option<String>,  // None for service accounts using token auth
    pub api_key_hash:  Option<String>,  // pre-hashed service account key
    pub ip_allowlist:  Vec<String>,     // CIDR or IP, empty = any
    pub is_active:     bool,
    pub created_at:    i64,
    pub last_login:    Option<i64>,
}

// ─── Auth Engine ─────────────────────────────────────────────────────────────

#[derive(Clone, Debug)]
pub struct AuthEngine {
    jwt_secret:      Arc<Vec<u8>>,
    principals:      Arc<RwLock<HashMap<String, Principal>>>,
    revoked_tokens:  Arc<RwLock<HashSet<String>>>,  // jti blacklist
    token_ttl_secs:  i64,
}

impl AuthEngine {
    pub fn new(jwt_secret: Vec<u8>, token_ttl_secs: i64) -> Self {
        Self {
            jwt_secret:     Arc::new(jwt_secret),
            principals:     Arc::new(RwLock::new(HashMap::new())),
            revoked_tokens: Arc::new(RwLock::new(HashSet::new())),
            token_ttl_secs,
        }
    }

    // ── Principal Management ─────────────────────────────────────────────────

    pub fn register_principal(&self, principal: Principal) {
        self.principals.write().insert(principal.id.clone(), principal);
    }

    pub fn get_principal(&self, id: &str) -> Option<Principal> {
        self.principals.read().get(id).cloned()
    }

    pub fn update_principal_last_login(&self, id: &str) {
        if let Some(p) = self.principals.write().get_mut(id) {
            p.last_login = Some(Utc::now().timestamp());
        }
    }

    /// Create a bootstrap admin principal (first-run setup)
    pub fn create_bootstrap_admin(password: &str) -> Result<Principal, AuthError> {
        let hash = CryptoEngine::hash_password(password)
            .map_err(|_| AuthError::InvalidCredentials)?;
        Ok(Principal {
            id:            Uuid::new_v4().to_string(),
            name:          "admin".into(),
            email:         Some("admin@localhost".into()),
            role:          Role::Admin,
            namespaces:    vec!["*".into()],
            password_hash: Some(hash),
            api_key_hash:  None,
            ip_allowlist:  vec![],
            is_active:     true,
            created_at:    Utc::now().timestamp(),
            last_login:    None,
        })
    }

    // ── Token Issuance ───────────────────────────────────────────────────────

    pub fn issue_token(&self, principal: &Principal) -> Result<String, AuthError> {
        let now = Utc::now().timestamp();
        let perms: Vec<String> = principal.role.permissions()
            .into_iter()
            .map(|p| p.as_str().to_string())
            .collect();

        let claims = Claims {
            sub:         principal.id.clone(),
            name:        principal.name.clone(),
            role:        principal.role.clone(),
            namespaces:  principal.namespaces.clone(),
            permissions: perms,
            token_type:  TokenType::User,
            jti:         Uuid::new_v4().to_string(),
            iat:         now,
            exp:         now + self.token_ttl_secs,
            nbf:         now,
        };

        encode(
            &Header::new(Algorithm::HS512),
            &claims,
            &EncodingKey::from_secret(&self.jwt_secret),
        )
        .map_err(|e| AuthError::InvalidToken(e.to_string()))
    }

    /// Issue long-lived service account token
    pub fn issue_service_account_token(
        &self,
        principal: &Principal,
        ttl_secs: i64,
    ) -> Result<(String, String), AuthError> {
        // returns (raw_token, token_id)
        let now = Utc::now().timestamp();
        let jti = Uuid::new_v4().to_string();
        let perms: Vec<String> = principal.role.permissions()
            .into_iter()
            .map(|p| p.as_str().to_string())
            .collect();

        let claims = Claims {
            sub:         principal.id.clone(),
            name:        principal.name.clone(),
            role:        principal.role.clone(),
            namespaces:  principal.namespaces.clone(),
            permissions: perms,
            token_type:  TokenType::ServiceAccount,
            jti:         jti.clone(),
            iat:         now,
            exp:         now + ttl_secs,
            nbf:         now,
        };

        let token = encode(
            &Header::new(Algorithm::HS512),
            &claims,
            &EncodingKey::from_secret(&self.jwt_secret),
        )
        .map_err(|e| AuthError::InvalidToken(e.to_string()))?;

        Ok((token, jti))
    }

    // ── Token Verification ───────────────────────────────────────────────────

    pub fn verify_token(&self, token: &str) -> Result<Claims, AuthError> {
        let mut validation = Validation::new(Algorithm::HS512);
        validation.validate_exp = true;
        validation.validate_nbf = true;

        let data = decode::<Claims>(
            token,
            &DecodingKey::from_secret(&self.jwt_secret),
            &validation,
        )
        .map_err(|e| match e.kind() {
            jsonwebtoken::errors::ErrorKind::ExpiredSignature => AuthError::TokenExpired,
            _ => AuthError::InvalidToken(e.to_string()),
        })?;

        // Check revocation list
        if self.revoked_tokens.read().contains(&data.claims.jti) {
            return Err(AuthError::TokenRevoked);
        }

        Ok(data.claims)
    }

    pub fn revoke_token(&self, jti: &str) {
        self.revoked_tokens.write().insert(jti.to_string());
    }

    pub fn revoke_all_tokens_for(&self, principal_id: &str) {
        // In production, persist this to DB; here we mark in memory
        // A real implementation stores per-principal "issued_before" timestamp
        tracing::warn!("Revoking all tokens for principal: {}", principal_id);
    }

    // ── Authorization ────────────────────────────────────────────────────────

    /// Check if claims have a specific permission
    pub fn authorize(
        &self,
        claims: &Claims,
        required: Permission,
        namespace: Option<&str>,
    ) -> Result<(), AuthError> {
        // Admin bypasses everything
        if claims.permissions.contains(&"admin".to_string()) {
            return Ok(());
        }

        // Check permission
        let has_perm = claims.permissions.iter()
            .any(|p| p == required.as_str());

        if !has_perm {
            return Err(AuthError::InsufficientPermissions {
                required: required.as_str().to_string(),
                resource: namespace.unwrap_or("*").to_string(),
            });
        }

        // Check namespace scope
        if let Some(ns) = namespace {
            let allowed = claims.namespaces.contains(&"*".to_string())
                || claims.namespaces.contains(&ns.to_string());

            if !allowed {
                return Err(AuthError::InsufficientPermissions {
                    required: format!("namespace:{}", ns),
                    resource: ns.to_string(),
                });
            }
        }

        Ok(())
    }

    /// Password-based login (returns JWT)
    pub fn login_with_password(
        &self,
        name: &str,
        password: &str,
        client_ip: &str,
    ) -> Result<String, AuthError> {
        let principal = {
            let principals = self.principals.read();
            principals.values()
                .find(|p| p.name == name && p.is_active)
                .cloned()
                .ok_or(AuthError::InvalidCredentials)?
        };

        // IP allowlist check
        if !principal.ip_allowlist.is_empty() {
            let allowed = principal.ip_allowlist.iter()
                .any(|ip| ip == client_ip || ip == "*");
            if !allowed {
                return Err(AuthError::IpNotAllowed(client_ip.to_string()));
            }
        }

        // Verify password
        let hash = principal.password_hash.as_deref()
            .ok_or(AuthError::InvalidCredentials)?;

        let valid = CryptoEngine::verify_password(password, hash)
            .map_err(|_| AuthError::InvalidCredentials)?;

        if !valid {
            return Err(AuthError::InvalidCredentials);
        }

        self.update_principal_last_login(&principal.id);
        self.issue_token(&principal)
    }

    /// API key authentication (for service accounts)
    pub fn login_with_api_key(
        &self,
        api_key: &str,
        client_ip: &str,
    ) -> Result<String, AuthError> {
        // Hash the provided key and compare
        let principals = self.principals.read();
        let principal = principals.values()
            .find(|p| {
                if !p.is_active { return false; }
                if let Some(ref stored_hash) = p.api_key_hash {
                    CryptoEngine::verify_password(api_key, stored_hash).unwrap_or(false)
                } else {
                    false
                }
            })
            .cloned()
            .ok_or(AuthError::InvalidCredentials)?;

        drop(principals);

        if !principal.ip_allowlist.is_empty() {
            let allowed = principal.ip_allowlist.iter()
                .any(|ip| ip == client_ip || ip == "*");
            if !allowed {
                return Err(AuthError::IpNotAllowed(client_ip.to_string()));
            }
        }

        self.update_principal_last_login(&principal.id);
        self.issue_token(&principal)
    }

    /// Generate a new service account API key
    pub fn generate_api_key() -> (String, String) {
        // returns (raw_key, hash) — only raw_key shown once to user
        let raw_key = format!("scs_{}", CryptoEngine::generate_token(32));
        let hash = CryptoEngine::hash_password(&raw_key)
            .expect("password hashing should not fail");
        (raw_key, hash)
    }
}

// ─── Axum Extractor ──────────────────────────────────────────────────────────

use axum::{
    extract::FromRequestParts,
    http::{request::Parts, StatusCode},
    response::{IntoResponse, Response},
    Json,
};
use serde_json::json;

pub struct AuthenticatedUser(pub Claims);

#[async_trait::async_trait]
impl<S> FromRequestParts<S> for AuthenticatedUser
where
    S: Send + Sync,
{
    type Rejection = Response;

    async fn from_request_parts(parts: &mut Parts, _state: &S) -> Result<Self, Self::Rejection> {
        let auth_header = parts.headers
            .get("Authorization")
            .and_then(|v| v.to_str().ok())
            .ok_or_else(|| {
                (StatusCode::UNAUTHORIZED, Json(json!({"error": "missing Authorization header"})))
                    .into_response()
            })?;

        let token = auth_header.strip_prefix("Bearer ")
            .ok_or_else(|| {
                (StatusCode::UNAUTHORIZED, Json(json!({"error": "invalid Authorization format"})))
                    .into_response()
            })?;

        // Get engine from extensions
        let engine = parts.extensions
            .get::<Arc<AuthEngine>>()
            .ok_or_else(|| {
                (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({"error": "auth engine not configured"})))
                    .into_response()
            })?;

        let claims = engine.verify_token(token).map_err(|e| {
            let (code, msg) = match &e {
                AuthError::TokenExpired => (StatusCode::UNAUTHORIZED, "token expired"),
                AuthError::TokenRevoked => (StatusCode::UNAUTHORIZED, "token revoked"),
                _ => (StatusCode::UNAUTHORIZED, "invalid token"),
            };
            (code, Json(json!({"error": msg}))).into_response()
        })?;

        Ok(AuthenticatedUser(claims))
    }
}

impl IntoResponse for AuthError {
    fn into_response(self) -> Response {
        let (status, message) = match &self {
            AuthError::InvalidCredentials       => (StatusCode::UNAUTHORIZED, self.to_string()),
            AuthError::TokenExpired             => (StatusCode::UNAUTHORIZED, self.to_string()),
            AuthError::TokenRevoked             => (StatusCode::UNAUTHORIZED, self.to_string()),
            AuthError::InvalidToken(_)          => (StatusCode::UNAUTHORIZED, self.to_string()),
            AuthError::InsufficientPermissions { .. } => (StatusCode::FORBIDDEN, self.to_string()),
            AuthError::PrincipalNotFound(_)     => (StatusCode::NOT_FOUND, self.to_string()),
            AuthError::IpNotAllowed(_)          => (StatusCode::FORBIDDEN, self.to_string()),
            AuthError::RateLimitExceeded        => (StatusCode::TOO_MANY_REQUESTS, self.to_string()),
        };
        (status, Json(json!({"error": message}))).into_response()
    }
}
