// Package blobstore keeps the encrypted file blocks that clients upload.
//
// The server never reads a block except for its first bytes (the block
// verifier), so any key-value object store will do. Two backends exist: a
// directory on the local disk (the default) and any S3-compatible service
// such as AWS S3, MinIO, Cloudflare R2, Backblaze B2 or Ceph.
package blobstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"time"
)

// ErrNotExist is returned when a block is not stored.
var ErrNotExist = errors.New("block does not exist")

// Object is a stored block opened for reading.
type Object interface {
	io.ReadSeekCloser
	Size() int64
	ModTime() time.Time
}

// Store is a place to keep blocks. Block IDs are URL-safe and never reused
// for different data: a block is written once (or rewritten with the same
// ID by a client retry), read many times and then deleted.
type Store interface {
	// Put stores size bytes from r under id, replacing any previous data.
	// The data is visible to Open only once Put has returned nil.
	Put(ctx context.Context, id string, r io.Reader, size int64) error
	// Open opens a block for reading. It returns ErrNotExist when the
	// block is not stored.
	Open(ctx context.Context, id string) (Object, error)
	// Delete removes a block. Deleting a missing block is not an error.
	Delete(ctx context.Context, id string) error
	// Copy stores the data of block src under a second ID, dst.
	Copy(ctx context.Context, src, dst string) error
	// List calls fn with the ID and last write time of every stored block,
	// in no particular order, stopping at the first error fn returns.
	// The garbage collector uses it to find data that no block row names.
	List(ctx context.Context, fn func(id string, modTime time.Time) error) error
}

// Open returns the store described by spec:
//
//   - "" or a plain path: blocks in that directory on the local disk; an
//     empty spec means dataDir/blocks, the server's default.
//   - "file:///path": the same, as a URL.
//   - "s3://bucket/optional/prefix?endpoint=host:port&region=...": an
//     S3-compatible bucket; see [S3Config] for the parameters.
func Open(spec, dataDir string) (Store, error) {
	return open(spec, dataDir, s3EnvPrefix)
}

// OpenMirrored opens spec as [Open] does. When mirrorSpec is not empty it
// also opens a second store from it and returns a [Mirror] that keeps every
// block in both, reading from the first. An S3 mirror takes its
// credentials from VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID and
// VAULTDRIVE_S3_MIRROR_SECRET_ACCESS_KEY, which are required: never from
// the first store's variables or the usual AWS sources: the two stores are often with
// different providers, and neither should see the other's keys.
func OpenMirrored(spec, mirrorSpec, dataDir string, opt MirrorOptions) (Store, error) {
	primary, err := open(spec, dataDir, s3EnvPrefix)
	if err != nil || mirrorSpec == "" {
		return primary, err
	}
	secondary, err := open(mirrorSpec, dataDir, s3MirrorEnvPrefix)
	if err != nil {
		return nil, fmt.Errorf("block store mirror: %w", err)
	}
	if location(primary) == location(secondary) {
		return nil, fmt.Errorf("block store mirror: %s is the same place as the block store; a mirror must be somewhere else", location(secondary))
	}
	return NewMirror(primary, secondary, opt), nil
}

// location names where a store keeps its blocks, to tell two stores apart.
func location(s Store) string {
	switch s := s.(type) {
	case *Dir:
		root := s.root
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		return "file://" + filepath.Clean(root)
	case *S3:
		return "s3://" + s.bucket + "/" + s.prefix + " at " + s.c.EndpointURL().Host
	}
	return fmt.Sprintf("%p", s)
}

func open(spec, dataDir, envPrefix string) (Store, error) {
	if spec == "" {
		return NewDir(dataDir + "/blocks")
	}
	u, err := url.Parse(spec)
	if err != nil || u.Scheme == "" {
		return NewDir(spec)
	}
	switch u.Scheme {
	case "file":
		return NewDir(u.Path)
	case "s3":
		cfg, err := parseS3URL(u, envPrefix)
		if err != nil {
			return nil, err
		}
		return NewS3(context.Background(), cfg)
	}
	return nil, fmt.Errorf("unknown block store %q (want a path, file:// or s3://)", u.Scheme)
}
