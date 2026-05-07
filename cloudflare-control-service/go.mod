module github.com/org/cloudflare-control-service

go 1.22

require (
	github.com/cloudflare/cloudflare-go v0.97.0
	github.com/gin-gonic/gin v1.10.0
	github.com/golang-jwt/jwt/v5 v5.2.1
	github.com/google/uuid v1.6.0
	github.com/redis/go-redis/v9 v9.5.3
	github.com/rs/zerolog v1.33.0
	github.com/spf13/viper v1.19.0
	github.com/swaggo/gin-swagger v1.6.0
	github.com/swaggo/swag v1.16.3
	go.uber.org/ratelimit v0.3.1
	golang.org/x/sync v0.7.0
	gorm.io/driver/postgres v1.5.9
	gorm.io/gorm v1.25.10
)

// Shared enterprise packages used by service-local pkg adapters.
require (
	github.com/PlatformCore/libpackage/middleware v0.0.0
	github.com/PlatformCore/libpackage/observability v0.0.0
	github.com/PlatformCore/libpackage/resilience v0.0.0
	github.com/PlatformCore/libpackage/core v0.0.0
	github.com/PlatformCore/libpackage/messaging v0.0.0
)
