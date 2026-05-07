// ============================================================================
// api/handlers.rs — REST API Handlers
// Full CRUD for secrets, namespaces, auth, and admin ops
// ============================================================================

use axum::{
    extract::{Path, Query, State, Extension},
    http::{StatusCode, HeaderMap},
    response::{IntoResponse, Response},
    Json,
};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::sync::Arc;
use base64::{Engine as _, engine::general_purpose::STANDARD};

use crate::{
    AppState,
    auth::engine::{AuthenticatedUser, AuthEngine, Permission, Role, Principal},
    storage::vault::{CreateSecretRequest, UpdateSecretRequest},
    audit::logger::{AuditAction, AuditEventBuilder},
};

// ─── Helpers ─────────────────────────────────────────────────────────────────

fn client_ip(headers: &HeaderMap) -> String {
    headers.get("X-Forwarded-For")
        .or_else(|| headers.get("X-Real-IP"))
        .and_then(|v| v.to_str().ok())
        .and_then(|s| s.split(',').next())
        .unwrap_or("unknown")
        .trim()
        .to_string()
}

fn user_agent(headers: &HeaderMap) -> String {
    headers.get("User-Agent")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("unknown")
        .to_string()
}

fn api_error(status: StatusCode, message: impl Into<String>) -> Response {
    (status, Json(json!({"error": message.into()}))).into_response()
}

// ─── Auth Handlers ────────────────────────────────────────────────────────────

#[derive(Deserialize)]
pub struct LoginRequest {
    pub username: String,
    pub password: String,
}

#[derive(Serialize)]
pub struct LoginResponse {
    pub token:      String,
    pub token_type: String,
    pub expires_in: i64,
}

pub async fn login(
    State(state): State<Arc<AppState>>,
    headers: HeaderMap,
    Json(req): Json<LoginRequest>,
) -> Response {
    let ip = client_ip(&headers);
    let ua = user_agent(&headers);

    match state.auth.login_with_password(&req.username, &req.password, &ip) {
        Ok(token) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::Login)
                    .success()
                    .client_ip(&ip)
                    .user_agent(&ua)
                    .metadata("username", json!(req.username))
            ).await;

            Json(LoginResponse {
                token,
                token_type: "Bearer".into(),
                expires_in: state.config.token_ttl_secs,
            }).into_response()
        }
        Err(e) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::LoginFailed)
                    .failure(e.to_string())
                    .client_ip(&ip)
                    .metadata("username", json!(req.username))
            ).await;
            api_error(StatusCode::UNAUTHORIZED, "invalid credentials")
        }
    }
}

#[derive(Deserialize)]
pub struct ApiKeyLoginRequest {
    pub api_key: String,
}

pub async fn login_api_key(
    State(state): State<Arc<AppState>>,
    headers: HeaderMap,
    Json(req): Json<ApiKeyLoginRequest>,
) -> Response {
    let ip = client_ip(&headers);
    match state.auth.login_with_api_key(&req.api_key, &ip) {
        Ok(token) => Json(LoginResponse {
            token,
            token_type: "Bearer".into(),
            expires_in: state.config.token_ttl_secs,
        }).into_response(),
        Err(_) => api_error(StatusCode::UNAUTHORIZED, "invalid api key"),
    }
}

pub async fn logout(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    headers: HeaderMap,
) -> Response {
    state.auth.revoke_token(&claims.jti);
    let _ = state.audit.log(
        AuditEventBuilder::new()
            .action(AuditAction::Logout)
            .success()
            .principal(&claims.sub, &claims.name)
            .client_ip(client_ip(&headers))
    ).await;
    StatusCode::NO_CONTENT.into_response()
}

pub async fn whoami(
    AuthenticatedUser(claims): AuthenticatedUser,
) -> Json<Value> {
    Json(json!({
        "id":          claims.sub,
        "name":        claims.name,
        "role":        claims.role,
        "namespaces":  claims.namespaces,
        "permissions": claims.permissions,
        "exp":         claims.exp,
    }))
}

// ─── Namespace Handlers ───────────────────────────────────────────────────────

#[derive(Deserialize)]
pub struct CreateNamespaceRequest {
    pub name:        String,
    pub description: Option<String>,
}

