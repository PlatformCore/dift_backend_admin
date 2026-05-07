//! Bootstrap/wiring layer for Secret Config Service.
//!
//! This module documents the enterprise pattern used across the Go services:
//! app/bootstrap wires config, integration, adapters, engines and handlers.
//! The current Rust runtime remains in `main.rs` for compatibility, but new
//! wiring should be moved here incrementally.

pub mod bootstrap;
