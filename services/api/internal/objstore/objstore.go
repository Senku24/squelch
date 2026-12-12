// Package objstore is the API's internal S3 client (S3_ENDPOINT): the clip worker reads
// transmission audio and writes clips, the retention cron deletes expired and orphan objects,
// and lesson manifests are read from here. Presigned client URLs use a separate presign-only
// client for S3_PUBLIC_ENDPOINT (internal/app).
package objstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Store is an S3-compatible bucket.
type Store struct {
	c      *minio.Client
	bucket string
}

// New connects to endpoint (http(s)://host:port). No network call is made.
func New(endpoint, accessKey, secretKey, bucket, region string) (*Store, error) {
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
	return &Store{c: c, bucket: bucket}, nil
}

// Bucket is the bucket name.
func (s *Store) Bucket() string { return s.bucket }

// URI is s3://bucket/key.
func (s *Store) URI(key string) string { return "s3://" + s.bucket + "/" + key }

// ErrForeign means a URI names another bucket or is not an s3:// URI.
var ErrForeign = errors.New("objstore: not an object of this bucket")

// Key returns the key of s3://bucket/key for this bucket.
func (s *Store) Key(uri string) (string, error) {
	return KeyOf(uri, s.bucket)
}

// KeyOf parses s3://bucket/key and checks the bucket.
func KeyOf(uri, bucket string) (string, error) {
	rest, ok := strings.CutPrefix(uri, "s3://")
	if !ok {
		return "", ErrForeign
	}
	b, key, ok := strings.Cut(rest, "/")
	if !ok || b != bucket || key == "" {
		return "", ErrForeign
	}
	return key, nil
}

// ErrNotFound means the object does not exist.
var ErrNotFound = errors.New("objstore: object not found")

func notFound(err error) bool {
	var e minio.ErrorResponse
	return errors.As(err, &e) && (e.Code == "NoSuchKey" || e.StatusCode == 404)
}

// Get opens an object for reading. ErrNotFound when it is missing.
func (s *Store) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	o, err := s.c.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	if _, err := o.Stat(); err != nil {
		_ = o.Close()
		if notFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return o, nil
}

// GetFile downloads an object to path.
func (s *Store) GetFile(ctx context.Context, key, path string) error {
	err := s.c.FGetObject(ctx, s.bucket, key, path, minio.GetObjectOptions{})
	if notFound(err) {
		return ErrNotFound
	}
	return err
}

// PutFile uploads a local file and returns its URI.
func (s *Store) PutFile(ctx context.Context, key, path, contentType string) (string, error) {
	_, err := s.c.FPutObject(ctx, s.bucket, key, path, minio.PutObjectOptions{
		ContentType: contentType, CacheControl: "private, max-age=31536000, immutable",
	})
	if err != nil {
		return "", err
	}
	return s.URI(key), nil
}

// Remove deletes keys (missing keys are not an error) and returns how many it deleted.
func (s *Store) Remove(ctx context.Context, keys []string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	ch := make(chan minio.ObjectInfo, len(keys))
	for _, k := range keys {
		ch <- minio.ObjectInfo{Key: k}
	}
	close(ch)
	var errs []error
	for e := range s.c.RemoveObjects(ctx, s.bucket, ch, minio.RemoveObjectsOptions{}) {
		if e.Err != nil && !notFound(e.Err) {
			errs = append(errs, fmt.Errorf("%s: %w", e.ObjectName, e.Err))
		}
	}
	return len(keys) - len(errs), errors.Join(errs...)
}

// Object is a listed object.
type Object struct {
	Key          string
	LastModified time.Time
	Size         int64
}

// List calls fn for every object under prefix (recursive), stopping at the first error.
func (s *Store) List(ctx context.Context, prefix string, fn func(Object) error) error {
	for o := range s.c.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if o.Err != nil {
			return o.Err
		}
		if err := fn(Object{Key: o.Key, LastModified: o.LastModified, Size: o.Size}); err != nil {
			return err
		}
	}
	return nil
}

// Ping checks the bucket exists.
func (s *Store) Ping(ctx context.Context) error {
	ok, err := s.c.BucketExists(ctx, s.bucket)
	if err == nil && !ok {
		err = fmt.Errorf("objstore: bucket %s does not exist", s.bucket)
	}
	return err
}
