// ============================================================================
// crypto/engine.rs — Encryption Engine Core
// AES-256-GCM + ChaCha20-Poly1305 dual-layer encryption
// Key Envelope system + DEK (Data Encryption Key) rotation
// ============================================================================

use aes_gcm::{
    aead::{Aead, AeadCore, KeyInit, OsRng},
    Aes256Gcm, Key, Nonce,
};
use chacha20poly1305::ChaCha20Poly1305;
use argon2::{Argon2, PasswordHasher, PasswordVerifier, password_hash::SaltString};
use hmac::{Hmac, Mac};
use sha2::Sha256;
use zeroize::{Zeroize, ZeroizeOnDrop};
use rand::RngCore;
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use serde::{Deserialize, Serialize};
use thiserror::Error;
use std::fmt;

type HmacSha256 = Hmac<Sha256>;

// ─── Errors ──────────────────────────────────────────────────────────────────

#[derive(Error, Debug)]
pub enum CryptoError {
    #[error("Encryption failed: {0}")]
    EncryptionFailed(String),
    #[error("Decryption failed — invalid key or tampered data")]
    DecryptionFailed,
    #[error("Invalid key material")]
    InvalidKey,
    #[error("Key derivation failed: {0}")]
    KdfFailed(String),
    #[error("HMAC verification failed")]
    HmacMismatch,
    #[error("Serialization error: {0}")]
    SerdeError(#[from] serde_json::Error),
    #[error("Base64 decode error: {0}")]
    Base64Error(#[from] base64::DecodeError),
}

// ─── Key Types ───────────────────────────────────────────────────────────────

/// Master Key Encryption Key (KEK) — never stored, derived from master password
#[derive(Clone, Zeroize, ZeroizeOnDrop)]
pub struct MasterKek(pub [u8; 32]);

impl fmt::Debug for MasterKek {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "MasterKek([REDACTED])")
    }
}

/// Data Encryption Key (DEK) — per-secret, encrypted by KEK
#[derive(Clone, Zeroize, ZeroizeOnDrop)]
pub struct DataKey(pub [u8; 32]);

impl fmt::Debug for DataKey {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "DataKey([REDACTED])")
    }
}

/// Encrypted envelope: DEK wrapped by KEK
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct KeyEnvelope {
    pub algorithm:      String,   // "AES256GCM" | "CHACHA20POLY1305"
    pub kek_id:         String,   // which KEK version encrypted this
    pub encrypted_dek:  String,   // base64url(nonce || ciphertext || tag)
    pub created_at:     i64,
}

/// Sealed secret payload — what gets stored in DB
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SealedSecret {
    pub version:    u8,
    pub algorithm:  String,
    pub envelope:   KeyEnvelope,
    pub nonce:      String,       // base64url
    pub ciphertext: String,       // base64url
    pub hmac:       String,       // base64url — integrity check over all fields
}

// ─── Crypto Engine ───────────────────────────────────────────────────────────

#[derive(Debug)]
pub struct CryptoEngine {
    kek_id: String,
}

impl CryptoEngine {
    pub fn new(kek_id: impl Into<String>) -> Self {
        Self { kek_id: kek_id.into() }
    }

    // ── Key Derivation ──────────────────────────────────────────────────────

    /// Derive KEK from master password using Argon2id (memory-hard KDF)
    pub fn derive_kek(
        master_password: &[u8],
        salt: &[u8; 32],
    ) -> Result<MasterKek, CryptoError> {
        let argon2 = Argon2::new(
            argon2::Algorithm::Argon2id,
            argon2::Version::V0x13,
            argon2::Params::new(
                65536,  // 64 MiB memory
                3,      // 3 iterations
                4,      // 4 parallelism
                Some(32),
            ).map_err(|e| CryptoError::KdfFailed(e.to_string()))?,
        );

        let mut output = [0u8; 32];
        argon2.hash_password_into(master_password, salt, &mut output)
            .map_err(|e| CryptoError::KdfFailed(e.to_string()))?;

        Ok(MasterKek(output))
    }

