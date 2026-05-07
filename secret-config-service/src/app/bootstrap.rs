//! Service bootstrap placeholder for future extraction from main.rs.

#[derive(Clone, Debug)]
pub struct BootstrapPlan {
    pub service: &'static str,
    pub layers: &'static [&'static str],
}

pub fn plan() -> BootstrapPlan {
    BootstrapPlan {
        service: "secret-config-service",
        layers: &[
            "adapter/inbound",
            "adapter/outbound",
            "integration",
            "pkg/engine",
            "api",
            "auth",
            "crypto",
            "storage",
        ],
    }
}
