// Package storage reads masters and writes renditions over the S3 API.
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// CacheControl is set on every delivery file: a key is never rewritten once released (ADR 0006).
const CacheControl = "public, max-age=31536000, immutable"

// Object is what a HEAD reports.
type Object struct {
	Bytes        int64
	ContentType  string
	CacheControl string
}

// Store is the part of object storage the workers use.
type Store interface {
	// Download writes the object to path and returns its size and SHA-256.
	Download(ctx context.Context, key, path string) (int64, string, error)
	// Upload writes the file at path as a delivery object and returns its size and SHA-256.
	Upload(ctx context.Context, key, path, contentType string) (int64, string, error)
	Head(ctx context.Context, key string) (Object, error)
}

// S3 implements Store.
type S3 struct {
	Client *s3.Client
	Bucket string
}

// NewS3 reads RELAY_S3_* through getenv, the same variables relay-api uses.
func NewS3(ctx context.Context, getenv func(string) string) (*S3, error) {
	endpoint, id, secret := getenv("RELAY_S3_ENDPOINT"), getenv("RELAY_S3_ACCESS_KEY_ID"), getenv("RELAY_S3_SECRET_ACCESS_KEY")
	region, bucket := getenv("RELAY_S3_REGION"), getenv("RELAY_S3_BUCKET")
	if region == "" {
		region = "us-east-1"
	}
	if bucket == "" {
		bucket = "relay-media"
	}
	if id == "" || secret == "" {
		return nil, errors.New("RELAY_S3_ACCESS_KEY_ID and RELAY_S3_SECRET_ACCESS_KEY are required")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(id, secret, "")))
	if err != nil {
		return nil, fmt.Errorf("s3 config: %w", err)
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
		o.UsePathStyle = getenv("RELAY_S3_PATH_STYLE") != "false"
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &S3{Client: client, Bucket: bucket}, nil
}

// Download implements Store.
func (s *S3) Download(ctx context.Context, key, path string) (int64, string, error) {
	out, err := s.Client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.Bucket, Key: &key})
	if err != nil {
		return 0, "", fmt.Errorf("get %s: %w", key, err)
	}
	defer func() { _ = out.Body.Close() }()
	f, err := os.Create(path) //nolint:gosec // scratch path chosen by the CLI
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), out.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, "", fmt.Errorf("get %s: %w", key, err)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// Upload implements Store.
func (s *S3) Upload(ctx context.Context, key, path, contentType string) (int64, string, error) {
	f, err := os.Open(path) //nolint:gosec // scratch path chosen by the CLI
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	if _, err := s.Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &s.Bucket, Key: &key, Body: f, ContentLength: &n,
		ContentType: &contentType, CacheControl: aws.String(CacheControl),
	}); err != nil {
		return 0, "", fmt.Errorf("put %s: %w", key, err)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// Head implements Store.
func (s *S3) Head(ctx context.Context, key string) (Object, error) {
	out, err := s.Client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.Bucket, Key: &key})
	if err != nil {
		return Object{}, fmt.Errorf("head %s: %w", key, err)
	}
	return Object{Bytes: aws.ToInt64(out.ContentLength), ContentType: aws.ToString(out.ContentType), CacheControl: aws.ToString(out.CacheControl)}, nil
}
