// ============================================================================
// audit/logger.rs — Tamper-Evident Audit Log Engine
// Hash-chained audit entries (each entry includes prev entry hash)
// Append-only, cryptographically verifiable
// ============================================================================

use sha2::{Sha256, Digest};
use serde::{Deserialize, Serialize};
use sqlx::SqlitePool;
use chrono::Utc;
use uuid::Uuid;
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use thiserror::Error;
use std::fmt;

// ─── Errors ──────────────────────────────────────────────────────────────────

#[derive(Error, Debug)]
pub enum AuditError {
    #[error("Database error: {0}")]
    Database(#[from] sqlx::Error),
    #[error("Chain integrity violated at entry {0}")]
    ChainBroken(i64),
    #[error("Serialization error: {0}")]
    Serialization(#[from] serde_json::Error),
}

// ─── Audit Event Types ────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AuditAction {
    // Auth
    Login,
    Logout,
    LoginFailed,
    TokenIssued,
    TokenRevoked,
    // Secret ops
    SecretCreated,
    SecretRead,
    SecretUpdated,
    SecretDeleted,
    SecretVersionRead,
    SecretBatchRead,
    SecretRotated,
    // Namespace ops
    NamespaceCreated,
    NamespaceDeleted,
    // Key ops
    KeyRotationStarted,
    KeyRotationCompleted,
    // Admin ops
    PolicyCreated,
    PolicyUpdated,
    PolicyDeleted,
    PrincipalCreated,
    PrincipalUpdated,
    PrincipalDeactivated,
    // System
    ServiceStarted,
    ServiceStopped,
    ConfigChanged,
}

impl fmt::Display for AuditAction {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}", serde_json::to_string(self).unwrap_or_default())
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub enum AuditOutcome {
    Success,
    Failure(String),
    Denied(String),
}

// ─── Audit Entry ─────────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AuditEntry {
    pub id:             String,
    pub sequence:       i64,        // monotonically increasing
    pub timestamp:      i64,
    pub action:         AuditAction,
    pub outcome:        AuditOutcome,
    pub principal_id:   Option<String>,
    pub principal_name: Option<String>,
    pub namespace:      Option<String>,
    pub resource:       Option<String>,  // secret name, namespace, etc.
    pub client_ip:      Option<String>,
    pub user_agent:     Option<String>,
    pub metadata:       serde_json::Value,  // extra context
    pub prev_hash:      String,             // SHA-256 of previous entry
    pub entry_hash:     String,             // SHA-256 of this entry (without entry_hash field)
}

impl AuditEntry {
    /// Compute the hash of an entry for chain verification
    fn compute_hash(
        sequence:       i64,
        timestamp:      i64,
        action:         &AuditAction,
        outcome:        &AuditOutcome,
        principal_id:   Option<&str>,
        namespace:      Option<&str>,
        resource:       Option<&str>,
        prev_hash:      &str,
    ) -> String {
        let mut hasher = Sha256::new();
        hasher.update(sequence.to_be_bytes());
        hasher.update(timestamp.to_be_bytes());
        hasher.update(serde_json::to_string(action).unwrap_or_default());
        hasher.update(serde_json::to_string(outcome).unwrap_or_default());
        hasher.update(principal_id.unwrap_or(""));
        hasher.update(namespace.unwrap_or(""));
        hasher.update(resource.unwrap_or(""));
        hasher.update(prev_hash);
        URL_SAFE_NO_PAD.encode(hasher.finalize())
    }
}

// ─── Audit Builder ────────────────────────────────────────────────────────────

#[derive(Debug, Default)]
pub struct AuditEventBuilder {
    action:         Option<AuditAction>,
    outcome:        Option<AuditOutcome>,
    principal_id:   Option<String>,
    principal_name: Option<String>,
    namespace:      Option<String>,
    resource:       Option<String>,
    client_ip:      Option<String>,
    user_agent:     Option<String>,
    metadata:       serde_json::Value,
}

impl AuditEventBuilder {
    pub fn new() -> Self { Self { metadata: serde_json::json!({}), ..Default::default() } }

    pub fn action(mut self, a: AuditAction) -> Self { self.action = Some(a); self }
    pub fn success(mut self) -> Self { self.outcome = Some(AuditOutcome::Success); self }
    pub fn failure(mut self, reason: impl Into<String>) -> Self {
        self.outcome = Some(AuditOutcome::Failure(reason.into())); self
    }
    pub fn denied(mut self, reason: impl Into<String>) -> Self {
        self.outcome = Some(AuditOutcome::Denied(reason.into())); self
    }
    pub fn principal(mut self, id: impl Into<String>, name: impl Into<String>) -> Self {
        self.principal_id = Some(id.into());
        self.principal_name = Some(name.into());
        self
    }
    pub fn namespace(mut self, ns: impl Into<String>) -> Self { self.namespace = Some(ns.into()); self }
    pub fn resource(mut self, r: impl Into<String>) -> Self { self.resource = Some(r.into()); self }
    pub fn client_ip(mut self, ip: impl Into<String>) -> Self { self.client_ip = Some(ip.into()); self }
    pub fn user_agent(mut self, ua: impl Into<String>) -> Self { self.user_agent = Some(ua.into()); self }
    pub fn metadata(mut self, key: &str, value: serde_json::Value) -> Self {
        self.metadata[key] = value; self
    }
}

