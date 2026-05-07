// ============================================================================
// ratelimit/engine.rs — Sliding Window Rate Limiter
// Per-IP + Per-principal + Per-endpoint rate limiting
// Configurable burst, penalty box (auto-ban on sustained abuse)
// ============================================================================

use std::collections::HashMap;
use std::sync::Arc;
use std::time::{Duration, Instant};
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};
use thiserror::Error;

// ─── Errors ──────────────────────────────────────────────────────────────────

#[derive(Error, Debug, Clone)]
pub enum RateLimitError {
    #[error("Rate limit exceeded: {limit} requests per {window_secs}s. Retry-After: {retry_after_secs}s")]
    Exceeded {
        limit:            u32,
        window_secs:      u64,
        retry_after_secs: u64,
        remaining:        u32,
    },
    #[error("IP banned until {ban_expires_at}: {reason}")]
    Banned {
        ban_expires_at: i64,
        reason:         String,
    },
}

// ─── Rate Limit Policy ────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RateLimitPolicy {
    pub requests_per_window: u32,
    pub window_secs:         u64,
    pub burst_multiplier:    f32,  // allow short bursts up to N×limit
    pub penalty_threshold:   u32,  // violations before auto-ban
    pub ban_duration_secs:   u64,
}

impl RateLimitPolicy {
    pub fn strict() -> Self {
        Self {
            requests_per_window: 20,
            window_secs:         60,
            burst_multiplier:    1.5,
            penalty_threshold:   5,
            ban_duration_secs:   300,  // 5 min
        }
    }

    pub fn standard() -> Self {
        Self {
            requests_per_window: 100,
            window_secs:         60,
            burst_multiplier:    2.0,
            penalty_threshold:   10,
            ban_duration_secs:   120,
        }
    }

    pub fn generous() -> Self {
        Self {
            requests_per_window: 500,
            window_secs:         60,
            burst_multiplier:    3.0,
            penalty_threshold:   20,
            ban_duration_secs:   60,
        }
    }

    /// For auth endpoints (login, token) — very strict
    pub fn auth() -> Self {
        Self {
            requests_per_window: 5,
            window_secs:         60,
            burst_multiplier:    1.0,
            penalty_threshold:   3,
            ban_duration_secs:   600,  // 10 min ban on brute force
        }
    }
}

// ─── Sliding Window State ─────────────────────────────────────────────────────

#[derive(Debug)]
struct WindowState {
    timestamps:        Vec<Instant>,  // request timestamps in current window
    violations:        u32,           // number of rate limit violations
    ban_until:         Option<Instant>,
    ban_reason:        Option<String>,
    last_cleaned:      Instant,
}

impl WindowState {
    fn new() -> Self {
        Self {
            timestamps:   Vec::new(),
            violations:   0,
            ban_until:    None,
            ban_reason:   None,
            last_cleaned: Instant::now(),
        }
    }

    /// Evict timestamps outside the window
    fn evict_old(&mut self, window: Duration) {
        let cutoff = Instant::now() - window;
        self.timestamps.retain(|&ts| ts > cutoff);
        self.last_cleaned = Instant::now();
    }

    fn count_in_window(&self, window: Duration) -> u32 {
        let cutoff = Instant::now() - window;
        self.timestamps.iter().filter(|&&ts| ts > cutoff).count() as u32
    }
}

// ─── Rate Limiter ─────────────────────────────────────────────────────────────

#[derive(Clone, Debug)]
pub struct RateLimiter {
    // key = "ip:{addr}" or "principal:{id}" or "ip:{addr}:auth"
    states:          Arc<Mutex<HashMap<String, WindowState>>>,
    default_policy:  RateLimitPolicy,
    auth_policy:     RateLimitPolicy,
    cleanup_every:   Duration,
}

impl RateLimiter {
    pub fn new() -> Self {
        Self {
            states:         Arc::new(Mutex::new(HashMap::new())),
            default_policy: RateLimitPolicy::standard(),
            auth_policy:    RateLimitPolicy::auth(),
            cleanup_every:  Duration::from_secs(300),
        }
    }

    pub fn with_policies(default: RateLimitPolicy, auth: RateLimitPolicy) -> Self {
        Self {
            states:         Arc::new(Mutex::new(HashMap::new())),
            default_policy: default,
            auth_policy:    auth,
            cleanup_every:  Duration::from_secs(300),
        }
    }

