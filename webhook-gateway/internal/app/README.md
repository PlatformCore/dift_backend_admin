# internal/app

Bootstrap/wiring layer extracted from main.go.

Responsibilities:
- load config
- create integration clients/servers
- construct repositories/adapters
- construct services/handlers
- start runtime and graceful shutdown

Business logic stays in service/usecase packages; infra clients stay in integration packages.