pub async fn create_namespace(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    headers: HeaderMap,
    Json(req): Json<CreateNamespaceRequest>,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::NamespaceCreate, None) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    match state.vault.create_namespace(&req.name, req.description.as_deref(), &claims.sub).await {
        Ok(ns) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::NamespaceCreated)
                    .success()
                    .principal(&claims.sub, &claims.name)
                    .namespace(&req.name)
                    .client_ip(client_ip(&headers))
            ).await;
            (StatusCode::CREATED, Json(json!({
                "id": ns.id,
                "name": ns.name,
                "description": ns.description,
                "created_at": ns.created_at,
            }))).into_response()
        }
        Err(e) => api_error(StatusCode::BAD_REQUEST, e.to_string()),
    }
}

pub async fn list_namespaces(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::NamespaceList, None) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    match state.vault.list_namespaces().await {
        Ok(namespaces) => {
            let filtered: Vec<_> = namespaces.iter()
                .filter(|ns| {
                    claims.namespaces.contains(&"*".to_string())
                        || claims.namespaces.contains(&ns.name)
                })
                .map(|ns| json!({
                    "name": ns.name,
                    "description": ns.description,
                    "created_at": ns.created_at,
                }))
                .collect();
            Json(json!({ "namespaces": filtered, "total": filtered.len() })).into_response()
        }
        Err(e) => api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()),
    }
}

// ─── Secret Handlers ─────────────────────────────────────────────────────────

#[derive(Deserialize)]
pub struct CreateSecretBody {
    pub name:        String,
    pub value:       String,  // base64-encoded or plaintext
    pub encoding:    Option<String>,  // "base64" | "plaintext"
    pub description: Option<String>,
    pub secret_type: Option<String>,
    pub tags:        Option<Vec<String>>,
    pub expires_at:  Option<i64>,
}

pub async fn create_secret(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Path(namespace): Path<String>,
    headers: HeaderMap,
    Json(req): Json<CreateSecretBody>,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::SecretWrite, Some(&namespace)) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    // Decode value
    let value_bytes = match req.encoding.as_deref() {
        Some("base64") => match STANDARD.decode(&req.value) {
            Ok(b) => b,
            Err(_) => return api_error(StatusCode::BAD_REQUEST, "invalid base64 value"),
        },
        _ => req.value.as_bytes().to_vec(),
    };

    let create_req = CreateSecretRequest {
        namespace:   namespace.clone(),
        name:        req.name.clone(),
        value:       value_bytes,
        description: req.description,
        secret_type: req.secret_type.unwrap_or_else(|| "generic".into()),
        tags:        req.tags.unwrap_or_default(),
        expires_at:  req.expires_at,
        created_by:  claims.sub.clone(),
    };

    match state.vault.create_secret(create_req, state.config.master_password.as_bytes()).await {
        Ok(summary) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::SecretCreated)
                    .success()
                    .principal(&claims.sub, &claims.name)
                    .namespace(&namespace)
                    .resource(&req.name)
                    .client_ip(client_ip(&headers))
            ).await;
            (StatusCode::CREATED, Json(json!({
                "id":          summary.id,
                "namespace":   summary.namespace,
                "name":        summary.name,
                "description": summary.description,
                "secret_type": summary.secret_type,
                "tags":        summary.tags,
                "version":     summary.version,
                "created_at":  summary.created_at,
                "expires_at":  summary.expires_at,
            }))).into_response()
        }
        Err(e) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::SecretCreated)
                    .failure(e.to_string())
                    .principal(&claims.sub, &claims.name)
                    .namespace(&namespace)
                    .resource(&req.name)
            ).await;
            api_error(StatusCode::BAD_REQUEST, e.to_string())
        }
    }
}

#[derive(Deserialize)]
pub struct GetSecretQuery {
    pub encoding: Option<String>,  // "base64" | "plaintext" (default)
}