    /// Derive context-specific subkey using HKDF-SHA256
    pub fn derive_subkey(
        kek: &MasterKek,
        context: &str,
        index: u32,
    ) -> [u8; 32] {
        use sha2::Digest;
        let mut hasher = sha2::Sha256::new();
        hasher.update(b"scs-v1-hkdf:");
        hasher.update(context.as_bytes());
        hasher.update(b":");
        hasher.update(&index.to_be_bytes());
        hasher.update(b":");
        hasher.update(&kek.0);
        let result = hasher.finalize();
        let mut out = [0u8; 32];
        out.copy_from_slice(&result);
        out
    }

    /// Generate a fresh random DEK
    pub fn generate_dek() -> DataKey {
        let mut key = [0u8; 32];
        OsRng.fill_bytes(&mut key);
        DataKey(key)
    }

    // ── Envelope Operations ─────────────────────────────────────────────────

    /// Wrap (encrypt) a DEK with the KEK using AES-256-GCM
    pub fn wrap_dek(
        &self,
        kek: &MasterKek,
        dek: &DataKey,
    ) -> Result<KeyEnvelope, CryptoError> {
        let cipher = Aes256Gcm::new(Key::<Aes256Gcm>::from_slice(&kek.0));
        let nonce = Aes256Gcm::generate_nonce(&mut OsRng);

        let ciphertext = cipher
            .encrypt(&nonce, dek.0.as_ref())
            .map_err(|e| CryptoError::EncryptionFailed(e.to_string()))?;

        let mut payload = Vec::with_capacity(12 + ciphertext.len());
        payload.extend_from_slice(&nonce);
        payload.extend_from_slice(&ciphertext);

        Ok(KeyEnvelope {
            algorithm:     "AES256GCM".into(),
            kek_id:        self.kek_id.clone(),
            encrypted_dek: URL_SAFE_NO_PAD.encode(&payload),
            created_at:    chrono::Utc::now().timestamp(),
        })
    }

    /// Unwrap (decrypt) a DEK from envelope using KEK
    pub fn unwrap_dek(
        kek: &MasterKek,
        envelope: &KeyEnvelope,
    ) -> Result<DataKey, CryptoError> {
        let payload = URL_SAFE_NO_PAD.decode(&envelope.encrypted_dek)?;
        if payload.len() < 12 {
            return Err(CryptoError::DecryptionFailed);
        }

        let (nonce_bytes, ciphertext) = payload.split_at(12);
        let nonce = Nonce::from_slice(nonce_bytes);

        match envelope.algorithm.as_str() {
            "AES256GCM" => {
                let cipher = Aes256Gcm::new(Key::<Aes256Gcm>::from_slice(&kek.0));
                let plaintext = cipher
                    .decrypt(nonce, ciphertext)
                    .map_err(|_| CryptoError::DecryptionFailed)?;

                if plaintext.len() != 32 {
                    return Err(CryptoError::InvalidKey);
                }
                let mut key = [0u8; 32];
                key.copy_from_slice(&plaintext);
                Ok(DataKey(key))
            }
            _ => Err(CryptoError::InvalidKey),
        }
    }

    // ── Secret Seal / Unseal ────────────────────────────────────────────────

