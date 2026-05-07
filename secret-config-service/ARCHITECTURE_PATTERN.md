# Refactor Pattern Alignment

This service was normalized to match the travel-service pattern.

## Layer layout

```text
src/main.rs            -> entrypoint only
src/app/           -> bootstrap/wiring
src/adapter/inbound/http/middleware -> transport middleware composition/import point
src/adapter/outbound -> outbound adapters/repositories/gateways
integration/            -> infra clients/servers, not business logic
pkg/                    -> service-specific engine adapters using lib v13 engine-core directly
```

## Package usage rule

- Middleware wrapper SDK is imported only in inbound middleware layer.
- Engine-core SDK is adapted only under `/pkg/*`.
- Business/service packages should not scatter direct shared-package imports.
- Runtime wiring stays in `src/app`.
