# Secret Config Service Refactor Pattern

This service is Rust-based, so it keeps its current Axum runtime. The same enterprise pattern is added as modules:

- `src/app` — bootstrap/wiring target
- `src/adapter/inbound` — API/event input adapters
- `src/adapter/outbound` — storage/provider output adapters
- `src/integration` — infra clients and runtime integration
- `src/pkg` — service-local engine adapters

Existing business logic is kept intact. Future extraction can move the setup code from `main.rs` into `src/app/bootstrap.rs` without changing behavior.
