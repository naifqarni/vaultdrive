package server_test

import (
	"encoding/base64"
	"net/http/httptest"
	"testing"

	"github.com/ProtonMail/go-srp"
	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Sign-in state lives in the database, not in one server's memory: a
// challenge made by one server is answered on another (or after a
// restart), and failed attempts counted by one still count on the other.
func TestSignInStateSharedBetweenServers(t *testing.T) {
	// Two servers on one database and one data directory (the audit
	// signing key is a file there).
	dir := t.TempDir()
	st := openTestStore(t, dir)
	serve := func() *client {
		srv, err := server.New(testConfig(t, server.Config{DataDir: dir}), st)
		if err != nil {
			t.Fatal(err)
		}
		hs := httptest.NewServer(srv)
		t.Cleanup(hs.Close)
		return &client{t: t, base: hs.URL}
	}
	a, b := serve(), serve()
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}

	// The challenge from a, the proof to b.
	info := a.ok("POST", "/core/v4/auth/info", J{"Username": "alice", "Intent": "Proton"})
	auth, err := srp.NewAuth(int(info["Version"].(float64)), "alice", []byte("correct horse"), info["Salt"].(string), info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		t.Fatal(err)
	}
	proofs, err := auth.GenerateProofs(2048)
	if err != nil {
		t.Fatal(err)
	}
	proof := J{
		"Username": "alice", "SRPSession": info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(proofs.ClientProof),
	}
	status, res := b.call("POST", "/core/v4/auth", proof)
	if status != 200 || res["ServerProof"] != base64.StdEncoding.EncodeToString(proofs.ExpectedServerProof) {
		t.Fatalf("proof on the other server: %d %v", status, res)
	}
	// Each challenge is answered once, on any server.
	if status, _ := a.call("POST", "/core/v4/auth", proof); status == 200 {
		t.Fatal("a challenge was answered twice")
	}

	// Wrong passwords on a until it refuses, then the right one on b.
	for i := 0; ; i++ {
		status, res := a.login("alice", "wrong")
		if res["Code"] == float64(2028) {
			break
		}
		if status == 200 || i > 100 {
			t.Fatalf("wrong passwords never limited: %d %v", status, res)
		}
	}
	if _, res := b.login("alice", "correct horse"); res["Code"] != float64(2028) {
		t.Fatalf("the other server let the limited account try again: %v", res)
	}
}
