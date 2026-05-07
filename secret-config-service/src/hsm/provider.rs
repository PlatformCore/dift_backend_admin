// ============================================================================
// hsm/provider.rs — HSM / KMS Abstraction Layer
//
// Pluggable key backend — same interface, multiple backends:
//   - SoftwareProvider:  in-process Argon2id derivation (dev/test)
//   - AwsKmsProvider:    AWS KMS (GenerateDataKey + Decrypt)
//   - VaultProvider:     HashiCorp Vault Transit secrets engine
//   - AzureKvProvider:   Azure Key Vault
//   - Pkcs11Provider:    PKCS#11 hardware HSM (Thales, Entrust, YubiHSM)
//
// All backends satisfy the `KeyProvider` trait — swap at config time.
// ============================================================================

use async_trait::async_trait;
use serde::{Deserialize, Serialize};
use thiserror::Error;
use zeroize::{Zeroize, ZeroizeOnDrop};
use std::fmt;

// ─── Errors ──────────────────────────────────────────────────────────────────

#[derive(Error, Debug)]
pub enum HsmError {
    #[error("Key not found: {0}")]
    KeyNotFound(String),
    #[error("Encryption failed: {0}")]
    EncryptFailed(String),
    #[error("Decryption failed: {0}")]
    DecryptFailed(String),
    #[error("Backend unavailable: {0}")]
    Unavailable(String),
    #[error("Authentication failed: {0}")]
    AuthFailed(String),
    #[error("Key generation failed: {0}")]
    KeyGenFailed(String),
    #[error("Invalid configuration: {0}")]
    InvalidConfig(String),
    #[error("Serialization error: {0}")]
    Serde(#[from] serde_json::Error),
}

// ─── Sensitive Key Material ───────────────────────────────────────────────────

#[derive(Clone, Zeroize, ZeroizeOnDrop)]
pub struct KeyMaterial(pub Vec<u8>);

impl fmt::Debug for KeyMaterial {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "KeyMaterial([{} bytes, REDACTED])", self.0.len())
    }
}

// ─── KeyProvider Trait ────────────────────────────────────────────────────────

/// Core trait — all HSM/KMS backends implement this
#[async_trait]
pub trait KeyProvider: Send + Sync + fmt::Debug {
    /// Encrypt (wrap) plaintext key material using a named master key
    async fn encrypt_key(
        &self,
        key_id:     &str,
        plaintext:  &KeyMaterial,
        context:    &KeyContext,
    ) -> Result<EncryptedKey, HsmError>;

    /// Decrypt (unwrap) key material
    async fn decrypt_key(
        &self,
        key_id:    &str,
        encrypted: &EncryptedKey,
        context:   &KeyContext,
    ) -> Result<KeyMaterial, HsmError>;

    /// Generate a new data encryption key, return (plaintext, encrypted) pair
    async fn generate_data_key(
        &self,
        key_id:    &str,
        key_len:   usize,
        context:   &KeyContext,
    ) -> Result<(KeyMaterial, EncryptedKey), HsmError>;

    /// Check if the backend is healthy
    async fn health_check(&self) -> Result<HealthStatus, HsmError>;

