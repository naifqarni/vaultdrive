package keycloak

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Some Keycloak versions give a token signed before a realm was made no
// rights in it. The client signs in again after making a realm, and tries a
// 403 once more with a new token.
func TestTokenAfterNewRealm(t *testing.T) {
	var mu sync.Mutex
	tokens, realmAt := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/token") {
			tokens++
			fmt.Fprintf(w, `{"access_token":"t%d","expires_in":300}`, tokens)
			return
		}
		var n int
		fmt.Sscanf(r.Header.Get("Authorization"), "Bearer t%d", &n)
		switch {
		case r.Method == "POST" && r.URL.Path == "/admin/realms":
			realmAt = tokens
			w.WriteHeader(201)
		case r.URL.Path == "/admin/realms/never":
			w.WriteHeader(403)
		case n <= realmAt:
			w.WriteHeader(403)
		default:
			w.Write([]byte(`{"defaultAction":true}`))
		}
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, ClientID: "id", Secret: "s"}
	ctx := context.Background()
	if err := c.CreateRealm(ctx, RealmSpec{Name: "acme", TwoFactor: true}); err != nil {
		t.Fatal(err)
	}
	if tokens != 2 {
		t.Fatalf("signed in %d times", tokens)
	}
	// A token that loses its rights later is replaced once.
	mu.Lock()
	realmAt = tokens
	mu.Unlock()
	if on, err := c.TwoFactor(ctx, "acme"); err != nil || !on {
		t.Fatalf("after a 403: %v %v", on, err)
	}
	// A real refusal is reported, after one more try.
	before := tokens
	if _, err := c.do(ctx, "GET", "/realms/never", nil, nil); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("refused: %v", err)
	}
	if tokens != before+1 {
		t.Fatalf("tries: %d", tokens-before)
	}
}

// A token too big for a request (431) says what to change.
func TestOversizedToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			fmt.Fprint(w, `{"access_token":"t","expires_in":300}`)
			return
		}
		w.WriteHeader(http.StatusRequestHeaderFieldsTooLarge)
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, ClientID: "vaultdrive-admin", Secret: "s"}
	if _, err := c.Users(context.Background(), "acme"); err == nil || !strings.Contains(err.Error(), `remove the "roles" client scope from the vaultdrive-admin client`) {
		t.Fatalf("431: %v", err)
	}
}