    /// Seal (encrypt + MAC) a plaintext secret value
    pub fn seal(
        &self,
        kek: &MasterKek,
        plaintext: &[u8],
        associated_data: &[u8], // secret name + namespace for AAD binding
    ) -> Result<SealedSecret, CryptoError> {
        let dek = Self::generate_dek();
        let envelope = self.wrap_dek(kek, &dek)?;

        // Encrypt with ChaCha20-Poly1305 for the actual secret payload
        use chacha20poly1305::{KeyInit as _, aead::Aead as _};
        let cipher = ChaCha20Poly1305::new(
            chacha20poly1305::Key::from_slice(&dek.0)
        );
        let nonce_bytes = {
            let n = ChaCha20Poly1305::generate_nonce(&mut OsRng);
            n
        };

        let ciphertext = cipher
            .encrypt(&nonce_bytes, chacha20poly1305::aead::Payload {
                msg: plaintext,
                aad: associated_data,
            })
            .map_err(|e| CryptoError::EncryptionFailed(e.to_string()))?;

        let nonce_b64 = URL_SAFE_NO_PAD.encode(nonce_bytes.as_slice());
        let ct_b64 = URL_SAFE_NO_PAD.encode(&ciphertext);

        // HMAC-SHA256 over all structural fields (tamper detection)
        let hmac_key = Self::derive_subkey(kek, "hmac-integrity", 1);
        let mac_value = Self::compute_hmac(
            &hmac_key,
            &[
                envelope.encrypted_dek.as_bytes(),
                nonce_b64.as_bytes(),
                ct_b64.as_bytes(),
                associated_data,
            ],
        );

        Ok(SealedSecret {
            version:    1,
            algorithm:  "CHACHA20POLY1305".into(),
            envelope,
            nonce:      nonce_b64,
            ciphertext: ct_b64,
            hmac:       URL_SAFE_NO_PAD.encode(mac_value),
        })
    }

    /// Unseal (verify MAC + decrypt) a sealed secret
    pub fn unseal(
        kek: &MasterKek,
        sealed: &SealedSecret,
        associated_data: &[u8],
    ) -> Result<Vec<u8>, CryptoError> {
        // 1. Verify HMAC first (fail-fast on tampering)
        let hmac_key = Self::derive_subkey(kek, "hmac-integrity", 1);
        let expected_mac = Self::compute_hmac(
            &hmac_key,
            &[
                sealed.envelope.encrypted_dek.as_bytes(),
                sealed.nonce.as_bytes(),
                sealed.ciphertext.as_bytes(),
                associated_data,
            ],
        );
        let stored_mac = URL_SAFE_NO_PAD.decode(&sealed.hmac)?;
        if !constant_time_eq(&expected_mac, &stored_mac) {
            return Err(CryptoError::HmacMismatch);
        }

        // 2. Unwrap DEK
        let dek = Self::unwrap_dek(kek, &sealed.envelope)?;

        // 3. Decrypt payload
        use chacha20poly1305::{KeyInit as _, aead::Aead as _};
        let cipher = ChaCha20Poly1305::new(
            chacha20poly1305::Key::from_slice(&dek.0)
        );
        let nonce_bytes = URL_SAFE_NO_PAD.decode(&sealed.nonce)?;
        let nonce = chacha20poly1305::Nonce::from_slice(&nonce_bytes);
        let ciphertext = URL_SAFE_NO_PAD.decode(&sealed.ciphertext)?;

        let plaintext = cipher
            .decrypt(nonce, chacha20poly1305::aead::Payload {
                msg: &ciphertext,
                aad: associated_data,
            })
            .map_err(|_| CryptoError::DecryptionFailed)?;

        Ok(plaintext)
    }

    // ── Utilities ───────────────────────────────────────────────────────────

    fn compute_hmac(key: &[u8; 32], parts: &[&[u8]]) -> Vec<u8> {
        let mut mac = <HmacSha256 as Mac>::new_from_slice(key)
            .expect("HMAC key size is always valid");
        for part in parts {
            mac.update(part);
            mac.update(b"\x00"); // domain separator
        }
        mac.finalize().into_bytes().to_vec()
    }

    /// Hash a password for service accounts (Argon2id)
    pub fn hash_password(password: &str) -> Result<String, CryptoError> {
        let salt = SaltString::generate(&mut OsRng);
        let argon2 = Argon2::default();
        Ok(argon2
            .hash_password(password.as_bytes(), &salt)
            .map_err(|e| CryptoError::KdfFailed(e.to_string()))?
            .to_string())
    }

