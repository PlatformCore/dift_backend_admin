// Package s3 implements the storage.Adapter interface for AWS S3.
package s3

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/yourorg/storage-media-service/internal/config"
	"github.com/yourorg/storage-media-service/internal/storage"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

type Adapter struct {
	client        *s3.Client
	presignClient *s3.PresignClient
	cfg           config.StorageConfig
}

func New(cfg config.StorageConfig) (*Adapter, error) {
	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			cfg.AccessKeyID, cfg.SecretAccessKey, cfg.SessionToken,
		)),
		awsconfig.WithRegion(cfg.Region),
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return nil, fmt.Errorf("s3: load aws config: %w", err)
	}

	s3Opts := []func(*s3.Options){}
	if cfg.UsePathStyle {
		s3Opts = append(s3Opts, func(o *s3.Options) { o.UsePathStyle = true })
	}
	if cfg.Endpoint != "" {
		s3Opts = append(s3Opts, func(o *s3.Options) {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
		})
	}

	client := s3.NewFromConfig(awsCfg, s3Opts...)
	return &Adapter{
		client:        client,
		presignClient: s3.NewPresignClient(client),
		cfg:           cfg,
	}, nil
}

func (a *Adapter) Provider() storage.Provider { return storage.ProviderS3 }

func (a *Adapter) PublicURL(key string) string {
	if a.cfg.PublicBaseURL != "" {
		return fmt.Sprintf("%s/%s", a.cfg.PublicBaseURL, key)
	}
	return fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", a.cfg.Bucket, a.cfg.Region, key)
}

func (a *Adapter) Ping(ctx context.Context) error {
	_, err := a.client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: aws.String(a.cfg.Bucket),
	})
	return err
}

func (a *Adapter) Close() error { return nil }

// ── PutObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) PutObject(ctx context.Context, req storage.PutObjectRequest) (*storage.PutObjectResult, error) {
	input := &s3.PutObjectInput{
		Bucket:        aws.String(a.cfg.Bucket),
		Key:           aws.String(req.Key),
		Body:          req.Body,
		ContentType:   aws.String(req.ContentType),
		ContentLength: aws.Int64(req.ContentLength),
	}
	if req.CacheControl != "" {
		input.CacheControl = aws.String(req.CacheControl)
	}
	if len(req.Metadata) > 0 {
		input.Metadata = req.Metadata
	}
	if req.ACL != "" {
		input.ACL = types.ObjectCannedACL(req.ACL)
	}
	if req.Encryption != "" {
		input.ServerSideEncryption = types.ServerSideEncryption(req.Encryption)
	}
	if req.Checksum != "" {
		input.ChecksumSHA256 = aws.String(req.Checksum)
	}

	out, err := a.client.PutObject(ctx, input)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: put object")
	}

	return &storage.PutObjectResult{
		Key:      req.Key,
		ETag:     aws.ToString(out.ETag),
		Location: a.PublicURL(req.Key),
	}, nil
}

// ── GetObject ─────────────────────────────────────────────────────────────────

func (a *Adapter) GetObject(ctx context.Context, key string) (*storage.GetObjectResult, error) {
	out, err := a.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeNotFound, "s3: get object")
	}
	return &storage.GetObjectResult{
		Body:          out.Body,
		ContentType:   aws.ToString(out.ContentType),
		ContentLength: aws.ToInt64(out.ContentLength),
		ETag:          aws.ToString(out.ETag),
		Metadata:      out.Metadata,
		LastModified:  aws.ToTime(out.LastModified),
	}, nil
}

// ── DeleteObject ──────────────────────────────────────────────────────────────

func (a *Adapter) DeleteObject(ctx context.Context, key string) error {
	_, err := a.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: delete object")
	}
	return nil
}

// ── DeleteObjects (batch) ─────────────────────────────────────────────────────

func (a *Adapter) DeleteObjects(ctx context.Context, keys []string) error {
	const batchSize = 1000
	for i := 0; i < len(keys); i += batchSize {
		end := i + batchSize
		if end > len(keys) {
			end = len(keys)
		}
		objs := make([]types.ObjectIdentifier, len(keys[i:end]))
		for j, k := range keys[i:end] {
			objs[j] = types.ObjectIdentifier{Key: aws.String(k)}
		}
		out, err := a.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(a.cfg.Bucket),
			Delete: &types.Delete{Objects: objs, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: batch delete")
		}
		if len(out.Errors) > 0 {
			return fmt.Errorf("s3: partial delete failure: %d errors", len(out.Errors))
		}
	}
	return nil
}

// ── HeadObject ────────────────────────────────────────────────────────────────

func (a *Adapter) HeadObject(ctx context.Context, key string) (*storage.ObjectMeta, error) {
	out, err := a.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeNotFound, "s3: head object")
	}
	return &storage.ObjectMeta{
		Key:           key,
		ContentType:   aws.ToString(out.ContentType),
		ContentLength: aws.ToInt64(out.ContentLength),
		ETag:          aws.ToString(out.ETag),
		Metadata:      out.Metadata,
		LastModified:  aws.ToTime(out.LastModified),
		StorageClass:  string(out.StorageClass),
	}, nil
}

// ── Exists ────────────────────────────────────────────────────────────────────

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

