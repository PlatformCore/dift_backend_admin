# App bootstrap / wiring

`cmd/server/main.go` is intentionally thin. Runtime construction lives here:

- infra clients: `internal/integration/*`
- inbound adapters: `internal/adapter/inbound/*`
- outbound adapters: `internal/adapter/outbound/*`
- application/domain logic: `internal/application`, `internal/domain`, `internal/service_logic`
- shared direct engine helpers: `pkg/*`

This keeps the same behavior as the original service while making protocol swaps and middleware/engine adoption explicit.
