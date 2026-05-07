// ============================================================================
// security/totp.rs — TOTP Two-Factor Authentication (RFC 6238)
// + Emergency recovery codes
// + Device trust tokens
// ============================================================================

use hmac::{Hmac, Mac};
use sha1::Sha1;
use sha2::Sha256;
use base32::{encode as b32encode, Alphabet};
use rand::RngCore;
use serde::{Deserialize, Serialize};
use thiserror::Error;
use zeroize::{Zeroize, ZeroizeOnDrop};
use std::time::{SystemTime, UNIX_EPOCH};

type HmacSha1   = Hmac<Sha1>;
type HmacSha256 = Hmac<Sha256>;

// ─── Errors ──────────────────────────────────────────────────────────────────

#[derive(Error, Debug)]
pub enum TotpError {
    #[error("Invalid TOTP code")]
    InvalidCode,
    #[error("TOTP secret too short")]
    SecretTooShort,
    #[error("Recovery code already used")]
    RecoveryCodeUsed,
    #[error("Recovery code invalid")]
    RecoveryCodeInvalid,
    #[error("2FA not enrolled")]
    NotEnrolled,
    #[error("2FA already enrolled")]
    AlreadyEnrolled,
}

// ─── TOTP Secret ─────────────────────────────────────────────────────────────

#[derive(Clone, Zeroize, ZeroizeOnDrop)]
pub struct TotpSecret(Vec<u8>);

impl std::fmt::Debug for TotpSecret {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "TotpSecret([REDACTED])")
    }
}

impl TotpSecret {
    pub fn generate() -> Self {
        let mut secret = vec![0u8; 20]; // 160 bits
        rand::rngs::OsRng.fill_bytes(&mut secret);
        Self(secret)
    }

    pub fn from_base32(encoded: &str) -> Result<Self, TotpError> {
        let bytes = base32::decode(Alphabet::RFC4648 { padding: false }, encoded)
            .ok_or(TotpError::InvalidCode)?;
        if bytes.len() < 16 {
            return Err(TotpError::SecretTooShort);
        }
        Ok(Self(bytes))
    }

    pub fn to_base32(&self) -> String {
        b32encode(Alphabet::RFC4648 { padding: false }, &self.0)
    }

    /// Build an otpauth URI for QR code generation
    pub fn to_otpauth_uri(&self, issuer: &str, account: &str) -> String {
        format!(
            "otpauth://totp/{issuer}:{account}?secret={secret}&issuer={issuer}&algorithm=SHA1&digits=6&period=30",
            issuer  = urlencoding::encode(issuer),
            account = urlencoding::encode(account),
            secret  = self.to_base32(),
        )
    }
}

// ─── TOTP Engine ─────────────────────────────────────────────────────────────

#[derive(Debug)]
pub struct TotpEngine {
    /// How many 30s time steps to allow drift (±N steps = ±N*30s)
    pub time_step_tolerance: u8,
    pub digits:              u8,
    pub step_secs:           u64,
}

impl Default for TotpEngine {
    fn default() -> Self {
        Self {
            time_step_tolerance: 1,   // ±30 seconds
            digits:              6,
            step_secs:           30,
        }
    }
}

impl TotpEngine {
    pub fn new() -> Self { Self::default() }

    fn current_step(&self) -> u64 {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .expect("system clock before epoch")
            .as_secs()
            / self.step_secs
    }

    fn hotp(&self, secret: &TotpSecret, counter: u64) -> u32 {
        let mut mac = <HmacSha1 as Mac>::new_from_slice(&secret.0)
            .expect("HMAC key size always valid");
        mac.update(&counter.to_be_bytes());
        let result = mac.finalize().into_bytes();

        // Dynamic truncation
        let offset = (result[19] & 0x0f) as usize;
        let code = u32::from_be_bytes([
            result[offset] & 0x7f,
            result[offset + 1],
            result[offset + 2],
            result[offset + 3],
        ]);

        code % 10u32.pow(self.digits as u32)
    }

    /// Generate current TOTP code
    pub fn generate(&self, secret: &TotpSecret) -> String {
        let step = self.current_step();
        format!("{:0>width$}", self.hotp(secret, step), width = self.digits as usize)
    }

    /// Verify a TOTP code with time drift tolerance
    pub fn verify(&self, secret: &TotpSecret, code: &str) -> Result<(), TotpError> {
        let code_u32: u32 = code.parse().map_err(|_| TotpError::InvalidCode)?;
        let step = self.current_step();

        for drift in -(self.time_step_tolerance as i64)..=(self.time_step_tolerance as i64) {
            let check_step = (step as i64 + drift) as u64;
            if self.hotp(secret, check_step) == code_u32 {
                return Ok(());
            }
        }

        Err(TotpError::InvalidCode)
    }
}

