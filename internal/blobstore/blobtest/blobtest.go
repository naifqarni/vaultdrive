// Package blobtest gives tests a block store chosen by the environment.
//
// VAULTDRIVE_TEST_S3 selects the store:
//
//   - unset or "": nil, so the server uses its default local directory;
//   - "fake": an in-process S3 server (gofakes3), which exercises the S3
//     code without any service running;
//   - "mirror": a mirrored store (blobstore.Mirror) of a local directory
//     and the fake S3, so every block is written to both;
//   - an s3:// URL as for the server's -blocks flag (e.g. a MinIO
//     container: s3://vaultdrive-test?endpoint=127.0.0.1:9000&insecure=1&path-style=1&create=1),
//     with credentials in VAULTDRIVE_S3_ACCESS_KEY_ID and
//     VAULTDRIVE_S3_SECRET_ACCESS_KEY. Each test gets its own key prefix.
package blobtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
)

// Store returns the block store for t, or nil for the server's default.
func Store(t testing.TB) blobstore.Store {
	spec := os.Getenv("VAULTDRIVE_TEST_S3")
	switch spec {
	case "":
		return nil
	case "fake":
		return Fake(t)
	case "mirror":
		d, err := blobstore.NewDir(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return blobstore.NewMirror(d, Fake(t), blobstore.MirrorOptions{})
	}
	u, err := url.Parse(spec)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := blobstore.ParseS3URL(u)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Prefix = strings.Trim(cfg.Prefix+"/"+prefix(t), "/")
	s, err := blobstore.NewS3(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Fake returns an S3 store backed by an in-process fake S3 server.
func Fake(t testing.TB) *blobstore.S3 {
	faker := gofakes3.New(s3mem.New())
	hs := httptest.NewServer(faker.Server())
	t.Cleanup(hs.Close)
	s, err := blobstore.NewS3(context.Background(), blobstore.S3Config{
		Endpoint: strings.TrimPrefix(hs.URL, "http://"), Region: "us-east-1",
		Bucket: "blocks", Prefix: "test", Insecure: true, PathStyle: true, Create: true,
		AccessKey: "test", SecretKey: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func prefix(t testing.TB) string {
	b := make([]byte, 0, 16)
	for _, c := range []byte(strings.ToLower(t.Name())) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b = append(b, c)
		}
	}
	return string(b) + "-" + strings.ReplaceAll(randSuffix(), "/", "")
}

func randSuffix() string {
	var b [6]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
