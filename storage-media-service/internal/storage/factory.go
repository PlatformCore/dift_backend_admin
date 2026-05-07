package storage

import (
	"fmt"

	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/storage/azure"
	"github.com/yourorg/storage-media-service/internal/storage/firebase"
	"github.com/yourorg/storage-media-service/internal/storage/gcs"
	"github.com/yourorg/storage-media-service/internal/storage/local"
	"github.com/yourorg/storage-media-service/internal/storage/memory"
	"github.com/yourorg/storage-media-service/internal/storage/r2"
	"github.com/yourorg/storage-media-service/internal/storage/s3"
)

// NewAdapter creates a storage adapter for the configured provider.
// All providers implement the same Adapter interface.
func NewAdapter(cfg config.StorageConfig) (Adapter, error) {
	switch Provider(cfg.Provider) {
	case ProviderS3:
		return s3.New(cfg)
	case ProviderR2:
		return r2.New(cfg)
	case ProviderGCS:
		return gcs.New(cfg)
	case ProviderAzure:
		return azure.New(cfg)
	case ProviderFirebase:
		return firebase.New(cfg)
	case ProviderLocal:
		return local.New(cfg)
	case ProviderMemory:
		return memory.New(), nil
	default:
		return nil, fmt.Errorf("unknown storage provider %q — valid: s3, r2, gcs, azure, firebase, local, memory", cfg.Provider)
	}
}
