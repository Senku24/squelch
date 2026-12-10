// Package objstore writes transmission audio to S3-compatible storage.
package objstore

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"sync"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Store puts objects and returns their URI (s3://bucket/key).
type Store interface {
	Put(ctx context.Context, key string, data []byte, contentType string) (string, error)
	Ping(ctx context.Context) error
}

// S3 is an S3-compatible store.
type S3 struct {
	c      *minio.Client
	bucket string
}

// NewS3 connects to endpoint (http(s)://host:port).
func NewS3(endpoint, accessKey, secretKey, bucket, region string) (*S3, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("objstore: bad S3_ENDPOINT %q", endpoint)
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds: credentials.NewStaticV4(accessKey, secretKey, ""), Secure: u.Scheme == "https", Region: region,
	})
	if err != nil {
		return nil, err
	}
	return &S3{c: c, bucket: bucket}, nil
}

// Put uploads data under key.
func (s *S3) Put(ctx context.Context, key string, data []byte, contentType string) (string, error) {
	_, err := s.c.PutObject(ctx, s.bucket, key, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{
		ContentType: contentType, CacheControl: "private, max-age=31536000, immutable",
	})
	if err != nil {
		return "", err
	}
	return "s3://" + s.bucket + "/" + key, nil
}

// Ping checks the bucket exists.
func (s *S3) Ping(ctx context.Context) error {
	ok, err := s.c.BucketExists(ctx, s.bucket)
	if err == nil && !ok {
		err = fmt.Errorf("objstore: bucket %s does not exist", s.bucket)
	}
	return err
}

// Get downloads an object (tests and tools).
func (s *S3) Get(ctx context.Context, key string) ([]byte, error) {
	o, err := s.c.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer o.Close()
	var b bytes.Buffer
	_, err = b.ReadFrom(o)
	return b.Bytes(), err
}

// Mem is an in-memory store for tests.
type Mem struct {
	mu      sync.Mutex
	Objects map[string][]byte
	Fail    func(key string) error // optional fault injection
}

// NewMem returns an empty Mem.
func NewMem() *Mem { return &Mem{Objects: map[string][]byte{}} }

func (m *Mem) Put(_ context.Context, key string, data []byte, _ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		if err := m.Fail(key); err != nil {
			return "", err
		}
	}
	m.Objects[key] = append([]byte(nil), data...)
	return "s3://mem/" + key, nil
}

func (m *Mem) Ping(context.Context) error { return nil }

// Object returns a stored object.
func (m *Mem) Object(key string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.Objects[key]
	return b, ok
}