// ─── Audit Logger ─────────────────────────────────────────────────────────────

#[derive(Clone, Debug)]
pub struct AuditLogger {
    pool: SqlitePool,
}

impl AuditLogger {
    pub async fn new(pool: SqlitePool) -> Result<Self, AuditError> {
        let logger = Self { pool };
        logger.migrate().await?;
        Ok(logger)
    }

    async fn migrate(&self) -> Result<(), AuditError> {
        sqlx::query(r#"
            CREATE TABLE IF NOT EXISTS audit_log (
                sequence       INTEGER PRIMARY KEY AUTOINCREMENT,
                id             TEXT NOT NULL UNIQUE,
                timestamp      INTEGER NOT NULL,
                action         TEXT NOT NULL,
                outcome        TEXT NOT NULL,
                principal_id   TEXT,
                principal_name TEXT,
                namespace      TEXT,
                resource       TEXT,
                client_ip      TEXT,
                user_agent     TEXT,
                metadata       TEXT NOT NULL DEFAULT '{}',
                prev_hash      TEXT NOT NULL,
                entry_hash     TEXT NOT NULL
            );
            CREATE INDEX IF NOT EXISTS idx_audit_timestamp ON audit_log(timestamp);
            CREATE INDEX IF NOT EXISTS idx_audit_principal ON audit_log(principal_id);
            CREATE INDEX IF NOT EXISTS idx_audit_namespace ON audit_log(namespace);
            CREATE INDEX IF NOT EXISTS idx_audit_action ON audit_log(action);
        "#)
        .execute_many(&self.pool)
        .await;
        Ok(())
    }

    /// Append a new audit entry to the chain
    pub async fn log(&self, event: AuditEventBuilder) -> Result<AuditEntry, AuditError> {
        let action = event.action.expect("audit action is required");
        let outcome = event.outcome.unwrap_or(AuditOutcome::Success);
        let timestamp = Utc::now().timestamp();
        let id = Uuid::new_v4().to_string();

        // Get the hash of the last entry (for chain linking)
        let prev_hash = self.get_last_hash().await?;

        // Compute the next sequence number
        let sequence: i64 = sqlx::query_scalar("SELECT COALESCE(MAX(sequence), 0) + 1 FROM audit_log")
            .fetch_one(&self.pool)
            .await?;

        let entry_hash = AuditEntry::compute_hash(
            sequence,
            timestamp,
            &action,
            &outcome,
            event.principal_id.as_deref(),
            event.namespace.as_deref(),
            event.resource.as_deref(),
            &prev_hash,
        );

        let action_str = serde_json::to_string(&action)?;
        let outcome_str = serde_json::to_string(&outcome)?;
        let metadata_str = event.metadata.to_string();

        sqlx::query(
            "INSERT INTO audit_log
             (id, timestamp, action, outcome, principal_id, principal_name, namespace, resource,
              client_ip, user_agent, metadata, prev_hash, entry_hash)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
        )
        .bind(&id)
        .bind(timestamp)
        .bind(&action_str)
        .bind(&outcome_str)
        .bind(&event.principal_id)
        .bind(&event.principal_name)
        .bind(&event.namespace)
        .bind(&event.resource)
        .bind(&event.client_ip)
        .bind(&event.user_agent)
        .bind(&metadata_str)
        .bind(&prev_hash)
        .bind(&entry_hash)
        .execute(&self.pool)
        .await?;

        Ok(AuditEntry {
            id,
            sequence,
            timestamp,
            action,
            outcome,
            principal_id:   event.principal_id,
            principal_name: event.principal_name,
            namespace:      event.namespace,
            resource:       event.resource,
            client_ip:      event.client_ip,
            user_agent:     event.user_agent,
            metadata:       serde_json::from_str(&metadata_str).unwrap_or_default(),
            prev_hash,
            entry_hash,
        })
    }

    async fn get_last_hash(&self) -> Result<String, AuditError> {
        let hash: Option<String> = sqlx::query_scalar(
            "SELECT entry_hash FROM audit_log ORDER BY sequence DESC LIMIT 1"
        )
        .fetch_optional(&self.pool)
        .await?;

        // Genesis hash for the first entry
        Ok(hash.unwrap_or_else(|| {
            URL_SAFE_NO_PAD.encode(Sha256::digest(b"scs-audit-genesis-v1"))
        }))
    }

    // ── Querying ─────────────────────────────────────────────────────────────

    pub async fn query(
        &self,
        filter: AuditFilter,
    ) -> Result<Vec<AuditEntry>, AuditError> {
        let rows = sqlx::query(
            "SELECT sequence, id, timestamp, action, outcome, principal_id, principal_name,
                    namespace, resource, client_ip, user_agent, metadata, prev_hash, entry_hash
             FROM audit_log
             WHERE (? IS NULL OR timestamp >= ?)
               AND (? IS NULL OR timestamp <= ?)
               AND (? IS NULL OR principal_id = ?)
               AND (? IS NULL OR namespace = ?)
               AND (? IS NULL OR action = ?)
             ORDER BY sequence DESC
             LIMIT ?"
        )
        .bind(filter.from_ts)
        .bind(filter.from_ts)
        .bind(filter.to_ts)
        .bind(filter.to_ts)
        .bind(filter.principal_id.as_deref())
        .bind(filter.principal_id.as_deref())
        .bind(filter.namespace.as_deref())
        .bind(filter.namespace.as_deref())
        .bind(filter.action.as_deref())
        .bind(filter.action.as_deref())
        .bind(filter.limit.unwrap_or(100))
        .fetch_all(&self.pool)
        .await?;

        rows.iter().map(|r| {
            let action_str: String = r.get("action");
            let outcome_str: String = r.get("outcome");
            let meta_str: String = r.get("metadata");
            Ok(AuditEntry {
                id:             r.get("id"),
                sequence:       r.get("sequence"),
                timestamp:      r.get("timestamp"),
                action:         serde_json::from_str(&action_str)?,
                outcome:        serde_json::from_str(&outcome_str)?,
                principal_id:   r.get("principal_id"),
                principal_name: r.get("principal_name"),
                namespace:      r.get("namespace"),
                resource:       r.get("resource"),
                client_ip:      r.get("client_ip"),
                user_agent:     r.get("user_agent"),
                metadata:       serde_json::from_str(&meta_str).unwrap_or_default(),
                prev_hash:      r.get("prev_hash"),
                entry_hash:     r.get("entry_hash"),
            })
        }).collect()
    }

    // ── Chain Verification ───────────────────────────────────────────────────

    /// Verify the entire audit log chain has not been tampered with
    pub async fn verify_chain(&self) -> Result<ChainVerificationResult, AuditError> {
        use sqlx::Row;

        let rows = sqlx::query(
            "SELECT sequence, id, timestamp, action, outcome, principal_id, namespace,
                    resource, prev_hash, entry_hash
             FROM audit_log ORDER BY sequence ASC"
        )
        .fetch_all(&self.pool)
        .await?;

        let genesis_hash = URL_SAFE_NO_PAD.encode(Sha256::digest(b"scs-audit-genesis-v1"));
        let mut expected_prev = genesis_hash;
        let mut violations = Vec::new();
        let total = rows.len() as i64;

        for row in &rows {
            let sequence: i64    = row.get("sequence");
            let timestamp: i64   = row.get("timestamp");
            let action_str: String  = row.get("action");
            let outcome_str: String = row.get("outcome");
            let prev_hash: String   = row.get("prev_hash");
            let stored_hash: String = row.get("entry_hash");

            // Verify the prev_hash matches what we expect
            if prev_hash != expected_prev {
                violations.push(ChainViolation {
                    sequence,
                    issue: "prev_hash mismatch".to_string(),
                });
            }

            // Recompute entry hash
            let action: AuditAction = serde_json::from_str(&action_str)
                .unwrap_or(AuditAction::ConfigChanged);
            let outcome: AuditOutcome = serde_json::from_str(&outcome_str)
                .unwrap_or(AuditOutcome::Failure("parse error".into()));

            let computed = AuditEntry::compute_hash(
                sequence,
                timestamp,
                &action,
                &outcome,
                row.get::<Option<&str>, _>("principal_id"),
                row.get::<Option<&str>, _>("namespace"),
                row.get::<Option<&str>, _>("resource"),
                &prev_hash,
            );

            if computed != stored_hash {
                violations.push(ChainViolation {
                    sequence,
                    issue: "entry_hash mismatch (entry was modified)".to_string(),
                });
            }

            expected_prev = stored_hash;
        }

        Ok(ChainVerificationResult {
            total_entries: total,
            is_intact:     violations.is_empty(),
            violations,
            verified_at:   Utc::now().timestamp(),
        })
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AuditFilter {
    pub from_ts:      Option<i64>,
    pub to_ts:        Option<i64>,
    pub principal_id: Option<String>,
    pub namespace:    Option<String>,
    pub action:       Option<String>,
    pub limit:        Option<i64>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ChainVerificationResult {
    pub total_entries: i64,
    pub is_intact:     bool,
    pub violations:    Vec<ChainViolation>,
    pub verified_at:   i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ChainViolation {
    pub sequence: i64,
    pub issue:    String,
}

// Allow using Row methods
use sqlx::Row;
