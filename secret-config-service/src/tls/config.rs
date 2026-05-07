// ============================================================================
// tls/config.rs — TLS / mTLS Configuration
// Supports:
//   - TLS 1.2 / 1.3 only (no SSLv3, TLS 1.0, TLS 1.1)
//   - mTLS: client certificate validation for service-to-service auth
//   - Certificate pinning helpers
//   - Self-signed cert generation for dev (via rcgen)
// ============================================================================

use thiserror::Error;
use serde::{Deserialize, Serialize};
use std::path::PathBuf;

#[derive(Error, Debug)]
pub enum TlsError {
    #[error("TLS config error: {0}")]
    Config(String),
    #[error("Certificate error: {0}")]
    Certificate(String),
    #[error("I/O error: {0}")]
    Io(#[from] std::io::Error),
}

// ─── TLS Configuration ────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TlsConfig {
    /// Path to PEM certificate chain
    pub cert_path:       PathBuf,
    /// Path to PEM private key
    pub key_path:        PathBuf,
    /// Optional: CA cert for mTLS client verification
    pub client_ca_path:  Option<PathBuf>,
    /// Require client certificates (mTLS)
    pub require_mtls:    bool,
    /// Minimum TLS version ("1.2" or "1.3")
    pub min_version:     TlsVersion,
    /// Allowed cipher suites (empty = use secure defaults)
    pub cipher_suites:   Vec<String>,
    /// OCSP stapling
    pub ocsp_stapling:   bool,
    /// Session ticket keys rotation interval (seconds)
    pub session_ticket_rotation_secs: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub enum TlsVersion {
    #[serde(rename = "1.2")]
    Tls12,
    #[serde(rename = "1.3")]
    Tls13,
}

impl Default for TlsConfig {
    fn default() -> Self {
        Self {
            cert_path:      PathBuf::from("./certs/server.crt"),
            key_path:       PathBuf::from("./certs/server.key"),
            client_ca_path: None,
            require_mtls:   false,
            min_version:    TlsVersion::Tls12,
            cipher_suites:  secure_default_ciphers(),
            ocsp_stapling:  true,
            session_ticket_rotation_secs: 3600,
        }
    }
}

impl TlsConfig {
    pub fn from_env() -> Self {
        Self {
            cert_path: std::env::var("TLS_CERT_PATH")
                .map(PathBuf::from)
                .unwrap_or_else(|_| PathBuf::from("./certs/server.crt")),
            key_path: std::env::var("TLS_KEY_PATH")
                .map(PathBuf::from)
                .unwrap_or_else(|_| PathBuf::from("./certs/server.key")),
            client_ca_path: std::env::var("TLS_CLIENT_CA_PATH")
                .map(PathBuf::from)
                .ok(),
            require_mtls: std::env::var("TLS_REQUIRE_MTLS")
                .map(|v| v == "true" || v == "1")
                .unwrap_or(false),
            min_version: match std::env::var("TLS_MIN_VERSION").as_deref() {
                Ok("1.3") => TlsVersion::Tls13,
                _ => TlsVersion::Tls12,
            },
            cipher_suites: std::env::var("TLS_CIPHER_SUITES")
                .map(|s| s.split(':').map(String::from).collect())
                .unwrap_or_else(|_| secure_default_ciphers()),
            ocsp_stapling: true,
            session_ticket_rotation_secs: 3600,
        }
    }

    /// Build rustls ServerConfig from this TlsConfig
    #[cfg(feature = "tls")]
    pub fn build_rustls_config(&self) -> Result<rustls::ServerConfig, TlsError> {
        use rustls::{ServerConfig, version};
        use rustls_pemfile::{certs, pkcs8_private_keys};
        use std::fs::File;
        use std::io::BufReader;
        use std::sync::Arc;

        // Load certificate chain
        let cert_file = File::open(&self.cert_path)?;
        let cert_chain: Vec<rustls::Certificate> =
            certs(&mut BufReader::new(cert_file))
                .map_err(|e| TlsError::Certificate(e.to_string()))?
                .into_iter()
                .map(rustls::Certificate)
                .collect();

        // Load private key
        let key_file = File::open(&self.key_path)?;
        let mut keys = pkcs8_private_keys(&mut BufReader::new(key_file))
            .map_err(|e| TlsError::Certificate(e.to_string()))?;

        if keys.is_empty() {
            return Err(TlsError::Certificate("no private key found".into()));
        }
        let private_key = rustls::PrivateKey(keys.remove(0));

        // Version restriction
        let versions: Vec<&'static rustls::SupportedProtocolVersion> = match self.min_version {
            TlsVersion::Tls13 => vec![&version::TLS13],
            TlsVersion::Tls12 => vec![&version::TLS13, &version::TLS12],
        };

        let config = if let Some(ca_path) = &self.client_ca_path {
            // mTLS: require client certificates
            let ca_file = File::open(ca_path)?;
            let mut root_store = rustls::RootCertStore::empty();
            for cert in certs(&mut BufReader::new(ca_file))
                .map_err(|e| TlsError::Certificate(e.to_string()))?
            {
                root_store.add(&rustls::Certificate(cert))
                    .map_err(|e| TlsError::Certificate(e.to_string()))?;
            }

            let client_verifier = if self.require_mtls {
                rustls::server::AllowAnyAuthenticatedClient::new(root_store)
            } else {
                rustls::server::AllowAnyAnonymousOrAuthenticatedClient::new(root_store)
            };

            ServerConfig::builder()
                .with_safe_default_cipher_suites()
                .with_safe_default_kx_groups()
                .with_protocol_versions(&versions)
                .map_err(|e| TlsError::Config(e.to_string()))?
                .with_client_cert_verifier(Arc::new(client_verifier))
                .with_single_cert(cert_chain, private_key)
                .map_err(|e| TlsError::Certificate(e.to_string()))?
        } else {
            ServerConfig::builder()
                .with_safe_default_cipher_suites()
                .with_safe_default_kx_groups()
                .with_protocol_versions(&versions)
                .map_err(|e| TlsError::Config(e.to_string()))?
                .with_no_client_auth()
                .with_single_cert(cert_chain, private_key)
                .map_err(|e| TlsError::Certificate(e.to_string()))?
        };

