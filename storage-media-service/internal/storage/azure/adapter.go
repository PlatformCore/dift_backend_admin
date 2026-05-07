// Package azure implements storage.Adapter for Azure Blob Storage.
package azure

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"

	"github.com/yourorg/storage-media-service/internal/config"
	stor "github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

type Adapter struct {
	client        *azblob.Client
	containerName string
	cfg           config.StorageConfig
}

func New(cfg config.StorageConfig) (*Adapter, error) {
	var client *azblob.Client
	var err error

	serviceURL := fmt.Sprintf("https://%s.blob.core.windows.net", cfg.AzureAccountName)

	switch {
	case cfg.AzureConnectionString != "":
		client, err = azblob.NewClientFromConnectionString(cfg.AzureConnectionString, nil)

	case cfg.AccessKeyID != "" && cfg.AzureAccountName != "":
		// Shared key credential (AccessKeyID = account name, SecretAccessKey = account key)
		sharedKey, keyErr := azblob.NewSharedKeyCredential(cfg.AzureAccountName, cfg.SecretAccessKey)
		if keyErr != nil {
			return nil, fmt.Errorf("azure: shared key: %w", keyErr)
		}
		client, err = azblob.NewClientWithSharedKeyCredential(serviceURL, sharedKey, nil)

	default:
		// DefaultAzureCredential (Managed Identity, env vars, etc.)
		cred, credErr := azidentity.NewDefaultAzureCredential(nil)
		if credErr != nil {
			return nil, fmt.Errorf("azure: default credential: %w", credErr)
		}
		client, err = azblob.NewClient(serviceURL, cred, nil)
	}

	if err != nil {
		return nil, fmt.Errorf("azure: new client: %w", err)
	}

	return &Adapter{
		client:        client,
		containerName: cfg.Bucket, // "bucket" = container in Azure
		cfg:           cfg,
	}, nil
}

func (a *Adapter) Provider() stor.Provider { return stor.ProviderAzure }

func (a *Adapter) PublicURL(key string) string {
	if a.cfg.PublicBaseURL != "" {
		return fmt.Sprintf("%s/%s", a.cfg.PublicBaseURL, key)
	}
	return fmt.Sprintf("https://%s.blob.core.windows.net/%s/%s",
		a.cfg.AzureAccountName, a.containerName, key)
}

func (a *Adapter) Ping(ctx context.Context) error {
	pager := a.client.NewListBlobsFlatPager(a.containerName, &azblob.ListBlobsFlatOptions{MaxResults: ptr[int32](1)})
	_, err := pager.NextPage(ctx)
	return err
}

func (a *Adapter) Close() error { return nil }

// ── PutObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) PutObject(ctx context.Context, req stor.PutObjectRequest) (*stor.PutObjectResult, error) {
	opts := &azblob.UploadStreamOptions{
		Metadata: stringMapToAzure(req.Metadata),
	}
	if req.ContentType != "" {
		opts.HTTPHeaders = &azblob.HTTPHeaders{BlobContentType: &req.ContentType}
	}
	if req.CacheControl != "" {
		if opts.HTTPHeaders == nil {
			opts.HTTPHeaders = &azblob.HTTPHeaders{}
		}
		opts.HTTPHeaders.BlobCacheControl = &req.CacheControl
	}

	resp, err := a.client.UploadStream(ctx, a.containerName, req.Key, req.Body, opts)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "azure: put object")
	}

	etag := ""
	if resp.ETag != nil {
		etag = string(*resp.ETag)
	}

	return &stor.PutObjectResult{
		Key:      req.Key,
		ETag:     etag,
		Location: a.PublicURL(req.Key),
	}, nil
}

// ── GetObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) GetObject(ctx context.Context, key string) (*stor.GetObjectResult, error) {
	resp, err := a.client.DownloadStream(ctx, a.containerName, key, nil)
	if err != nil {
		if bloberror.HasCode(err, bloberror.BlobNotFound) {
			return nil, pkgerrors.Wrap(err, pkgerrors.CodeNotFound, "azure: blob not found")
		}
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "azure: get object")
	}

	var contentLength int64
	if resp.ContentLength != nil {
		contentLength = *resp.ContentLength
	}
	var contentType string
	if resp.ContentType != nil {
		contentType = *resp.ContentType
	}

	return &stor.GetObjectResult{
		Body:          resp.Body,
		ContentType:   contentType,
		ContentLength: contentLength,
	}, nil
}

// ── DeleteObject ──────────────────────────────────────────────────────────────

func (a *Adapter) DeleteObject(ctx context.Context, key string) error {
	_, err := a.client.DeleteBlob(ctx, a.containerName, key, nil)
	if err != nil {
		if bloberror.HasCode(err, bloberror.BlobNotFound) {
			return nil // idempotent
		}
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "azure: delete blob")
	}
	return nil
}

func (a *Adapter) DeleteObjects(ctx context.Context, keys []string) error {
	errCh := make(chan error, len(keys))
	sem := make(chan struct{}, 16)
	for _, key := range keys {
		key := key
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			if err := a.DeleteObject(ctx, key); err != nil {
				errCh <- err
			}
		}()
	}
	for i := 0; i < cap(sem); i++ {
		sem <- struct{}{}
	}
	close(errCh)
	for err := range errCh {
		if err != nil {
			return err
		}
	}
	return nil
}

// ── HeadObject ────────────────────────────────────────────────────────────────

func (a *Adapter) HeadObject(ctx context.Context, key string) (*stor.ObjectMeta, error) {
	resp, err := a.client.ServiceClient().NewContainerClient(a.containerName).
		NewBlobClient(key).GetProperties(ctx, nil)
	if err != nil {
		if bloberror.HasCode(err, bloberror.BlobNotFound) {
			return nil, pkgerrors.New(pkgerrors.CodeNotFound, "azure: blob not found")
		}
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "azure: head blob")
	}

	meta := &stor.ObjectMeta{Key: key}
	if resp.ContentType != nil {
		meta.ContentType = *resp.ContentType
	}
	if resp.ContentLength != nil {
		meta.ContentLength = *resp.ContentLength
	}
	if resp.ETag != nil {
		meta.ETag = string(*resp.ETag)
	}
	if resp.LastModified != nil {
		meta.LastModified = *resp.LastModified
	}
	meta.Metadata = azureMapToString(resp.Metadata)
	return meta, nil
}

func (a *Adapter) Exists(ctx context.Context, key string) (bool, error) {
	_, err := a.HeadObject(ctx, key)
	if err != nil {
		if pkgerrors.IsCode(err, pkgerrors.CodeNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (a *Adapter) CopyObject(ctx context.Context, srcKey, destKey string) error {
	srcURL := a.PublicURL(srcKey)
	_, err := a.client.ServiceClient().NewContainerClient(a.containerName).
		NewBlobClient(destKey).StartCopyFromURL(ctx, srcURL, nil)
	return err
}

// ── ListObjects ───────────────────────────────────────────────────────────────

func (a *Adapter) ListObjects(ctx context.Context, req stor.ListRequest) (*stor.ListResult, error) {
	maxResults := req.MaxKeys
	if maxResults == 0 {
		maxResults = 1000
	}

	opts := &azblob.ListBlobsFlatOptions{
		MaxResults: ptr(maxResults),
	}
	if req.Prefix != "" {
		opts.Prefix = &req.Prefix
	}
	if req.ContinuationToken != "" {
		opts.Marker = &req.ContinuationToken
	}

	pager := a.client.NewListBlobsFlatPager(a.containerName, opts)
	result := &stor.ListResult{}

	if pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "azure: list blobs")
		}
		for _, item := range page.Segment.BlobItems {
			meta := stor.ObjectMeta{Key: *item.Name}
			if item.Properties != nil {
				if item.Properties.ContentType != nil {
					meta.ContentType = *item.Properties.ContentType
				}
				if item.Properties.ContentLength != nil {
					meta.ContentLength = *item.Properties.ContentLength
				}
				if item.Properties.Etag != nil {
					meta.ETag = string(*item.Properties.Etag)
				}
				if item.Properties.LastModified != nil {
					meta.LastModified = *item.Properties.LastModified
				}
			}
			result.Objects = append(result.Objects, meta)
		}
		if pager.More() {
			result.IsTruncated = true
			if page.NextMarker != nil {
				result.NextContinuationToken = *page.NextMarker
			}
		}
	}
	return result, nil
}