    pub fn verify_password(password: &str, hash: &str) -> Result<bool, CryptoError> {
        use argon2::password_hash::PasswordHash;
        let parsed_hash = PasswordHash::new(hash)
            .map_err(|e| CryptoError::KdfFailed(e.to_string()))?;
        Ok(Argon2::default()
            .verify_password(password.as_bytes(), &parsed_hash)
            .is_ok())
    }

    /// Generate cryptographically secure random token
    pub fn generate_token(bytes: usize) -> String {
        let mut buf = vec![0u8; bytes];
        OsRng.fill_bytes(&mut buf);
        URL_SAFE_NO_PAD.encode(&buf)
    }

    /// Generate a new random KEK salt
    pub fn generate_salt() -> [u8; 32] {
        let mut salt = [0u8; 32];
        OsRng.fill_bytes(&mut salt);
        salt
    }
}

/// Constant-time byte comparison (prevent timing attacks)
#[inline]
fn constant_time_eq(a: &[u8], b: &[u8]) -> bool {
    if a.len() != b.len() {
        return false;
    }
    let mut diff = 0u8;
    for (x, y) in a.iter().zip(b.iter()) {
        diff |= x ^ y;
    }
    diff == 0
}

// ─── Key Rotation Manager ─────────────────────────────────────────────────────

#[derive(Debug)]
pub struct KeyRotationPlan {
    pub secrets_to_reencrypt: Vec<String>, // secret IDs
    pub old_kek_id:           String,
    pub new_kek_id:           String,
}

impl KeyRotationPlan {
    pub fn new(old_kek_id: impl Into<String>, new_kek_id: impl Into<String>, secret_ids: Vec<String>) -> Self {
        Self {
            old_kek_id: old_kek_id.into(),
            new_kek_id: new_kek_id.into(),
            secrets_to_reencrypt: secret_ids,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn make_kek() -> MasterKek {
        let salt = [0u8; 32];
        CryptoEngine::derive_kek(b"test-master-password-secure-123!", &salt).unwrap()
    }

    #[test]
    fn test_seal_unseal_roundtrip() {
        let engine = CryptoEngine::new("kek-v1");
        let kek = make_kek();
        let plaintext = b"super-secret-api-key-value-12345";
        let aad = b"myapp:production:DATABASE_URL";

        let sealed = engine.seal(&kek, plaintext, aad).unwrap();
        let recovered = CryptoEngine::unseal(&kek, &sealed, aad).unwrap();

        assert_eq!(plaintext.to_vec(), recovered);
    }

    #[test]
    fn test_tampered_aad_fails() {
        let engine = CryptoEngine::new("kek-v1");
        let kek = make_kek();
        let sealed = engine.seal(&kek, b"secret-value", b"correct-aad").unwrap();
        let result = CryptoEngine::unseal(&kek, &sealed, b"wrong-aad");
        assert!(result.is_err());
    }

    #[test]
    fn test_dek_wrap_unwrap() {
        let engine = CryptoEngine::new("kek-v1");
        let kek = make_kek();
        let dek = CryptoEngine::generate_dek();
        let envelope = engine.wrap_dek(&kek, &dek).unwrap();
        let recovered = CryptoEngine::unwrap_dek(&kek, &envelope).unwrap();
        assert_eq!(dek.0, recovered.0);
    }

    #[test]
    fn test_password_hash_verify() {
        let hash = CryptoEngine::hash_password("my-secure-password").unwrap();
        assert!(CryptoEngine::verify_password("my-secure-password", &hash).unwrap());
        assert!(!CryptoEngine::verify_password("wrong-password", &hash).unwrap());
    }

    #[test]
    fn test_wrong_kek_fails() {
        let engine = CryptoEngine::new("kek-v1");
        let kek1 = make_kek();
        let salt2 = [1u8; 32];
        let kek2 = CryptoEngine::derive_kek(b"different-master-key-entirely!!", &salt2).unwrap();

        let sealed = engine.seal(&kek1, b"secret", b"aad").unwrap();
        let result = CryptoEngine::unseal(&kek2, &sealed, b"aad");
        assert!(result.is_err());
    }
}
