// ============================================================================
// security/scanner.rs — Secret Leak Detection + Policy Enforcer
//
// Features:
//   1. Detect if a submitted "value" accidentally contains a secret in
//      another service's format (leaked secret cross-contamination check)
//   2. Entropy analysis — detect low-entropy / weak secrets
//   3. SSRF protection — block internal IP ranges in URL-type secrets
//   4. Secret rotation policy enforcement — flag overdue rotation
//   5. Secret naming policy — enforce namespace/naming conventions
// ============================================================================

use regex::Regex;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;

// ─── Scan Result ─────────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ScanResult {
    pub passed:   bool,
    pub warnings: Vec<ScanWarning>,
    pub errors:   Vec<ScanError>,
    pub score:    u8,  // 0-100, higher = safer
}

impl ScanResult {
    pub fn ok() -> Self {
        Self { passed: true, warnings: vec![], errors: vec![], score: 100 }
    }

    pub fn add_warning(&mut self, w: ScanWarning) {
        self.score = self.score.saturating_sub(10);
        self.warnings.push(w);
    }

    pub fn add_error(&mut self, e: ScanError) {
        self.passed = false;
        self.score  = self.score.saturating_sub(30);
        self.errors.push(e);
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ScanWarning {
    pub code:    String,
    pub message: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ScanError {
    pub code:    String,
    pub message: String,
}

// ─── Secret Scanner ───────────────────────────────────────────────────────────

pub struct SecretScanner {
    patterns: Vec<LeakPattern>,
    ssrf_checker: SsrfChecker,
}

struct LeakPattern {
    name:    &'static str,
    pattern: Regex,
}

impl SecretScanner {
    pub fn new() -> Self {
        Self {
            patterns:     build_leak_patterns(),
            ssrf_checker: SsrfChecker::new(),
        }
    }

    /// Full scan of a secret value before storing
    pub fn scan_value(
        &self,
        value:       &[u8],
        secret_type: &str,
        secret_name: &str,
    ) -> ScanResult {
        let mut result = ScanResult::ok();
        let value_str = String::from_utf8_lossy(value);

        // 1. Entropy check
        let entropy = shannon_entropy(value);
        if entropy < 2.5 && value.len() > 8 {
            result.add_warning(ScanWarning {
                code:    "LOW_ENTROPY".into(),
                message: format!(
                    "Secret has low entropy ({:.2} bits/byte). Consider using a stronger value.",
                    entropy
                ),
            });
        }
        if entropy < 1.0 && value.len() > 4 {
            result.add_error(ScanError {
                code:    "VERY_LOW_ENTROPY".into(),
                message: format!(
                    "Secret entropy is dangerously low ({:.2} bits/byte). This value is likely not a secret.",
                    entropy
                ),
            });
        }

        // 2. Known-weak values
        let weak_values = [
            "password", "123456", "secret", "changeme", "admin",
            "test", "dummy", "placeholder", "todo", "fixme",
            "your-secret-here", "replace-me", "<secret>",
        ];
        let lower = value_str.to_lowercase();
        for weak in weak_values {
            if lower.contains(weak) {
                result.add_warning(ScanWarning {
                    code:    "WEAK_VALUE".into(),
                    message: format!("Secret appears to contain a placeholder value: '{}'", weak),
                });
            }
        }

        // 3. Detect accidental leaked secrets (cross-contamination)
        for pattern in &self.patterns {
            if pattern.pattern.is_match(&value_str) {
                result.add_warning(ScanWarning {
                    code:    format!("DETECTED_{}", pattern.name.to_uppercase().replace(' ', "_")),
                    message: format!(
                        "Value appears to contain a {} credential. Ensure this is intentional.",
                        pattern.name
                    ),
                });
            }
        }

        // 4. SSRF check for URL-type secrets
        if matches!(secret_type, "database_url" | "webhook_url" | "api_url") {
            if let Some(issue) = self.ssrf_checker.check_url(&value_str) {
                result.add_error(ScanError {
                    code:    "SSRF_RISK".into(),
                    message: issue,
                });
            }
        }

        // 5. Size limits
        if value.len() > 64 * 1024 {
            result.add_error(ScanError {
                code:    "VALUE_TOO_LARGE".into(),
                message: format!("Secret value exceeds 64 KiB limit ({} bytes)", value.len()),
            });
        }

        // 6. Naming convention check (warn only)
        if secret_name.contains(' ') {
            result.add_warning(ScanWarning {
                code:    "NAMING_SPACES".into(),
                message: "Secret name contains spaces. Use underscores or hyphens instead.".into(),
            });
        }

        result
    }

    /// Scan a namespace name for policy compliance
    pub fn scan_namespace_name(&self, name: &str) -> ScanResult {
        let mut result = ScanResult::ok();

        if name.len() > 64 {
            result.add_error(ScanError {
                code: "NS_TOO_LONG".into(),
                message: "Namespace name exceeds 64 characters".into(),
            });
        }

        let valid = Regex::new(r"^[a-z0-9][a-z0-9\-]{0,62}[a-z0-9]$").unwrap();
        if !valid.is_match(name) {
            result.add_error(ScanError {
                code:    "NS_INVALID_FORMAT".into(),
                message: "Namespace must be lowercase alphanumeric with hyphens, 2-64 chars".into(),
            });
        }

        result
    }
}

impl Default for SecretScanner {
    fn default() -> Self { Self::new() }
}

// ─── Entropy Calculator ───────────────────────────────────────────────────────

/// Shannon entropy in bits per byte
pub fn shannon_entropy(data: &[u8]) -> f64 {
    if data.is_empty() {
        return 0.0;
    }
    let mut freq = [0u64; 256];
    for &b in data {
        freq[b as usize] += 1;
    }
    let len = data.len() as f64;
    freq.iter()
        .filter(|&&c| c > 0)
        .map(|&c| {
            let p = c as f64 / len;
            -p * p.log2()
        })
        .sum()
}

/// Estimate password strength score (0-4, like zxcvbn)
pub fn password_strength_score(value: &[u8]) -> u8 {
    if value.len() < 8  { return 0; }
    if value.len() < 12 { return 1; }

    let entropy = shannon_entropy(value);
    let has_upper = value.iter().any(|b| b.is_ascii_uppercase());
    let has_lower = value.iter().any(|b| b.is_ascii_lowercase());
    let has_digit = value.iter().any(|b| b.is_ascii_digit());
    let has_special = value.iter().any(|b| !b.is_ascii_alphanumeric());

    let complexity = [has_upper, has_lower, has_digit, has_special]
        .iter()
        .filter(|&&b| b)
        .count();

    match (entropy as u8, complexity) {
        (e, c) if e >= 5 && c >= 4 => 4,
        (e, c) if e >= 4 && c >= 3 => 3,
        (e, c) if e >= 3 && c >= 2 => 2,
        _ => 1,
    }
}

// ─── Leak Pattern Detector ────────────────────────────────────────────────────

fn build_leak_patterns() -> Vec<LeakPattern> {
    let raw: &[(&'static str, &str)] = &[
        ("AWS Access Key",       r"(?i)AKIA[0-9A-Z]{16}"),
        ("AWS Secret Key",       r"(?i)aws.{0,20}secret.{0,20}['\"][0-9a-zA-Z/+]{40}['\"]"),
        ("GitHub Token",         r"ghp_[0-9a-zA-Z]{36}"),
        ("GitHub OAuth",         r"gho_[0-9a-zA-Z]{36}"),
        ("GitHub Actions",       r"ghs_[0-9a-zA-Z]{36}"),
        ("Stripe Live Key",      r"sk_live_[0-9a-zA-Z]{24,}"),
        ("Stripe Test Key",      r"sk_test_[0-9a-zA-Z]{24,}"),
        ("Slack Token",          r"xox[baprs]-[0-9A-Za-z]{10,}"),
        ("Slack Webhook",        r"https://hooks\.slack\.com/services/[A-Za-z0-9/+]{40,}"),
        ("Twilio SID",           r"AC[0-9a-f]{32}"),
        ("Google API Key",       r"AIza[0-9A-Za-z\-_]{35}"),
        ("GCP Service Account",  r#""type"\s*:\s*"service_account""#),
        ("Private Key Header",   r"-----BEGIN (RSA |EC |OPENSSH )?PRIVATE KEY-----"),
        ("JWT Token",            r"eyJ[A-Za-z0-9_\-]{20,}\.[A-Za-z0-9_\-]{20,}\.[A-Za-z0-9_\-]{20,}"),
        ("Postgres URL",         r"postgresql://[^:]+:[^@]+@"),
        ("MySQL URL",            r"mysql://[^:]+:[^@]+@"),
        ("MongoDB URL",          r"mongodb(\+srv)?://[^:]+:[^@]+@"),
        ("SendGrid Key",         r"SG\.[a-zA-Z0-9_\-]{22}\.[a-zA-Z0-9_\-]{43}"),
        ("Mailgun Key",          r"key-[0-9a-f]{32}"),
        ("Square Token",         r"sq0atp-[0-9A-Za-z\-_]{22}"),
        ("PayPal Braintree",     r"access_token\$production\$[0-9a-z]{16}\$[0-9a-f]{32}"),
    ];

    raw.iter()
        .filter_map(|(name, pattern)| {
            Regex::new(pattern).ok().map(|re| LeakPattern { name, pattern: re })
        })
        .collect()
}

// ─── SSRF Checker ─────────────────────────────────────────────────────────────

pub struct SsrfChecker {
    blocked_patterns: Vec<Regex>,
}

impl SsrfChecker {
    pub fn new() -> Self {
        let patterns: Vec<&str> = vec![
            // RFC 1918 private ranges
            r"https?://(10|127|172\.(1[6-9]|2[0-9]|3[01])|192\.168)\.",
            // Metadata services
            r"https?://169\.254\.",                     // AWS/GCP/Azure IMDS
            r"https?://metadata\.google\.internal",     // GCE metadata
            r"https?://fd00:",                          // IPv6 ULA
            r"https?://\[::1\]",                        // IPv6 loopback
            r"https?://localhost",
            r"https?://0\.0\.0\.0",
            // Cloud provider internal addresses
            r"https?://100\.64\.",                      // CGNAT
        ];

        Self {
            blocked_patterns: patterns.iter()
                .filter_map(|p| Regex::new(p).ok())
                .collect(),
        }
    }

    pub fn check_url(&self, url: &str) -> Option<String> {
        for pat in &self.blocked_patterns {
            if pat.is_match(url) {
                return Some(format!(
                    "URL '{}' resolves to an internal/reserved address. Possible SSRF risk.",
                    url.chars().take(80).collect::<String>()
                ));
            }
        }
        None
    }
}

impl Default for SsrfChecker {
    fn default() -> Self { Self::new() }
}

// ─── Rotation Policy ──────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RotationPolicy {
    pub secret_type:         String,
    pub max_age_days:        u32,
    pub warn_before_days:    u32,   // warn this many days before expiry
}

impl RotationPolicy {
    pub fn default_policies() -> Vec<Self> {
        vec![
            Self { secret_type: "api_key".into(),     max_age_days: 90,  warn_before_days: 14 },
            Self { secret_type: "database_url".into(), max_age_days: 180, warn_before_days: 30 },
            Self { secret_type: "tls_cert".into(),    max_age_days: 365, warn_before_days: 30 },
            Self { secret_type: "ssh_key".into(),     max_age_days: 365, warn_before_days: 30 },
            Self { secret_type: "generic".into(),     max_age_days: 365, warn_before_days: 14 },
        ]
    }

    pub fn for_type(secret_type: &str) -> Option<Self> {
        Self::default_policies()
            .into_iter()
            .find(|p| p.secret_type == secret_type)
    }

    pub fn check_rotation_due(&self, created_at: i64, last_updated: i64) -> RotationStatus {
        let now = chrono::Utc::now().timestamp();
        let age_secs = now - last_updated;
        let max_age_secs = self.max_age_days as i64 * 86400;
        let warn_secs    = self.warn_before_days as i64 * 86400;

        if age_secs >= max_age_secs {
            RotationStatus::Overdue {
                overdue_by_days: ((age_secs - max_age_secs) / 86400) as u32,
            }
        } else if age_secs >= (max_age_secs - warn_secs) {
            RotationStatus::DueSoon {
                due_in_days: ((max_age_secs - age_secs) / 86400) as u32,
            }
        } else {
            RotationStatus::Ok {
                next_rotation_days: ((max_age_secs - age_secs) / 86400) as u32,
            }
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "status", rename_all = "snake_case")]
pub enum RotationStatus {
    Ok          { next_rotation_days: u32 },
    DueSoon     { due_in_days: u32 },
    Overdue     { overdue_by_days: u32 },
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_entropy() {
        assert!(shannon_entropy(b"aaaaaaa") < 1.0);
        assert!(shannon_entropy(b"abcdef123!@#XYZ") > 3.5);
    }

    #[test]
    fn test_leak_detection() {
        let scanner = SecretScanner::new();
        // Fake AWS key pattern
        let result = scanner.scan_value(b"AKIAIOSFODNN7EXAMPLE", "generic", "test");
        assert!(!result.warnings.is_empty());
    }

    #[test]
    fn test_ssrf_blocking() {
        let checker = SsrfChecker::new();
        assert!(checker.check_url("http://169.254.169.254/latest/meta-data").is_some());
        assert!(checker.check_url("http://192.168.1.1/admin").is_some());
        assert!(checker.check_url("https://api.example.com/webhook").is_none());
    }

    #[test]
    fn test_weak_value_flagged() {
        let scanner = SecretScanner::new();
        let result = scanner.scan_value(b"changeme", "generic", "test");
        assert!(!result.passed || !result.warnings.is_empty());
    }
}
