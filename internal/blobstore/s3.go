package blobstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Config describes an S3-compatible bucket.
//
// As a URL: s3://BUCKET/PREFIX?endpoint=HOST[:PORT]&region=R&insecure=1&path-style=1&create=1
//
//   - endpoint: the service host; s3.amazonaws.com when empty. For MinIO
//     this is e.g. minio:9000, for R2 ACCOUNT.r2.cloudflarestorage.com.
//   - region: the bucket's region, when the service needs it.
//   - insecure=1: plain HTTP instead of HTTPS (a local MinIO).
//   - path-style=1: path-style requests (most self-hosted services);
//     virtual-host style is used for AWS otherwise.
//   - create=1: create the bucket on start when it does not exist.
//
// Credentials are never part of the URL. They come from
// VAULTDRIVE_S3_ACCESS_KEY_ID and VAULTDRIVE_S3_SECRET_ACCESS_KEY, or else
// the usual AWS sources: AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY, the
// shared credentials file, and the instance or task role.
type S3Config struct {
	Endpoint  string
	Region    string
	Bucket    string
	Prefix    string
	Insecure  bool
	PathStyle bool
	Create    bool
	AccessKey string
	SecretKey string
}

// ParseS3URL reads an s3:// URL as described on [S3Config], taking the
// credentials from the environment.
func ParseS3URL(u *url.URL) (S3Config, error) { return parseS3URL(u, s3EnvPrefix) }

// ParseMirrorS3URL is [ParseS3URL] for the mirror of the block store
// ([OpenMirrored]): the credentials come from
// VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID and VAULTDRIVE_S3_MIRROR_SECRET_ACCESS_KEY.
func ParseMirrorS3URL(u *url.URL) (S3Config, error) { return parseS3URL(u, s3MirrorEnvPrefix) }

// The environment variables of the credentials of the block store and of
// its mirror (OpenMirrored).
const (
	s3EnvPrefix       = "VAULTDRIVE_S3_"
	s3MirrorEnvPrefix = "VAULTDRIVE_S3_MIRROR_"
)

func parseS3URL(u *url.URL, envPrefix string) (S3Config, error) {
	q := u.Query()
	flag := func(k string) bool { b, _ := strconv.ParseBool(q.Get(k)); return b }
	c := S3Config{
		Endpoint:  q.Get("endpoint"),
		Region:    q.Get("region"),
		Bucket:    u.Host,
		Prefix:    strings.Trim(u.Path, "/"),
		Insecure:  flag("insecure"),
		PathStyle: flag("path-style"),
		Create:    flag("create"),
		AccessKey: os.Getenv(envPrefix + "ACCESS_KEY_ID"),
		SecretKey: os.Getenv(envPrefix + "SECRET_ACCESS_KEY"),
	}
	if envPrefix == s3MirrorEnvPrefix && (c.AccessKey == "" || c.SecretKey == "") {
		// The usual AWS sources would hand the mirror the first store's
		// keys (AWS_*, an instance role), and send them to a second
		// provider.
		return c, fmt.Errorf("s3 block store mirror: set %sACCESS_KEY_ID and %sSECRET_ACCESS_KEY", envPrefix, envPrefix)
	}
	if c.Bucket == "" {
		return c, errors.New("s3 block store: the URL has no bucket (s3://BUCKET/...)")
	}
	if u.User != nil {
		return c, fmt.Errorf("s3 block store: put credentials in %sACCESS_KEY_ID and %sSECRET_ACCESS_KEY, not in the URL", envPrefix, envPrefix)
	}
	return c, nil
}

// S3 keeps blocks as objects in an S3-compatible bucket, one object per
// block under the configured prefix.
type S3 struct {
	c      *minio.Client
	bucket string
	prefix string
}

// NewS3 connects to the bucket and checks that it is reachable.
func NewS3(ctx context.Context, cfg S3Config) (*S3, error) {
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = "s3.amazonaws.com"
	}
	var creds *credentials.Credentials
	if cfg.AccessKey != "" {
		creds = credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")
	} else {
		creds = credentials.NewChainCredentials([]credentials.Provider{
			&credentials.EnvAWS{},
			&credentials.FileAWSCredentials{},
			&credentials.IAM{},
		})
	}
	lookup := minio.BucketLookupAuto
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	c, err := minio.New(endpoint, &minio.Options{
		Creds: creds, Secure: !cfg.Insecure, Region: cfg.Region, BucketLookup: lookup,
	})
	if err != nil {
		return nil, fmt.Errorf("s3 block store: %w", err)
	}
	ok, err := c.BucketExists(ctx, cfg.Bucket)
	if err != nil {
		return nil, fmt.Errorf("s3 block store: bucket %s: %w", cfg.Bucket, err)
	}
	if !ok {
		if !cfg.Create {
			return nil, fmt.Errorf("s3 block store: bucket %s does not exist", cfg.Bucket)
		}
		if err := c.MakeBucket(ctx, cfg.Bucket, minio.MakeBucketOptions{Region: cfg.Region}); err != nil {
			return nil, fmt.Errorf("s3 block store: create bucket %s: %w", cfg.Bucket, err)
		}
	}
	prefix := cfg.Prefix
	if prefix != "" {
		prefix += "/"
	}
	return &S3{c: c, bucket: cfg.Bucket, prefix: prefix}, nil
}

func (s *S3) key(id string) string { return s.prefix + id }

func (s *S3) Put(ctx context.Context, id string, r io.Reader, size int64) error {
	_, err := s.c.PutObject(ctx, s.bucket, s.key(id), r, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
		// Blocks are at most a few MiB; send them in one request.
		DisableMultipart: size >= 0,
	})
	return err
}

type s3Object struct {
	*minio.Object
	info minio.ObjectInfo
}

func (o *s3Object) Size() int64        { return o.info.Size }
func (o *s3Object) ModTime() time.Time { return o.info.LastModified }

func notFound(err error) bool {
	code := minio.ToErrorResponse(err).Code
	return code == minio.NoSuchKey || code == "NotFound"
}

func (s *S3) Open(ctx context.Context, id string) (Object, error) {
	obj, err := s.c.GetObject(ctx, s.bucket, s.key(id), minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	info, err := obj.Stat()
	if err != nil {
		obj.Close()
		if notFound(err) {
			return nil, ErrNotExist
		}
		return nil, err
	}
	return &s3Object{Object: obj, info: info}, nil
}

func (s *S3) Delete(ctx context.Context, id string) error {
	err := s.c.RemoveObject(ctx, s.bucket, s.key(id), minio.RemoveObjectOptions{})
	if err != nil && notFound(err) {
		return nil
	}
	return err
}

// Copy is a server-side copy: the data does not pass through this server.
func (s *S3) Copy(ctx context.Context, src, dst string) error {
	_, err := s.c.CopyObject(ctx,
		minio.CopyDestOptions{Bucket: s.bucket, Object: s.key(dst)},
		minio.CopySrcOptions{Bucket: s.bucket, Object: s.key(src)})
	if err != nil && notFound(err) {
		return ErrNotExist
	}
	return err
}

// List lists the objects under the prefix. Keys in deeper "folders" are not
// blocks of this store and are skipped.
func (s *S3) List(ctx context.Context, fn func(id string, modTime time.Time) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // stops the listing when fn fails
	for obj := range s.c.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: s.prefix}) {
		if obj.Err != nil {
			return obj.Err
		}
		id := strings.TrimPrefix(obj.Key, s.prefix)
		if id == "" || strings.Contains(id, "/") {
			continue
		}
		if err := fn(id, obj.LastModified); err != nil {
			return err
		}
	}
	return nil
}