// ── Presigned URLs ────────────────────────────────────────────────────────────

func (a *Adapter) PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return a.generateSAS(key, sas.BlobPermissions{Read: true}, expiry)
}

func (a *Adapter) PresignPutURL(ctx context.Context, key, _ string, _ int64, expiry time.Duration) (string, error) {
	return a.generateSAS(key, sas.BlobPermissions{Write: true, Create: true}, expiry)
}

func (a *Adapter) PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return a.generateSAS(key, sas.BlobPermissions{Delete: true}, expiry)
}

func (a *Adapter) generateSAS(key string, perms sas.BlobPermissions, expiry time.Duration) (string, error) {
	// SAS token generation requires shared key credential
	// In production: obtain from the blob client's credential
	blobClient := a.client.ServiceClient().
		NewContainerClient(a.containerName).
		NewBlobClient(key)

	sasURL, err := blobClient.GetSASURL(perms, time.Now().Add(expiry), nil)
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "azure: generate SAS")
	}
	return sasURL, nil
}

// ── Multipart (Azure uses block blobs with block list) ────────────────────────

func (a *Adapter) CreateMultipartUpload(ctx context.Context, req stor.CreateMultipartRequest) (*stor.MultipartUpload, error) {
	// Azure block blob upload: each part = stageBlock, complete = commitBlockList
	return &stor.MultipartUpload{UploadID: req.Key + ":blockblob", Key: req.Key}, nil
}

func (a *Adapter) UploadPart(ctx context.Context, req stor.UploadPartRequest) (*stor.UploadPartResult, error) {
	blockID := fmt.Sprintf("%05d", req.PartNumber) // must be base64-encoded in production
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	_, err = a.client.ServiceClient().NewContainerClient(a.containerName).
		NewBlockBlobClient(req.Key).
		StageBlock(ctx, blockID, strings.NewReader(string(data)), nil)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "azure: stage block")
	}
	return &stor.UploadPartResult{PartNumber: req.PartNumber, ETag: blockID}, nil
}

func (a *Adapter) CompleteMultipartUpload(ctx context.Context, req stor.CompleteMultipartRequest) (*stor.PutObjectResult, error) {
	blockIDs := make([]string, len(req.Parts))
	for i, p := range req.Parts {
		blockIDs[i] = p.ETag // block ID stored in ETag
	}
	_, err := a.client.ServiceClient().NewContainerClient(a.containerName).
		NewBlockBlobClient(req.Key).CommitBlockList(ctx, blockIDs, nil)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "azure: commit block list")
	}
	return &stor.PutObjectResult{Key: req.Key, Location: a.PublicURL(req.Key)}, nil
}

func (a *Adapter) AbortMultipartUpload(ctx context.Context, uploadID, key string) error {
	return a.DeleteObject(ctx, key)
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func stringMapToAzure(m map[string]string) map[string]*string {
	if m == nil {
		return nil
	}
	out := make(map[string]*string, len(m))
	for k, v := range m {
		v := v
		out[k] = &v
	}
	return out
}

func azureMapToString(m map[string]*string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}

func ptr[T any](v T) *T { return &v }
