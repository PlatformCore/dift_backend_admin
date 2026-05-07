// ============================================================================
// storage/vault.rs — Secret Vault Storage Engine
// SQLite-backed, with full versioning, namespacing, and soft-delete
// ============================================================================

use sqlx::{SqlitePool, Row};
use uuid::Uuid;
use chrono::Utc;
use serde::{Deserialize, Serialize};
use thiserror::Error;
use std::collections::HashMap;

use crate::crypto::engine::{CryptoEngine, MasterKek, SealedSecret, CryptoError};

// ─── Errors ──────────────────────────────────────────────────────────────────

#[derive(Error, Debug)]
pub enum VaultError {
    #[error("Database error: {0}")]
    Database(#[from] sqlx::Error),
    #[error("Crypto error: {0}")]
    Crypto(#[from] CryptoError),
    #[error("Secret not found: {namespace}/{name}")]
    NotFound { namespace: String, name: String },
    #[error("Secret already exists: {namespace}/{name}")]
    AlreadyExists { namespace: String, name: String },
    #[error("Namespace not found: {0}")]
    NamespaceNotFound(String),
    #[error("Serialization error: {0}")]
    Serialization(#[from] serde_json::Error),
    #[error("Version not found: {id} v{version}")]
    VersionNotFound { id: String, version: i64 },
    #[error("Access denied")]
    AccessDenied,
}

// ─── Domain Models ───────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize, sqlx::FromRow)]
pub struct SecretRecord {
    pub id:          String,
    pub namespace:   String,
    pub name:        String,
    pub description: Option<String>,
    pub secret_type: String,   // "generic" | "api_key" | "database_url" | "tls_cert" | "ssh_key"
    pub tags:        String,   // JSON array
    pub version:     i64,
    pub created_at:  i64,
    pub updated_at:  i64,
    pub expires_at:  Option<i64>,
    pub created_by:  String,
    pub updated_by:  String,
    pub is_deleted:  bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SecretVersion {
    pub secret_id:    String,
    pub version:      i64,
    pub sealed_blob:  String,  // JSON-serialized SealedSecret
    pub created_at:   i64,
    pub created_by:   String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Namespace {
    pub id:          String,
    pub name:        String,
    pub description: Option<String>,
    pub kek_salt:    String,   // hex-encoded 32-byte salt for this namespace's KEK
    pub kek_version: i64,
    pub created_at:  i64,
    pub created_by:  String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SecretSummary {
    pub id:          String,
    pub namespace:   String,
    pub name:        String,
    pub description: Option<String>,
    pub secret_type: String,
    pub tags:        Vec<String>,
    pub version:     i64,
    pub created_at:  i64,
    pub updated_at:  i64,
    pub expires_at:  Option<i64>,
    pub created_by:  String,
    pub updated_by:  String,
    pub is_expired:  bool,
}

#[derive(Debug, Clone)]
pub struct CreateSecretRequest {
    pub namespace:   String,
    pub name:        String,
    pub value:       Vec<u8>,
    pub description: Option<String>,
    pub secret_type: String,
    pub tags:        Vec<String>,
    pub expires_at:  Option<i64>,
    pub created_by:  String,
}

#[derive(Debug, Clone)]
pub struct UpdateSecretRequest {
    pub namespace:  String,
    pub name:       String,
    pub new_value:  Vec<u8>,
    pub updated_by: String,
    pub description: Option<String>,
}

// ─── Vault ───────────────────────────────────────────────────────────────────

#[derive(Clone, Debug)]
pub struct SecretVault {
    pool:          SqlitePool,
    crypto:        CryptoEngine,
    kek_id:        String,
}

impl SecretVault {
    pub async fn new(pool: SqlitePool, kek_id: impl Into<String>) -> Result<Self, VaultError> {
        let kek_id = kek_id.into();
        let vault = Self {
            pool,
            crypto: CryptoEngine::new(kek_id.clone()),
            kek_id,
        };
        vault.migrate().await?;
        Ok(vault)
    }

    // ── Schema Migration ────────────────────────────────────────────────────

    async fn migrate(&self) -> Result<(), VaultError> {
        sqlx::query(r#"
            CREATE TABLE IF NOT EXISTS namespaces (
                id          TEXT PRIMARY KEY,
                name        TEXT NOT NULL UNIQUE,
                description TEXT,
                kek_salt    TEXT NOT NULL,
                kek_version INTEGER NOT NULL DEFAULT 1,
                created_at  INTEGER NOT NULL,
                created_by  TEXT NOT NULL
            );

            CREATE TABLE IF NOT EXISTS secrets (
                id          TEXT PRIMARY KEY,
                namespace   TEXT NOT NULL,
                name        TEXT NOT NULL,
                description TEXT,
                secret_type TEXT NOT NULL DEFAULT 'generic',
                tags        TEXT NOT NULL DEFAULT '[]',
                version     INTEGER NOT NULL DEFAULT 1,
                created_at  INTEGER NOT NULL,
                updated_at  INTEGER NOT NULL,
                expires_at  INTEGER,
                created_by  TEXT NOT NULL,
                updated_by  TEXT NOT NULL,
                is_deleted  INTEGER NOT NULL DEFAULT 0,
                UNIQUE(namespace, name),
                FOREIGN KEY(namespace) REFERENCES namespaces(name)
            );

            CREATE TABLE IF NOT EXISTS secret_versions (
                id          INTEGER PRIMARY KEY AUTOINCREMENT,
                secret_id   TEXT NOT NULL,
                version     INTEGER NOT NULL,
                sealed_blob TEXT NOT NULL,
                created_at  INTEGER NOT NULL,
                created_by  TEXT NOT NULL,
                UNIQUE(secret_id, version),
                FOREIGN KEY(secret_id) REFERENCES secrets(id)
            );

            CREATE TABLE IF NOT EXISTS access_policies (
                id          TEXT PRIMARY KEY,
                principal   TEXT NOT NULL,
                namespace   TEXT NOT NULL,
                secret_name TEXT,
                permissions TEXT NOT NULL,
                created_at  INTEGER NOT NULL,
                created_by  TEXT NOT NULL
            );

            CREATE INDEX IF NOT EXISTS idx_secrets_ns_name ON secrets(namespace, name);
            CREATE INDEX IF NOT EXISTS idx_secrets_expires ON secrets(expires_at) WHERE expires_at IS NOT NULL;
            CREATE INDEX IF NOT EXISTS idx_versions_secret ON secret_versions(secret_id, version);
        "#)
        .execute_many(&self.pool)
        .await;

        Ok(())
    }

    // ── Namespace Operations ─────────────────────────────────────────────────

    pub async fn create_namespace(
        &self,
        name: &str,
        description: Option<&str>,
        created_by: &str,
    ) -> Result<Namespace, VaultError> {
        let salt = CryptoEngine::generate_salt();
        let ns = Namespace {
            id:          Uuid::new_v4().to_string(),
            name:        name.to_string(),
            description: description.map(String::from),
            kek_salt:    hex::encode(salt),
            kek_version: 1,
            created_at:  Utc::now().timestamp(),
            created_by:  created_by.to_string(),
        };

        sqlx::query(
            "INSERT INTO namespaces (id, name, description, kek_salt, kek_version, created_at, created_by)
             VALUES (?, ?, ?, ?, ?, ?, ?)"
        )
        .bind(&ns.id)
        .bind(&ns.name)
        .bind(&ns.description)
        .bind(&ns.kek_salt)
        .bind(ns.kek_version)
        .bind(ns.created_at)
        .bind(&ns.created_by)
        .execute(&self.pool)
        .await?;

        Ok(ns)
    }

    pub async fn get_namespace(&self, name: &str) -> Result<Namespace, VaultError> {
        let row = sqlx::query(
            "SELECT id, name, description, kek_salt, kek_version, created_at, created_by
             FROM namespaces WHERE name = ?"
        )
        .bind(name)
        .fetch_optional(&self.pool)
        .await?
        .ok_or_else(|| VaultError::NamespaceNotFound(name.to_string()))?;

        Ok(Namespace {
            id:          row.get("id"),
            name:        row.get("name"),
            description: row.get("description"),
            kek_salt:    row.get("kek_salt"),
            kek_version: row.get("kek_version"),
            created_at:  row.get("created_at"),
            created_by:  row.get("created_by"),
        })
    }

    pub async fn list_namespaces(&self) -> Result<Vec<Namespace>, VaultError> {
        let rows = sqlx::query(
            "SELECT id, name, description, kek_salt, kek_version, created_at, created_by
             FROM namespaces ORDER BY name"
        )
        .fetch_all(&self.pool)
        .await?;

        Ok(rows.iter().map(|r| Namespace {
            id:          r.get("id"),
            name:        r.get("name"),
            description: r.get("description"),
            kek_salt:    r.get("kek_salt"),
            kek_version: r.get("kek_version"),
            created_at:  r.get("created_at"),
            created_by:  r.get("created_by"),
        }).collect())
    }

    // ── KEK Derivation (per namespace) ──────────────────────────────────────

    fn namespace_kek(
        &self,
        ns: &Namespace,
        master_password: &[u8],
    ) -> Result<MasterKek, VaultError> {
        let salt_bytes = hex::decode(&ns.kek_salt)
            .map_err(|_| VaultError::Crypto(CryptoError::InvalidKey))?;
        let mut salt = [0u8; 32];
        salt.copy_from_slice(&salt_bytes);
        CryptoEngine::derive_kek(master_password, &salt)
            .map_err(VaultError::Crypto)
    }

    // ── Secret CRUD ──────────────────────────────────────────────────────────

    pub async fn create_secret(
        &self,
        req: CreateSecretRequest,
        master_password: &[u8],
    ) -> Result<SecretSummary, VaultError> {
        let ns = self.get_namespace(&req.namespace).await?;
        let kek = self.namespace_kek(&ns, master_password)?;

        // AAD binds ciphertext to namespace+name (prevents copy-paste attacks)
        let aad = format!("{}:{}", req.namespace, req.name);
        let sealed = self.crypto.seal(&kek, &req.value, aad.as_bytes())?;
        let sealed_blob = serde_json::to_string(&sealed)?;

        let now = Utc::now().timestamp();
        let secret_id = Uuid::new_v4().to_string();
        let tags_json = serde_json::to_string(&req.tags)?;

        let mut tx = self.pool.begin().await?;

        sqlx::query(
            "INSERT INTO secrets (id, namespace, name, description, secret_type, tags, version, created_at, updated_at, expires_at, created_by, updated_by, is_deleted)
             VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, 0)"
        )
        .bind(&secret_id)
        .bind(&req.namespace)
        .bind(&req.name)
        .bind(&req.description)
        .bind(&req.secret_type)
        .bind(&tags_json)
        .bind(now)
        .bind(now)
        .bind(req.expires_at)
        .bind(&req.created_by)
        .bind(&req.created_by)
        .execute(&mut *tx)
        .await
        .map_err(|e| match e {
            sqlx::Error::Database(dbe) if dbe.message().contains("UNIQUE") =>
                VaultError::AlreadyExists { namespace: req.namespace.clone(), name: req.name.clone() },
            other => VaultError::Database(other),
        })?;

        sqlx::query(
            "INSERT INTO secret_versions (secret_id, version, sealed_blob, created_at, created_by)
             VALUES (?, 1, ?, ?, ?)"
        )
        .bind(&secret_id)
        .bind(&sealed_blob)
        .bind(now)
        .bind(&req.created_by)
        .execute(&mut *tx)
        .await?;

        tx.commit().await?;

        Ok(SecretSummary {
            id:          secret_id,
            namespace:   req.namespace,
            name:        req.name,
            description: req.description,
            secret_type: req.secret_type,
            tags:        req.tags,
            version:     1,
            created_at:  now,
            updated_at:  now,
            expires_at:  req.expires_at,
            created_by:  req.created_by.clone(),
            updated_by:  req.created_by,
            is_expired:  false,
        })
    }

    /// Retrieve and decrypt a secret value (always latest version)
    pub async fn get_secret_value(
        &self,
        namespace: &str,
        name: &str,
        master_password: &[u8],
    ) -> Result<Vec<u8>, VaultError> {
        let ns = self.get_namespace(namespace).await?;
        let kek = self.namespace_kek(&ns, master_password)?;

        let row = sqlx::query(
            "SELECT sv.sealed_blob
             FROM secrets s
             JOIN secret_versions sv ON sv.secret_id = s.id AND sv.version = s.version
             WHERE s.namespace = ? AND s.name = ? AND s.is_deleted = 0"
        )
        .bind(namespace)
        .bind(name)
        .fetch_optional(&self.pool)
        .await?
        .ok_or_else(|| VaultError::NotFound {
            namespace: namespace.to_string(),
            name: name.to_string(),
        })?;

        let sealed: SealedSecret = serde_json::from_str(row.get("sealed_blob"))?;
        let aad = format!("{}:{}", namespace, name);
        CryptoEngine::unseal(&kek, &sealed, aad.as_bytes())
            .map_err(VaultError::Crypto)
    }

    /// Update a secret — creates a new version, preserves history
    pub async fn update_secret(
        &self,
        req: UpdateSecretRequest,
        master_password: &[u8],
    ) -> Result<SecretSummary, VaultError> {
        let ns = self.get_namespace(&req.namespace).await?;
        let kek = self.namespace_kek(&ns, master_password)?;
        let aad = format!("{}:{}", req.namespace, req.name);
        let sealed = self.crypto.seal(&kek, &req.new_value, aad.as_bytes())?;
        let sealed_blob = serde_json::to_string(&sealed)?;
        let now = Utc::now().timestamp();

        let mut tx = self.pool.begin().await?;

        let row = sqlx::query(
            "SELECT id, version, secret_type, tags, created_at, created_by, expires_at
             FROM secrets WHERE namespace = ? AND name = ? AND is_deleted = 0
             FOR UPDATE"
        )
        .bind(&req.namespace)
        .bind(&req.name)
        .fetch_optional(&mut *tx)
        .await?
        .ok_or_else(|| VaultError::NotFound {
            namespace: req.namespace.clone(),
            name: req.name.clone(),
        })?;

        let secret_id: String = row.get("id");
        let old_version: i64 = row.get("version");
        let new_version = old_version + 1;
        let secret_type: String = row.get("secret_type");
        let tags_str: String = row.get("tags");
        let created_at: i64 = row.get("created_at");
        let created_by: String = row.get("created_by");
        let expires_at: Option<i64> = row.get("expires_at");

        sqlx::query(
            "UPDATE secrets SET version = ?, updated_at = ?, updated_by = ?, description = ?
             WHERE id = ?"
        )
        .bind(new_version)
        .bind(now)
        .bind(&req.updated_by)
        .bind(&req.description)
        .bind(&secret_id)
        .execute(&mut *tx)
        .await?;

        sqlx::query(
            "INSERT INTO secret_versions (secret_id, version, sealed_blob, created_at, created_by)
             VALUES (?, ?, ?, ?, ?)"
        )
        .bind(&secret_id)
        .bind(new_version)
        .bind(&sealed_blob)
        .bind(now)
        .bind(&req.updated_by)
        .execute(&mut *tx)
        .await?;

        tx.commit().await?;

        let tags: Vec<String> = serde_json::from_str(&tags_str).unwrap_or_default();
        Ok(SecretSummary {
            id: secret_id,
            namespace: req.namespace,
            name: req.name,
            description: req.description,
            secret_type,
            tags,
            version: new_version,
            created_at,
            updated_at: now,
            expires_at,
            created_by,
            updated_by: req.updated_by,
            is_expired: expires_at.map(|e| e < now).unwrap_or(false),
        })
    }

    /// List secrets in a namespace (metadata only, no decryption)
    pub async fn list_secrets(
        &self,
        namespace: &str,
        tags_filter: Option<&[String]>,
    ) -> Result<Vec<SecretSummary>, VaultError> {
        let rows = sqlx::query(
            "SELECT id, namespace, name, description, secret_type, tags,
                    version, created_at, updated_at, expires_at, created_by, updated_by
             FROM secrets
             WHERE namespace = ? AND is_deleted = 0
             ORDER BY name"
        )
        .bind(namespace)
        .fetch_all(&self.pool)
        .await?;

        let now = Utc::now().timestamp();
        let summaries: Vec<SecretSummary> = rows.iter().filter_map(|r| {
            let tags_str: String = r.get("tags");
            let tags: Vec<String> = serde_json::from_str(&tags_str).unwrap_or_default();

            if let Some(filter) = tags_filter {
                if !filter.iter().any(|t| tags.contains(t)) {
                    return None;
                }
            }

            let expires_at: Option<i64> = r.get("expires_at");
            Some(SecretSummary {
                id:          r.get("id"),
                namespace:   r.get("namespace"),
                name:        r.get("name"),
                description: r.get("description"),
                secret_type: r.get("secret_type"),
                tags,
                version:     r.get("version"),
                created_at:  r.get("created_at"),
                updated_at:  r.get("updated_at"),
                expires_at,
                created_by:  r.get("created_by"),
                updated_by:  r.get("updated_by"),
                is_expired:  expires_at.map(|e| e < now).unwrap_or(false),
            })
        }).collect();

        Ok(summaries)
    }

    /// Soft-delete a secret
    pub async fn delete_secret(
        &self,
        namespace: &str,
        name: &str,
        deleted_by: &str,
    ) -> Result<(), VaultError> {
        let result = sqlx::query(
            "UPDATE secrets SET is_deleted = 1, updated_at = ?, updated_by = ?
             WHERE namespace = ? AND name = ? AND is_deleted = 0"
        )
        .bind(Utc::now().timestamp())
        .bind(deleted_by)
        .bind(namespace)
        .bind(name)
        .execute(&self.pool)
        .await?;

        if result.rows_affected() == 0 {
            return Err(VaultError::NotFound {
                namespace: namespace.to_string(),
                name: name.to_string(),
            });
        }
        Ok(())
    }

    /// Get specific version of a secret
    pub async fn get_secret_version(
        &self,
        namespace: &str,
        name: &str,
        version: i64,
        master_password: &[u8],
    ) -> Result<Vec<u8>, VaultError> {
        let ns = self.get_namespace(namespace).await?;
        let kek = self.namespace_kek(&ns, master_password)?;

        let row = sqlx::query(
            "SELECT sv.sealed_blob
             FROM secrets s
             JOIN secret_versions sv ON sv.secret_id = s.id AND sv.version = ?
             WHERE s.namespace = ? AND s.name = ?"
        )
        .bind(version)
        .bind(namespace)
        .bind(name)
        .fetch_optional(&self.pool)
        .await?
        .ok_or_else(|| VaultError::VersionNotFound {
            id: name.to_string(),
            version,
        })?;

        let sealed: SealedSecret = serde_json::from_str(row.get("sealed_blob"))?;
        let aad = format!("{}:{}", namespace, name);
        CryptoEngine::unseal(&kek, &sealed, aad.as_bytes())
            .map_err(VaultError::Crypto)
    }

    /// List all versions of a secret (metadata only)
    pub async fn list_secret_versions(
        &self,
        namespace: &str,
        name: &str,
    ) -> Result<Vec<(i64, i64, String)>, VaultError> {
        let row = sqlx::query("SELECT id FROM secrets WHERE namespace = ? AND name = ?")
            .bind(namespace)
            .bind(name)
            .fetch_optional(&self.pool)
            .await?
            .ok_or_else(|| VaultError::NotFound {
                namespace: namespace.to_string(),
                name: name.to_string(),
            })?;

        let secret_id: String = row.get("id");
        let rows = sqlx::query(
            "SELECT version, created_at, created_by FROM secret_versions
             WHERE secret_id = ? ORDER BY version DESC"
        )
        .bind(&secret_id)
        .fetch_all(&self.pool)
        .await?;

        Ok(rows.iter().map(|r| (
            r.get::<i64, _>("version"),
            r.get::<i64, _>("created_at"),
            r.get::<String, _>("created_by"),
        )).collect())
    }

    /// Batch-get multiple secrets in a single decryption pass
    pub async fn batch_get_secrets(
        &self,
        namespace: &str,
        names: &[String],
        master_password: &[u8],
    ) -> Result<HashMap<String, Vec<u8>>, VaultError> {
        let ns = self.get_namespace(namespace).await?;
        let kek = self.namespace_kek(&ns, master_password)?;

        let placeholders = names.iter().enumerate()
            .map(|(i, _)| format!("?{}", i + 2))
            .collect::<Vec<_>>()
            .join(", ");

        let query_str = format!(
            "SELECT s.name, sv.sealed_blob
             FROM secrets s
             JOIN secret_versions sv ON sv.secret_id = s.id AND sv.version = s.version
             WHERE s.namespace = ? AND s.name IN ({}) AND s.is_deleted = 0",
            placeholders
        );

        let mut query = sqlx::query(&query_str).bind(namespace);
        for name in names {
            query = query.bind(name);
        }

        let rows = query.fetch_all(&self.pool).await?;
        let mut result = HashMap::new();

        for row in &rows {
            let name: String = row.get("name");
            let sealed: SealedSecret = serde_json::from_str(row.get("sealed_blob"))?;
            let aad = format!("{}:{}", namespace, name);
            let value = CryptoEngine::unseal(&kek, &sealed, aad.as_bytes())?;
            result.insert(name, value);
        }

        Ok(result)
    }

    /// Find secrets expiring soon (for alerting)
    pub async fn get_expiring_secrets(&self, within_seconds: i64) -> Result<Vec<SecretSummary>, VaultError> {
        let now = Utc::now().timestamp();
        let deadline = now + within_seconds;

        let rows = sqlx::query(
            "SELECT id, namespace, name, description, secret_type, tags,
                    version, created_at, updated_at, expires_at, created_by, updated_by
             FROM secrets
             WHERE is_deleted = 0 AND expires_at IS NOT NULL AND expires_at <= ?
             ORDER BY expires_at ASC"
        )
        .bind(deadline)
        .fetch_all(&self.pool)
        .await?;

        Ok(rows.iter().map(|r| {
            let tags_str: String = r.get("tags");
            let expires_at: Option<i64> = r.get("expires_at");
            SecretSummary {
                id:          r.get("id"),
                namespace:   r.get("namespace"),
                name:        r.get("name"),
                description: r.get("description"),
                secret_type: r.get("secret_type"),
                tags:        serde_json::from_str(&tags_str).unwrap_or_default(),
                version:     r.get("version"),
                created_at:  r.get("created_at"),
                updated_at:  r.get("updated_at"),
                expires_at,
                created_by:  r.get("created_by"),
                updated_by:  r.get("updated_by"),
                is_expired:  expires_at.map(|e| e < now).unwrap_or(false),
            }
        }).collect())
    }
}
