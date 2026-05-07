module github.com/yourorg/storage-media-service

go 1.22

require (
	// AWS S3 + Cloudflare R2
	github.com/aws/aws-sdk-go-v2 v1.26.0
	github.com/aws/aws-sdk-go-v2/config v1.27.0
	github.com/aws/aws-sdk-go-v2/credentials v1.17.0
	github.com/aws/aws-sdk-go-v2/service/s3 v1.53.0
	github.com/aws/aws-sdk-go-v2/feature/s3/manager v1.16.0

	// Google Cloud Storage
	cloud.google.com/go/storage v1.39.1
	google.golang.org/api v0.172.0

	// Azure Blob Storage
	github.com/Azure/azure-sdk-for-go/sdk/azidentity v1.5.1
	github.com/Azure/azure-sdk-for-go/sdk/storage/azblob v1.3.1

	// Firebase / Firestore
	firebase.google.com/go/v4 v4.14.0
	cloud.google.com/go/firestore v1.15.0
	google.golang.org/grpc v1.63.0

	// Image processing
	github.com/disintegration/imaging v1.6.2
	github.com/chai2010/webp v1.1.1
	golang.org/x/image v0.15.0

	// HTTP + Router
	github.com/go-chi/chi/v5 v5.0.12

	// Auth
	github.com/golang-jwt/jwt/v5 v5.2.1

	// ID generation
	github.com/google/uuid v1.6.0

	// Observability
	github.com/prometheus/client_golang v1.19.0
	go.opentelemetry.io/otel v1.25.0
	go.opentelemetry.io/otel/trace v1.25.0
	go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp v1.25.0
	go.opentelemetry.io/otel/sdk v1.25.0

	// Queue
	github.com/redis/go-redis/v9 v9.5.1

	// Config
	github.com/spf13/viper v1.18.2

	// Logging
	github.com/rs/zerolog v1.32.0

	// Concurrency
	golang.org/x/sync v0.6.0
)

// Shared enterprise packages used by service-local pkg adapters.
require (
	github.com/PlatformCore/libpackage/middleware v0.0.0
	github.com/PlatformCore/libpackage/observability v0.0.0
	github.com/PlatformCore/libpackage/resilience v0.0.0
	github.com/PlatformCore/libpackage/core v0.0.0
	github.com/PlatformCore/libpackage/messaging v0.0.0
)
