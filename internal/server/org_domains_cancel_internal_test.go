package server

import (
	"context"
	"errors"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
	"github.com/naifqarni/vaultdrive/internal/store/pgtest"
)

// cancellingResolver cancels the check it answers, as an operator's request
// that goes away mid-lookup does.
type cancellingResolver struct{ cancel context.CancelFunc }

func (r cancellingResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	r.cancel()
	return nil, ctx.Err()
}

func (r cancellingResolver) LookupCNAME(ctx context.Context, host string) (string, error) {
	r.cancel()
	return "", ctx.Err()
}

// A DNS check cut short records nothing: a verified address stays verified.
func TestVerifyOrgDomainCancelledKeepsResult(t *testing.T) {
	st := pgtest.Open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := New(Config{DataDir: t.TempDir(), PublicURL: "https://drive.vault.test", Resolver: cancellingResolver{cancel}}, st)
	if err != nil {
		t.Fatal(err)
	}
	q := st.SystemQ("test")
	if _, err := q.Exec(`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0)`); err != nil {
		t.Fatal(err)
	}
	if err := store.SetOrgDomain(context.Background(), q, "o1", "acme.test", 1); err != nil {
		t.Fatal(err)
	}
	if err := store.SetOrgDomainCheck(context.Background(), q, "o1", "acme.test", true, 2, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.verifyOrgDomain(ctx, "o1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled check: %v", err)
	}
	d, err := store.GetOrgDomain(context.Background(), q, "o1")
	if err != nil || !d.Verified || d.Checked != 2 || d.CheckError != "" {
		t.Fatalf("result changed: %+v %v", d, err)
	}
}
