package s3

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/yourorg/storage-media-service/internal/config"
)

// NewWithClient creates an Adapter using an already-constructed S3 client.
// Used by the R2 adapter to share logic while customising the client endpoint.
func NewWithClient(client *s3.Client, cfg config.StorageConfig) (*Adapter, error) {
	if cfg.Bucket == "" {
		return nil, fmt.Errorf("s3: bucket is required")
	}
	return &Adapter{
		client:        client,
		presignClient: s3.NewPresignClient(client),
		cfg:           cfg,
	}, nil
}

// Ping checks bucket accessibility.
func (a *Adapter) PingBucket(ctx context.Context) error {
	_, err := a.client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: &a.cfg.Bucket,
	})
	return err
}