    /// Check and record a request for the given key
    pub fn check(
        &self,
        key: &str,
        is_auth_endpoint: bool,
    ) -> Result<RateLimitInfo, RateLimitError> {
        let policy = if is_auth_endpoint { &self.auth_policy } else { &self.default_policy };
        let window = Duration::from_secs(policy.window_secs);
        let burst_limit = (policy.requests_per_window as f32 * policy.burst_multiplier) as u32;

        let mut states = self.states.lock();

        // Periodic global cleanup
        if states.len() > 10_000 {
            self.cleanup_locked(&mut states, window);
        }

        let state = states.entry(key.to_string()).or_insert_with(WindowState::new);

        // Check ban
        if let Some(ban_until) = state.ban_until {
            if Instant::now() < ban_until {
                let secs_remaining = ban_until.duration_since(Instant::now()).as_secs();
                return Err(RateLimitError::Banned {
                    ban_expires_at: chrono::Utc::now().timestamp() + secs_remaining as i64,
                    reason:         state.ban_reason.clone().unwrap_or_default(),
                });
            } else {
                // Ban expired
                state.ban_until   = None;
                state.ban_reason  = None;
                state.violations  = 0;
            }
        }

        // Evict old timestamps
        if state.last_cleaned.elapsed() > Duration::from_secs(10) {
            state.evict_old(window);
        }

        let count = state.count_in_window(window);

        // Hard limit check (burst)
        if count >= burst_limit {
            state.violations += 1;

            // Auto-ban on repeated violations
            if state.violations >= policy.penalty_threshold {
                let ban_dur = Duration::from_secs(policy.ban_duration_secs);
                state.ban_until  = Some(Instant::now() + ban_dur);
                state.ban_reason = Some(format!(
                    "sustained abuse: {} violations over {}s",
                    state.violations, policy.window_secs
                ));
                return Err(RateLimitError::Banned {
                    ban_expires_at: chrono::Utc::now().timestamp() + policy.ban_duration_secs as i64,
                    reason:         state.ban_reason.clone().unwrap(),
                });
            }

            let retry_after = policy.window_secs.saturating_sub(
                state.timestamps.first()
                    .map(|t| t.elapsed().as_secs())
                    .unwrap_or(0)
            );

            return Err(RateLimitError::Exceeded {
                limit:            policy.requests_per_window,
                window_secs:      policy.window_secs,
                retry_after_secs: retry_after.max(1),
                remaining:        0,
            });
        }

        // Record the request
        state.timestamps.push(Instant::now());
        let remaining = policy.requests_per_window.saturating_sub(count + 1);

        Ok(RateLimitInfo {
            remaining,
            limit:       policy.requests_per_window,
            reset_secs:  policy.window_secs,
            window_secs: policy.window_secs,
        })
    }

    /// Check both IP and principal limits
    pub fn check_request(
        &self,
        client_ip: &str,
        principal_id: Option<&str>,
        is_auth_endpoint: bool,
    ) -> Result<RateLimitInfo, RateLimitError> {
        // Check IP limit
        let ip_key = format!("ip:{}", client_ip);
        let info = self.check(&ip_key, is_auth_endpoint)?;

        // Also check principal limit (if authenticated)
        if let Some(pid) = principal_id {
            let p_key = format!("principal:{}", pid);
            return self.check(&p_key, false);
        }

        Ok(info)
    }

    pub fn ban_ip(&self, ip: &str, duration_secs: u64, reason: &str) {
        let mut states = self.states.lock();
        let state = states.entry(format!("ip:{}", ip)).or_insert_with(WindowState::new);
        state.ban_until  = Some(Instant::now() + Duration::from_secs(duration_secs));
        state.ban_reason = Some(reason.to_string());
    }

    pub fn unban_ip(&self, ip: &str) {
        let mut states = self.states.lock();
        if let Some(state) = states.get_mut(&format!("ip:{}", ip)) {
            state.ban_until  = None;
            state.ban_reason = None;
            state.violations = 0;
        }
    }

    pub fn get_stats(&self) -> RateLimiterStats {
        let states = self.states.lock();
        let now = Instant::now();
        let banned_count = states.values()
            .filter(|s| s.ban_until.map(|b| b > now).unwrap_or(false))
            .count();
        RateLimiterStats {
            tracked_keys: states.len(),
            banned_keys:  banned_count,
        }
    }

    fn cleanup_locked(&self, states: &mut HashMap<String, WindowState>, window: Duration) {
        let now = Instant::now();
        states.retain(|_, s| {
            // Keep if banned or recently active
            s.ban_until.map(|b| b > now).unwrap_or(false)
                || s.timestamps.iter().any(|&ts| now.duration_since(ts) < window * 2)
        });
    }
}

impl Default for RateLimiter {
    fn default() -> Self { Self::new() }
}

#[derive(Debug, Clone, Serialize)]
pub struct RateLimitInfo {
    pub remaining:   u32,
    pub limit:       u32,
    pub reset_secs:  u64,
    pub window_secs: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct RateLimiterStats {
    pub tracked_keys: usize,
    pub banned_keys:  usize,
}