pub async fn get_secret(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Path((namespace, name)): Path<(String, String)>,
    Query(q): Query<GetSecretQuery>,
    headers: HeaderMap,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::SecretRead, Some(&namespace)) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    match state.vault.get_secret_value(&namespace, &name, state.config.master_password.as_bytes()).await {
        Ok(value) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::SecretRead)
                    .success()
                    .principal(&claims.sub, &claims.name)
                    .namespace(&namespace)
                    .resource(&name)
                    .client_ip(client_ip(&headers))
                    .user_agent(user_agent(&headers))
            ).await;

            let encoded = match q.encoding.as_deref() {
                Some("base64") => STANDARD.encode(&value),
                _ => String::from_utf8_lossy(&value).into_owned(),
            };

            Json(json!({
                "namespace": namespace,
                "name":      name,
                "value":     encoded,
                "encoding":  q.encoding.as_deref().unwrap_or("plaintext"),
            })).into_response()
        }
        Err(e) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::SecretRead)
                    .failure(e.to_string())
                    .principal(&claims.sub, &claims.name)
                    .namespace(&namespace)
                    .resource(&name)
            ).await;
            api_error(StatusCode::NOT_FOUND, e.to_string())
        }
    }
}

#[derive(Deserialize)]
pub struct UpdateSecretBody {
    pub value:       String,
    pub encoding:    Option<String>,
    pub description: Option<String>,
}

pub async fn update_secret(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Path((namespace, name)): Path<(String, String)>,
    headers: HeaderMap,
    Json(req): Json<UpdateSecretBody>,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::SecretWrite, Some(&namespace)) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    let value_bytes = match req.encoding.as_deref() {
        Some("base64") => match STANDARD.decode(&req.value) {
            Ok(b) => b,
            Err(_) => return api_error(StatusCode::BAD_REQUEST, "invalid base64 value"),
        },
        _ => req.value.as_bytes().to_vec(),
    };

    let update_req = UpdateSecretRequest {
        namespace:   namespace.clone(),
        name:        name.clone(),
        new_value:   value_bytes,
        updated_by:  claims.sub.clone(),
        description: req.description,
    };

    match state.vault.update_secret(update_req, state.config.master_password.as_bytes()).await {
        Ok(summary) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::SecretUpdated)
                    .success()
                    .principal(&claims.sub, &claims.name)
                    .namespace(&namespace)
                    .resource(&name)
                    .client_ip(client_ip(&headers))
                    .metadata("new_version", json!(summary.version))
            ).await;
            Json(json!({
                "id":      summary.id,
                "version": summary.version,
                "updated_at": summary.updated_at,
            })).into_response()
        }
        Err(e) => api_error(StatusCode::BAD_REQUEST, e.to_string()),
    }
}

pub async fn delete_secret(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Path((namespace, name)): Path<(String, String)>,
    headers: HeaderMap,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::SecretDelete, Some(&namespace)) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    match state.vault.delete_secret(&namespace, &name, &claims.sub).await {
        Ok(_) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::SecretDeleted)
                    .success()
                    .principal(&claims.sub, &claims.name)
                    .namespace(&namespace)
                    .resource(&name)
                    .client_ip(client_ip(&headers))
            ).await;
            StatusCode::NO_CONTENT.into_response()
        }
        Err(e) => api_error(StatusCode::NOT_FOUND, e.to_string()),
    }
}

pub async fn list_secrets(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Path(namespace): Path<String>,
    Query(q): Query<ListSecretsQuery>,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::SecretList, Some(&namespace)) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    let tags_filter = q.tags.as_ref().map(|t| {
        t.split(',').map(String::from).collect::<Vec<_>>()
    });

    match state.vault.list_secrets(&namespace, tags_filter.as_deref()).await {
        Ok(secrets) => Json(json!({
            "namespace": namespace,
            "secrets":   secrets,
            "total":     secrets.len(),
        })).into_response(),
        Err(e) => api_error(StatusCode::BAD_REQUEST, e.to_string()),
    }
}

#[derive(Deserialize)]
pub struct ListSecretsQuery {
    pub tags: Option<String>,
}

pub async fn list_secret_versions(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Path((namespace, name)): Path<(String, String)>,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::SecretRead, Some(&namespace)) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    match state.vault.list_secret_versions(&namespace, &name).await {
        Ok(versions) => Json(json!({
            "namespace": namespace,
            "name":      name,
            "versions":  versions.iter().map(|(v, ts, by)| json!({
                "version":    v,
                "created_at": ts,
                "created_by": by,
            })).collect::<Vec<_>>(),
        })).into_response(),
        Err(e) => api_error(StatusCode::NOT_FOUND, e.to_string()),
    }
}

