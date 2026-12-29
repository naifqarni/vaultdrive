package store

import (
	"context"
	"errors"
	"testing"
)

func TestKTCerts(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	hash := "h"
	if _, err := KTReusableCert(ctx, q, 1, hash, "kt.x", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no cert: %v", err)
	}
	if _, _, err := ACMEChallenge(ctx, q, "tok"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no challenge: %v", err)
	}
	if h, err := KTLeaseHolderForUpdate(ctx, q); err != nil || h != "" {
		t.Fatalf("no lease = %q, %v", h, err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddKTIssued(gone, q, "i1", 1, hash, 2, 100, "kt.x"); err != nil {
		t.Fatal(err)
	}
	if _, err := KTReusableCert(ctx, q, 1, hash, "kt.x", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a counted request without its certificate is reused: %v", err)
	}
	if n, err := KTIssuedSince(ctx, q, 50); err != nil || n != 1 {
		t.Fatalf("counted = %d, %v", n, err)
	}
	if err := SetKTIssuedCert(gone, q, "i1", "PEM", 90, 200); err != nil {
		t.Fatal(err)
	}
	if c, err := KTReusableCert(ctx, q, 1, hash, "kt.x", 50); err != nil || c.PEM != "PEM" || c.Issuer != 2 || c.NotAfter != 200 {
		t.Fatalf("cert = %#v, %v", c, err)
	}
	if _, err := KTReusableCert(ctx, q, 1, hash, "other.x", 50); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another domain's cert: %v", err)
	}
	if err := PruneKTIssued(gone, q, 101); err != nil {
		t.Fatal(err)
	}
	if n, _ := KTIssuedSince(ctx, q, 0); n != 0 {
		t.Fatalf("pruned = %d", n)
	}

	if ok, err := TakeKTLease(gone, q, "a", 10, 20); err != nil || !ok {
		t.Fatalf("take: %v, %v", ok, err)
	}
	if ok, err := TakeKTLease(gone, q, "b", 15, 25); err != nil || ok {
		t.Fatalf("held by another: %v, %v", ok, err)
	}
	if ok, err := TakeKTLease(gone, q, "a", 15, 30); err != nil || !ok {
		t.Fatalf("renew: %v, %v", ok, err)
	}
	if ok, err := TakeKTLease(gone, q, "b", 31, 40); err != nil || !ok {
		t.Fatalf("ran out: %v, %v", ok, err)
	}
	if h, err := KTLeaseHolderForUpdate(ctx, q); err != nil || h != "b" {
		t.Fatalf("holder = %q, %v", h, err)
	}
	if err := ReleaseKTLease(gone, q, "a"); err != nil {
		t.Fatal(err)
	}
	if h, _ := KTLeaseHolderForUpdate(ctx, q); h != "b" {
		t.Fatalf("released another's lease: %q", h)
	}
	if err := ReleaseKTLease(gone, q, "b"); err != nil {
		t.Fatal(err)
	}

	if err := SetACMEChallenge(gone, q, "tok", "ans", 50); err != nil {
		t.Fatal(err)
	}
	if err := SetACMEChallenge(gone, q, "tok", "ans2", 60); err != nil {
		t.Fatal(err)
	}
	if a, e, err := ACMEChallenge(ctx, q, "tok"); err != nil || a != "ans2" || e != 60 {
		t.Fatalf("challenge = %q %d, %v", a, e, err)
	}
	if err := PruneACMEChallenges(gone, q, 59); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ACMEChallenge(ctx, q, "tok"); err != nil {
		t.Fatalf("pruned too early: %v", err)
	}
	if err := DeleteACMEChallenge(gone, q, "tok"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ACMEChallenge(ctx, q, "tok"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
}