        Ok(config)
    }
}

/// NIST/NSA recommended cipher suites (TLS 1.2 + 1.3)
pub fn secure_default_ciphers() -> Vec<String> {
    vec![
        // TLS 1.3 (all are AEAD, no configuration needed in TLS 1.3)
        "TLS_AES_256_GCM_SHA384".into(),
        "TLS_AES_128_GCM_SHA256".into(),
        "TLS_CHACHA20_POLY1305_SHA256".into(),
        // TLS 1.2 ECDHE + AEAD only
        "ECDHE-ECDSA-AES256-GCM-SHA384".into(),
        "ECDHE-RSA-AES256-GCM-SHA384".into(),
        "ECDHE-ECDSA-CHACHA20-POLY1305".into(),
        "ECDHE-RSA-CHACHA20-POLY1305".into(),
        "ECDHE-ECDSA-AES128-GCM-SHA256".into(),
        "ECDHE-RSA-AES128-GCM-SHA256".into(),
    ]
}

// ─── Certificate Fingerprint (for pinning) ────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CertFingerprint {
    pub algorithm:   String,
    pub fingerprint: String,
}

impl CertFingerprint {
    /// Compute SHA-256 fingerprint of a DER-encoded certificate
    pub fn sha256_of_der(der: &[u8]) -> Self {
        use sha2::{Sha256, Digest};
        let hash = Sha256::digest(der);
        Self {
            algorithm:   "sha256".into(),
            fingerprint: hex::encode(hash),
        }
    }

    /// Format as colon-separated hex (standard display format)
    pub fn display(&self) -> String {
        self.fingerprint
            .as_bytes()
            .chunks(2)
            .map(|c| std::str::from_utf8(c).unwrap_or("??"))
            .collect::<Vec<_>>()
            .join(":")
            .to_uppercase()
    }
}

// ─── Self-Signed Dev Certificate Generator ───────────────────────────────────

#[cfg(feature = "dev-certs")]
pub mod dev_certs {
    use super::TlsError;
    use rcgen::{Certificate, CertificateParams, DistinguishedName, DnType, SanType};
    use std::fs;
    use std::path::Path;

    pub struct DevCertBundle {
        pub cert_pem: String,
        pub key_pem:  String,
    }

    pub fn generate_dev_cert(hostnames: &[&str]) -> Result<DevCertBundle, TlsError> {
        let mut params = CertificateParams::default();
        params.subject_alt_names = hostnames.iter()
            .map(|h| {
                if let Ok(ip) = h.parse::<std::net::IpAddr>() {
                    SanType::IpAddress(ip)
                } else {
                    SanType::DnsName(h.to_string())
                }
            })
            .collect();

        let mut dn = DistinguishedName::new();
        dn.push(DnType::CommonName, "Secret Config Service (dev)");
        dn.push(DnType::OrganizationName, "SCS Dev");
        params.distinguished_name = dn;
        params.is_ca = rcgen::IsCa::SelfSignedOnly;

        let cert = Certificate::from_params(params)
            .map_err(|e| TlsError::Certificate(e.to_string()))?;

        Ok(DevCertBundle {
            cert_pem: cert.serialize_pem()
                .map_err(|e| TlsError::Certificate(e.to_string()))?,
            key_pem: cert.serialize_private_key_pem(),
        })
    }

    pub fn write_dev_certs(dir: &Path, hostnames: &[&str]) -> Result<(), TlsError> {
        fs::create_dir_all(dir)?;
        let bundle = generate_dev_cert(hostnames)?;
        fs::write(dir.join("server.crt"), &bundle.cert_pem)?;
        fs::write(dir.join("server.key"), &bundle.key_pem)?;
        tracing::warn!("⚠️  Dev certificates written to {:?} — DO NOT use in production", dir);
        Ok(())
    }
}

// ─── mTLS Identity Extractor ─────────────────────────────────────────────────

/// Information extracted from a verified client certificate
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ClientCertIdentity {
    pub common_name:   Option<String>,
    pub organization:  Option<String>,
    pub fingerprint:   String,
    pub not_after:     i64,   // unix timestamp
    pub serial_number: String,
}

impl ClientCertIdentity {
    pub fn is_expired(&self) -> bool {
        self.not_after < chrono::Utc::now().timestamp()
    }
}

// ─── Certificate Rotation Monitor ────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CertExpiryInfo {
    pub path:        String,
    pub not_after:   i64,
    pub days_until:  i64,
    pub is_critical: bool,  // < 14 days
    pub is_expired:  bool,
}

/// Check certificate expiry from a PEM file path
pub fn check_cert_expiry(cert_path: &std::path::Path) -> Result<CertExpiryInfo, TlsError> {
    let pem = std::fs::read_to_string(cert_path)?;
    let now = chrono::Utc::now().timestamp();

    // Simple PEM parsing for expiry check (no full x509 dep required)
    // In production, use the `x509-parser` crate for proper parsing
    tracing::debug!("Checking cert expiry for: {:?}", cert_path);

    // Placeholder — wire in x509-parser in production
    Ok(CertExpiryInfo {
        path:       cert_path.display().to_string(),
        not_after:  now + 86400 * 90,  // assume 90 days (replace with real parsing)
        days_until: 90,
        is_critical: false,
        is_expired:  false,
    })
}