// ── CopyObject ────────────────────────────────────────────────────────────────

func (a *Adapter) CopyObject(ctx context.Context, srcKey, destKey string) error {
	_, err := a.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(a.cfg.Bucket),
		CopySource: aws.String(fmt.Sprintf("%s/%s", a.cfg.Bucket, srcKey)),
		Key:        aws.String(destKey),
	})
	return err
}

// ── ListObjects ───────────────────────────────────────────────────────────────

func (a *Adapter) ListObjects(ctx context.Context, req storage.ListRequest) (*storage.ListResult, error) {
	maxKeys := req.MaxKeys
	if maxKeys == 0 {
		maxKeys = 1000
	}
	input := &s3.ListObjectsV2Input{
		Bucket:  aws.String(a.cfg.Bucket),
		MaxKeys: aws.Int32(maxKeys),
	}
	if req.Prefix != "" {
		input.Prefix = aws.String(req.Prefix)
	}
	if req.Delimiter != "" {
		input.Delimiter = aws.String(req.Delimiter)
	}
	if req.ContinuationToken != "" {
		input.ContinuationToken = aws.String(req.ContinuationToken)
	}

	out, err := a.client.ListObjectsV2(ctx, input)
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: list objects")
	}

	result := &storage.ListResult{
		IsTruncated: aws.ToBool(out.IsTruncated),
	}
	if out.NextContinuationToken != nil {
		result.NextContinuationToken = *out.NextContinuationToken
	}
	for _, obj := range out.Contents {
		result.Objects = append(result.Objects, storage.ObjectMeta{
			Key:           aws.ToString(obj.Key),
			ContentLength: aws.ToInt64(obj.Size),
			ETag:          aws.ToString(obj.ETag),
			LastModified:  aws.ToTime(obj.LastModified),
			StorageClass:  string(obj.StorageClass),
		})
	}
	for _, cp := range out.CommonPrefixes {
		result.CommonPrefixes = append(result.CommonPrefixes, aws.ToString(cp.Prefix))
	}
	return result, nil
}

// ── Presign GET ───────────────────────────────────────────────────────────────

func (a *Adapter) PresignGetURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	req, err := a.presignClient.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: presign get")
	}
	return req.URL, nil
}

// ── Presign PUT ───────────────────────────────────────────────────────────────

func (a *Adapter) PresignPutURL(ctx context.Context, key, contentType string, contentLength int64, expiry time.Duration) (string, error) {
	req, err := a.presignClient.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(a.cfg.Bucket),
		Key:           aws.String(key),
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(contentLength),
	}, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: presign put")
	}
	return req.URL, nil
}

// ── Presign DELETE ────────────────────────────────────────────────────────────

func (a *Adapter) PresignDeleteURL(ctx context.Context, key string, expiry time.Duration) (string, error) {
	req, err := a.presignClient.PresignDeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(a.cfg.Bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: presign delete")
	}
	return req.URL, nil
}

// ── Multipart ─────────────────────────────────────────────────────────────────

func (a *Adapter) CreateMultipartUpload(ctx context.Context, req storage.CreateMultipartRequest) (*storage.MultipartUpload, error) {
	out, err := a.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket:      aws.String(a.cfg.Bucket),
		Key:         aws.String(req.Key),
		ContentType: aws.String(req.ContentType),
		Metadata:    req.Metadata,
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: create multipart")
	}
	return &storage.MultipartUpload{UploadID: aws.ToString(out.UploadId), Key: req.Key}, nil
}

func (a *Adapter) UploadPart(ctx context.Context, req storage.UploadPartRequest) (*storage.UploadPartResult, error) {
	out, err := a.client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket:        aws.String(a.cfg.Bucket),
		Key:           aws.String(req.Key),
		UploadId:      aws.String(req.UploadID),
		PartNumber:    aws.Int32(req.PartNumber),
		Body:          req.Body,
		ContentLength: aws.Int64(req.SizeBytes),
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, fmt.Sprintf("s3: upload part %d", req.PartNumber))
	}
	return &storage.UploadPartResult{PartNumber: req.PartNumber, ETag: aws.ToString(out.ETag)}, nil
}

func (a *Adapter) CompleteMultipartUpload(ctx context.Context, req storage.CompleteMultipartRequest) (*storage.PutObjectResult, error) {
	parts := make([]types.CompletedPart, len(req.Parts))
	for i, p := range req.Parts {
		parts[i] = types.CompletedPart{PartNumber: aws.Int32(p.PartNumber), ETag: aws.String(p.ETag)}
	}
	out, err := a.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:          aws.String(a.cfg.Bucket),
		Key:             aws.String(req.Key),
		UploadId:        aws.String(req.UploadID),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, pkgerrors.CodeStorageError, "s3: complete multipart")
	}
	return &storage.PutObjectResult{
		Key:      req.Key,
		ETag:     aws.ToString(out.ETag),
		Location: aws.ToString(out.Location),
	}, nil
}

func (a *Adapter) AbortMultipartUpload(ctx context.Context, uploadID, key string) error {
	_, err := a.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket:   aws.String(a.cfg.Bucket),
		Key:      aws.String(key),
		UploadId: aws.String(uploadID),
	})
	return err
}