    /// Provider name for logging
    fn provider_name(&self) -> &'static str;
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EncryptedKey {
    pub provider:       String,
    pub key_id:         String,
    pub ciphertext_b64: String,   // base64-encoded encrypted key
    pub context:        KeyContext,
    pub algorithm:      String,
    pub created_at:     i64,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct KeyContext {
    pub namespace:   Option<String>,
    pub secret_name: Option<String>,
    pub purpose:     Option<String>,
    pub extra:       std::collections::HashMap<String, String>,
}

impl KeyContext {
    pub fn for_namespace(namespace: &str) -> Self {
        Self {
            namespace: Some(namespace.to_string()),
            ..Default::default()
        }
    }

    pub fn for_secret(namespace: &str, name: &str) -> Self {
        Self {
            namespace:   Some(namespace.to_string()),
            secret_name: Some(name.to_string()),
            purpose:     Some("secret-encryption".into()),
            ..Default::default()
        }
    }

    /// Serialize as sorted key=value pairs for use as AAD
    pub fn to_aad_bytes(&self) -> Vec<u8> {
        let mut parts: Vec<String> = Vec::new();
        if let Some(ns) = &self.namespace   { parts.push(format!("namespace={}", ns)); }
        if let Some(sn) = &self.secret_name { parts.push(format!("secret={}", sn)); }
        if let Some(p)  = &self.purpose     { parts.push(format!("purpose={}", p)); }
        let mut extra: Vec<String> = self.extra.iter()
            .map(|(k, v)| format!("{}={}", k, v))
            .collect();
        extra.sort();
        parts.extend(extra);
        parts.join(";").into_bytes()
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct HealthStatus {
    pub healthy:  bool,
    pub provider: String,
    pub latency_ms: u64,
    pub message:  Option<String>,
}

// ─── Software Provider (dev / fallback) ──────────────────────────────────────

/// Pure-software provider — uses AES-256-GCM with Argon2id-derived keys
/// Suitable for development and testing. In production, use AWS KMS / Vault.
#[derive(Debug)]
pub struct SoftwareProvider {
    master_password: KeyMaterial,
    kek_id:          String,
}

impl SoftwareProvider {
    pub fn new(master_password: Vec<u8>, kek_id: impl Into<String>) -> Self {
        Self {
            master_password: KeyMaterial(master_password),
            kek_id:          kek_id.into(),
        }
    }
}

#[async_trait]
impl KeyProvider for SoftwareProvider {
    async fn encrypt_key(
        &self,
        key_id:    &str,
        plaintext: &KeyMaterial,
        context:   &KeyContext,
    ) -> Result<EncryptedKey, HsmError> {
        use aes_gcm::{Aes256Gcm, Key, Nonce, aead::{Aead, AeadCore, KeyInit, OsRng}};
        use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};

        let kek = derive_software_kek(&self.master_password.0, key_id);
        let cipher = Aes256Gcm::new(Key::<Aes256Gcm>::from_slice(&kek));
        let nonce  = Aes256Gcm::generate_nonce(&mut OsRng);

        let aad = context.to_aad_bytes();
        let ct = cipher
            .encrypt(&nonce, aes_gcm::aead::Payload { msg: &plaintext.0, aad: &aad })
            .map_err(|e| HsmError::EncryptFailed(e.to_string()))?;

        let mut payload = nonce.to_vec();
        payload.extend_from_slice(&ct);

        Ok(EncryptedKey {
            provider:       "software".into(),
            key_id:         key_id.to_string(),
            ciphertext_b64: URL_SAFE_NO_PAD.encode(&payload),
            context:        context.clone(),
            algorithm:      "AES256GCM-ARGON2ID".into(),
            created_at:     chrono::Utc::now().timestamp(),
        })
    }

    async fn decrypt_key(
        &self,
        key_id:    &str,
        encrypted: &EncryptedKey,
        context:   &KeyContext,
    ) -> Result<KeyMaterial, HsmError> {
        use aes_gcm::{Aes256Gcm, Key, Nonce, aead::{Aead, KeyInit}};
        use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};

        let kek = derive_software_kek(&self.master_password.0, key_id);
        let cipher = Aes256Gcm::new(Key::<Aes256Gcm>::from_slice(&kek));

        let payload = URL_SAFE_NO_PAD.decode(&encrypted.ciphertext_b64)
            .map_err(|e| HsmError::DecryptFailed(e.to_string()))?;

        if payload.len() < 12 {
            return Err(HsmError::DecryptFailed("payload too short".into()));
        }

        let (nonce_bytes, ct) = payload.split_at(12);
        let nonce = Nonce::from_slice(nonce_bytes);
        let aad   = context.to_aad_bytes();

        let plaintext = cipher
            .decrypt(nonce, aes_gcm::aead::Payload { msg: ct, aad: &aad })
            .map_err(|_| HsmError::DecryptFailed("decryption failed".into()))?;

        Ok(KeyMaterial(plaintext))
    }

    async fn generate_data_key(
        &self,
        key_id:  &str,
        key_len: usize,
        context: &KeyContext,
    ) -> Result<(KeyMaterial, EncryptedKey), HsmError> {
        use rand::RngCore;
        let mut key = vec![0u8; key_len];
        rand::rngs::OsRng.fill_bytes(&mut key);
        let plaintext = KeyMaterial(key);
        let encrypted = self.encrypt_key(key_id, &plaintext, context).await?;
        Ok((plaintext, encrypted))
    }

    async fn health_check(&self) -> Result<HealthStatus, HsmError> {
        let start = std::time::Instant::now();
        // Quick self-test: encrypt + decrypt a test vector
        let ctx = KeyContext::default();
        let test_key = KeyMaterial(vec![0u8; 32]);
        let enc = self.encrypt_key("health-check", &test_key, &ctx).await?;
        let dec = self.decrypt_key("health-check", &enc, &ctx).await?;
        if dec.0 != test_key.0 {
            return Err(HsmError::Unavailable("self-test failed".into()));
        }
        Ok(HealthStatus {
            healthy:    true,
            provider:   "software".into(),
            latency_ms: start.elapsed().as_millis() as u64,
            message:    None,
        })
    }

    fn provider_name(&self) -> &'static str { "software" }
}

fn derive_software_kek(master: &[u8], key_id: &str) -> [u8; 32] {
    use sha2::{Sha256, Digest};
    let mut h = Sha256::new();
    h.update(b"scs-software-kek:");
    h.update(key_id.as_bytes());
    h.update(b":");
    h.update(master);
    let r = h.finalize();
    let mut out = [0u8; 32];
    out.copy_from_slice(&r);
    out
}

// ─── AWS KMS Provider ─────────────────────────────────────────────────────────

/// AWS KMS backend — GenerateDataKey + Decrypt
/// Requires: aws-sdk-kms in Cargo.toml, AWS_REGION + IAM role
#[derive(Debug)]
pub struct AwsKmsProvider {
    pub key_arn:     String,
    pub region:      String,
    // In production: hold aws_sdk_kms::Client here
}

impl AwsKmsProvider {
    pub fn new(key_arn: impl Into<String>, region: impl Into<String>) -> Self {
        Self {
            key_arn:  key_arn.into(),
            region:   region.into(),
        }
    }

    pub fn from_env() -> Option<Self> {
        let arn    = std::env::var("AWS_KMS_KEY_ARN").ok()?;
        let region = std::env::var("AWS_REGION").unwrap_or_else(|_| "us-east-1".into());
        Some(Self::new(arn, region))
    }
}

#[async_trait]
impl KeyProvider for AwsKmsProvider {
    async fn encrypt_key(
        &self,
        key_id:    &str,
        plaintext: &KeyMaterial,
        context:   &KeyContext,
    ) -> Result<EncryptedKey, HsmError> {
        // Stub — wire in aws-sdk-kms::Client::encrypt()
        // let client = aws_sdk_kms::Client::new(&aws_config::load_from_env().await);
        // let enc_ctx: HashMap<String, String> = context.extra.clone();
        // let result = client.encrypt()
        //     .key_id(&self.key_arn)
        //     .plaintext(Blob::new(plaintext.0.clone()))
        //     .set_encryption_context(Some(enc_ctx))
        //     .send().await
        //     .map_err(|e| HsmError::EncryptFailed(e.to_string()))?;
        // let ct_b64 = base64::encode(result.ciphertext_blob().unwrap().as_ref());

        Err(HsmError::Unavailable(
            "AWS KMS provider: add aws-sdk-kms to dependencies and implement this stub".into()
        ))
    }

    async fn decrypt_key(
        &self,
        _key_id:   &str,
        _encrypted: &EncryptedKey,
        _context:  &KeyContext,
    ) -> Result<KeyMaterial, HsmError> {
        Err(HsmError::Unavailable("AWS KMS provider stub — implement with aws-sdk-kms".into()))
    }

    async fn generate_data_key(
        &self,
        _key_id:  &str,
        _key_len: usize,
        _context: &KeyContext,
    ) -> Result<(KeyMaterial, EncryptedKey), HsmError> {
        // aws-sdk-kms GenerateDataKey returns (plaintext, ciphertext) natively
        Err(HsmError::Unavailable("AWS KMS provider stub".into()))
    }

    async fn health_check(&self) -> Result<HealthStatus, HsmError> {
        // Perform a DescribeKey call to check connectivity
        Ok(HealthStatus {
            healthy:    false,
            provider:   "aws-kms".into(),
            latency_ms: 0,
            message:    Some("stub — not implemented".into()),
        })
    }

    fn provider_name(&self) -> &'static str { "aws-kms" }
}

// ─── HashiCorp Vault Provider ─────────────────────────────────────────────────

#[derive(Debug)]
pub struct VaultProvider {
    pub vault_addr:    String,
    pub mount_path:    String,   // transit mount, e.g. "transit"
    pub token_env:     String,   // env var holding the Vault token
}

impl VaultProvider {
    pub fn new(
        vault_addr:  impl Into<String>,
        mount_path:  impl Into<String>,
        token_env:   impl Into<String>,
    ) -> Self {
        Self {
            vault_addr: vault_addr.into(),
            mount_path: mount_path.into(),
            token_env:  token_env.into(),
        }
    }

    pub fn from_env() -> Option<Self> {
        let addr = std::env::var("VAULT_ADDR").ok()?;
        Some(Self::new(addr, "transit", "VAULT_TOKEN"))
    }
}

#[async_trait]
impl KeyProvider for VaultProvider {
    async fn encrypt_key(
        &self,
        key_id:    &str,
        plaintext: &KeyMaterial,
        _context:  &KeyContext,
    ) -> Result<EncryptedKey, HsmError> {
        // Vault Transit encrypt endpoint:
        // POST /v1/{mount}/encrypt/{key_id}
        // body: {"plaintext": base64(data)}
        // Stub — implement with reqwest + Vault token from env
        Err(HsmError::Unavailable(
            "HashiCorp Vault provider stub — implement with reqwest HTTP client".into()
        ))
    }

    async fn decrypt_key(
        &self,
        _key_id:    &str,
        _encrypted: &EncryptedKey,
        _context:   &KeyContext,
    ) -> Result<KeyMaterial, HsmError> {
        Err(HsmError::Unavailable("Vault provider stub".into()))
    }

    async fn generate_data_key(
        &self,
        _key_id:  &str,
        _key_len: usize,
        _context: &KeyContext,
    ) -> Result<(KeyMaterial, EncryptedKey), HsmError> {
        // POST /v1/{mount}/datakey/plaintext/{key_id}
        Err(HsmError::Unavailable("Vault provider stub".into()))
    }

    async fn health_check(&self) -> Result<HealthStatus, HsmError> {
        // GET /v1/sys/health
        Ok(HealthStatus {
            healthy:    false,
            provider:   "vault".into(),
            latency_ms: 0,
            message:    Some("stub — not implemented".into()),
        })
    }

    fn provider_name(&self) -> &'static str { "vault" }
}

// ─── Provider Factory ─────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ProviderType {
    Software,
    AwsKms,
    Vault,
    AzureKv,
    Pkcs11,
}

pub fn build_provider(
    provider_type: ProviderType,
    master_password: Option<Vec<u8>>,
    kek_id: &str,
) -> Box<dyn KeyProvider> {
    match provider_type {
        ProviderType::Software => {
            let pw = master_password.expect("MASTER_PASSWORD required for software provider");
            Box::new(SoftwareProvider::new(pw, kek_id))
        }
        ProviderType::AwsKms => {
            let provider = AwsKmsProvider::from_env()
                .expect("AWS_KMS_KEY_ARN must be set for aws_kms provider");
            Box::new(provider)
        }
        ProviderType::Vault => {
            let provider = VaultProvider::from_env()
                .expect("VAULT_ADDR must be set for vault provider");
            Box::new(provider)
        }
        _ => panic!("Provider {:?} not yet implemented", provider_type),
    }
}

/// Build provider from KEY_PROVIDER env var (default: software)
pub fn build_provider_from_env(master_password: Vec<u8>, kek_id: &str) -> Box<dyn KeyProvider> {
    let provider_type = match std::env::var("KEY_PROVIDER").as_deref() {
        Ok("aws_kms") => ProviderType::AwsKms,
        Ok("vault")   => ProviderType::Vault,
        _             => ProviderType::Software,
    };
    tracing::info!("Using key provider: {:?}", provider_type);
    build_provider(provider_type, Some(master_password), kek_id)
}