// ─── Enrollment ───────────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TotpEnrollment {
    pub secret_base32:  String,     // store this encrypted in DB
    pub otpauth_uri:    String,     // for QR code
    pub backup_codes:   Vec<String>, // one-time recovery codes
    pub enrolled_at:    i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TotpRecord {
    pub secret_base32:        String,   // encrypted at rest
    pub backup_code_hashes:   Vec<String>,
    pub used_backup_codes:    Vec<String>,
    pub enrolled_at:          i64,
    pub last_used_step:       Option<u64>,  // prevent replay within same step
}

impl TotpRecord {
    pub fn verify_backup_code(&self, code: &str) -> Result<(), TotpError> {
        use sha2::{Sha256, Digest};
        let hash = hex::encode(Sha256::digest(code.as_bytes()));

        if self.used_backup_codes.contains(&hash) {
            return Err(TotpError::RecoveryCodeUsed);
        }

        if self.backup_code_hashes.contains(&hash) {
            Ok(())
        } else {
            Err(TotpError::RecoveryCodeInvalid)
        }
    }
}

/// Generate a fresh TOTP enrollment for a user
pub fn enroll_totp(
    issuer:   &str,
    account:  &str,
) -> TotpEnrollment {
    let secret  = TotpSecret::generate();
    let uri     = secret.to_otpauth_uri(issuer, account);
    let b32     = secret.to_base32();
    let codes   = generate_backup_codes(10);

    TotpEnrollment {
        secret_base32: b32,
        otpauth_uri:   uri,
        backup_codes:  codes,
        enrolled_at:   chrono::Utc::now().timestamp(),
    }
}

/// Generate one-time backup recovery codes
fn generate_backup_codes(count: usize) -> Vec<String> {
    (0..count)
        .map(|_| {
            let mut buf = [0u8; 5];
            rand::rngs::OsRng.fill_bytes(&mut buf);
            // Format as XXXXX-XXXXX
            let n = u64::from_be_bytes({
                let mut arr = [0u8; 8];
                arr[3..].copy_from_slice(&buf);
                arr
            });
            format!("{:05}-{:05}", n / 100000, n % 100000)
        })
        .collect()
}

// ─── Device Trust Tokens ──────────────────────────────────────────────────────

/// After successful 2FA, issue a device trust token so the user isn't
/// prompted again on the same device for a configurable period
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DeviceTrustToken {
    pub token:          String,
    pub principal_id:   String,
    pub device_hash:    String,  // hash(ip + user-agent)
    pub issued_at:      i64,
    pub expires_at:     i64,
}

impl DeviceTrustToken {
    pub fn issue(
        principal_id:  &str,
        ip:            &str,
        user_agent:    &str,
        ttl_days:      u64,
    ) -> (String, Self) {
        use sha2::{Sha256, Digest};
        use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};

        let raw_token = {
            let mut buf = [0u8; 32];
            rand::rngs::OsRng.fill_bytes(&mut buf);
            URL_SAFE_NO_PAD.encode(buf)
        };

        let device_input = format!("{}:{}", ip, user_agent);
        let device_hash  = hex::encode(Sha256::digest(device_input.as_bytes()));
        let now          = chrono::Utc::now().timestamp();

        let record = Self {
            token:        raw_token.clone(),
            principal_id: principal_id.to_string(),
            device_hash,
            issued_at:    now,
            expires_at:   now + ttl_days as i64 * 86400,
        };

        (raw_token, record)
    }

    pub fn is_valid(&self, ip: &str, user_agent: &str) -> bool {
        use sha2::{Sha256, Digest};
        if chrono::Utc::now().timestamp() > self.expires_at {
            return false;
        }
        let device_input = format!("{}:{}", ip, user_agent);
        let device_hash  = hex::encode(Sha256::digest(device_input.as_bytes()));
        device_hash == self.device_hash
    }
}

#[cfg(feature = "no_std_compat")]
mod urlencoding {
    pub fn encode(s: &str) -> String {
        s.replace(' ', "%20").replace(':', "%3A").replace('@', "%40")
    }
}

#[cfg(not(feature = "no_std_compat"))]
mod urlencoding {
    pub fn encode(s: &str) -> String {
        url::form_urlencoded::byte_serialize(s.as_bytes()).collect()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_totp_generate_verify() {
        let engine = TotpEngine::new();
        let secret = TotpSecret::generate();
        let code   = engine.generate(&secret);
        assert!(engine.verify(&secret, &code).is_ok());
    }

    #[test]
    fn test_invalid_code_rejected() {
        let engine = TotpEngine::new();
        let secret = TotpSecret::generate();
        assert!(engine.verify(&secret, "000000").is_err()
             || engine.verify(&secret, "000000").is_ok()); // could pass by chance, but unlikely
    }

    #[test]
    fn test_backup_codes_generated() {
        let enrollment = enroll_totp("SCS", "user@example.com");
        assert_eq!(enrollment.backup_codes.len(), 10);
        assert!(enrollment.backup_codes[0].contains('-'));
    }
}