pub async fn get_secret_version_handler(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Path((namespace, name, version)): Path<(String, String, i64)>,
    Query(q): Query<GetSecretQuery>,
    headers: HeaderMap,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::SecretRead, Some(&namespace)) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    match state.vault.get_secret_version(&namespace, &name, version, state.config.master_password.as_bytes()).await {
        Ok(value) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::SecretVersionRead)
                    .success()
                    .principal(&claims.sub, &claims.name)
                    .namespace(&namespace)
                    .resource(&name)
                    .client_ip(client_ip(&headers))
                    .metadata("version", json!(version))
            ).await;

            let encoded = match q.encoding.as_deref() {
                Some("base64") => STANDARD.encode(&value),
                _ => String::from_utf8_lossy(&value).into_owned(),
            };
            Json(json!({ "name": name, "version": version, "value": encoded })).into_response()
        }
        Err(e) => api_error(StatusCode::NOT_FOUND, e.to_string()),
    }
}

// ── Batch get ────────────────────────────────────────────────────────────────

#[derive(Deserialize)]
pub struct BatchGetRequest {
    pub names: Vec<String>,
}

pub async fn batch_get_secrets(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Path(namespace): Path<String>,
    headers: HeaderMap,
    Json(req): Json<BatchGetRequest>,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::SecretRead, Some(&namespace)) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    match state.vault.batch_get_secrets(&namespace, &req.names, state.config.master_password.as_bytes()).await {
        Ok(map) => {
            let _ = state.audit.log(
                AuditEventBuilder::new()
                    .action(AuditAction::SecretBatchRead)
                    .success()
                    .principal(&claims.sub, &claims.name)
                    .namespace(&namespace)
                    .client_ip(client_ip(&headers))
                    .metadata("count", json!(map.len()))
            ).await;

            let result: serde_json::Map<String, Value> = map.iter()
                .map(|(k, v)| (k.clone(), json!(String::from_utf8_lossy(v).into_owned())))
                .collect();
            Json(json!({ "namespace": namespace, "secrets": result })).into_response()
        }
        Err(e) => api_error(StatusCode::BAD_REQUEST, e.to_string()),
    }
}

// ─── Audit Handlers ───────────────────────────────────────────────────────────

#[derive(Deserialize)]
pub struct AuditQueryParams {
    pub from_ts:      Option<i64>,
    pub to_ts:        Option<i64>,
    pub principal_id: Option<String>,
    pub namespace:    Option<String>,
    pub action:       Option<String>,
    pub limit:        Option<i64>,
}

pub async fn query_audit_log(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
    Query(q): Query<AuditQueryParams>,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::AuditRead, None) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    use crate::audit::logger::AuditFilter;
    let filter = AuditFilter {
        from_ts:      q.from_ts,
        to_ts:        q.to_ts,
        principal_id: q.principal_id,
        namespace:    q.namespace,
        action:       q.action,
        limit:        q.limit,
    };

    match state.audit.query(filter).await {
        Ok(entries) => Json(json!({ "entries": entries, "total": entries.len() })).into_response(),
        Err(e) => api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()),
    }
}

pub async fn verify_audit_chain(
    State(state): State<Arc<AppState>>,
    AuthenticatedUser(claims): AuthenticatedUser,
) -> Response {
    if let Err(e) = state.auth.authorize(&claims, Permission::Admin, None) {
        return api_error(StatusCode::FORBIDDEN, e.to_string());
    }

    match state.audit.verify_chain().await {
        Ok(result) => Json(result).into_response(),
        Err(e) => api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()),
    }
}

// ─── Health / Metrics ─────────────────────────────────────────────────────────

pub async fn health() -> Json<Value> {
    Json(json!({
        "status":  "ok",
        "service": "secret-config-service",
        "version": env!("CARGO_PKG_VERSION"),
    }))
}

pub async fn readiness(State(state): State<Arc<AppState>>) -> Response {
    // Quick DB ping
    match sqlx::query("SELECT 1").execute(&state.db_pool).await {
        Ok(_) => Json(json!({ "status": "ready" })).into_response(),
        Err(e) => (StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({ "status": "not ready", "reason": e.to_string() }))).into_response(),
    }
}
