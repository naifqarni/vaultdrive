package server

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// A small OpenID Connect client: discovery, the authorization code exchange
// with PKCE, and checking the ID token. Only what signing in needs, and only
// RS256, which is what Keycloak and the other common providers sign with by
// default.

// oidcHTTP talks to identity providers. Their answers are small, so a slow
// or huge one is an error, not something to wait for.
// Redirects are not followed: a provider's metadata, keys and token
// endpoints answer directly, and following one would let whoever set the
// issuer send the server's requests anywhere, plain http included.
var oidcHTTP = &http.Client{
	Timeout: 15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// oidcGuardedHTTP reaches a provider that an organization's administrator
// set: public addresses only, checked on the address actually dialled
// (outboundClient), so that setting an issuer cannot point the server's requests
// at its own network or a cloud metadata address. A provider the operator
// set is reached with oidcHTTP, wherever it is.
var oidcGuardedHTTP = func() *http.Client {
	c := outboundClient(publicAddr)
	c.Timeout = 15 * time.Second
	return c
}()

type oidcPublicOnlyKey struct{}

// oidcPublicOnly marks the requests made with ctx as being for a provider
// that an organization's administrator set (oidcGuardedHTTP).
func oidcPublicOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, oidcPublicOnlyKey{}, true)
}

func oidcClient(ctx context.Context) *http.Client {
	if ctx.Value(oidcPublicOnlyKey{}) != nil {
		return oidcGuardedHTTP
	}
	return oidcHTTP
}

const maxOIDCBody = 1 << 20

type oidcMetadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`

	fetched time.Time
}

type oidcCache struct {
	mu   sync.Mutex
	meta map[string]*oidcMetadata // by issuer
}

const oidcMetadataTTL = 10 * time.Minute

func oidcGetJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := oidcClient(ctx).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", u, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, maxOIDCBody)).Decode(v)
}

// validIssuer accepts an https URL, or http for a provider on this machine
// (a test, or a provider behind the same reverse proxy).
func validIssuer(issuer string) bool {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	h := u.Hostname()
	return u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".localhost"))
}

// discover reads the provider's metadata, cached for a few minutes.
func (o *oidcCache) discover(ctx context.Context, issuer string) (*oidcMetadata, error) {
	issuer = strings.TrimRight(issuer, "/")
	// A provider reached at public addresses only is cached apart, so that
	// its check is not skipped because the operator's provider has the
	// same issuer at a private address.
	key := issuer
	if oidcClient(ctx) == oidcGuardedHTTP {
		key += " public"
	}
	o.mu.Lock()
	m := o.meta[key]
	o.mu.Unlock()
	if m != nil && time.Since(m.fetched) < oidcMetadataTTL {
		return m, nil
	}
	m = &oidcMetadata{}
	if err := oidcGetJSON(ctx, issuer+"/.well-known/openid-configuration", m); err != nil {
		return nil, fmt.Errorf("identity provider metadata: %w", err)
	}
	if strings.TrimRight(m.Issuer, "/") != issuer {
		return nil, fmt.Errorf("identity provider metadata names issuer %q, expected %q", m.Issuer, issuer)
	}
	for _, e := range []string{m.AuthorizationEndpoint, m.TokenEndpoint, m.JWKSURI} {
		if !validIssuer(e) {
			return nil, fmt.Errorf("identity provider metadata has an unusable endpoint %q", e)
		}
	}
	m.fetched = time.Now()
	o.mu.Lock()
	if o.meta == nil {
		o.meta = map[string]*oidcMetadata{}
	}
	o.meta[key] = m
	o.mu.Unlock()
	return m, nil
}

// pkceChallenge is the S256 challenge of a verifier.
func pkceChallenge(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// oidcClaims are the ID token claims sign-in reads.
type oidcClaims struct {
	Issuer        string `json:"iss"`
	Subject       string `json:"sub"`
	Audience      any    `json:"aud"` // a string or a list
	AuthorizedFor string `json:"azp"`
	Expires       int64  `json:"exp"`
	Nonce         string `json:"nonce"`
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"` // some providers send "true"
	Name          string `json:"name"`
}

func (c oidcClaims) hasAudience(clientID string) bool {
	switch a := c.Audience.(type) {
	case string:
		return a == clientID
	case []any:
		for _, v := range a {
			if v == clientID {
				return true
			}
		}
	}
	return false
}

func (c oidcClaims) emailVerified() bool {
	switch v := c.EmailVerified.(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

// exchange trades the authorization code for an ID token and checks it.
func (o *oidcCache) exchange(ctx context.Context, p ssoProvider, clientSecret, code, verifier, redirectURI, nonce string, now time.Time) (oidcClaims, error) {
	var claims oidcClaims
	m, err := o.discover(ctx, p.issuer)
	if err != nil {
		return claims, err
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI},
		"client_id": {p.clientID}, "client_secret": {clientSecret}, "code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return claims, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := oidcClient(ctx).Do(req)
	if err != nil {
		return claims, fmt.Errorf("identity provider token request: %w", err)
	}
	defer res.Body.Close()
	var tok struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
		Detail  string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxOIDCBody)).Decode(&tok); err != nil {
		return claims, fmt.Errorf("identity provider token answer (%d): %w", res.StatusCode, err)
	}
	if res.StatusCode != http.StatusOK || tok.IDToken == "" {
		return claims, fmt.Errorf("identity provider refused the code (%d): %s %s", res.StatusCode, tok.Error, tok.Detail)
	}
	payload, err := o.verifyJWT(ctx, m, tok.IDToken)
	if err != nil {
		return claims, err
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return claims, fmt.Errorf("ID token claims: %w", err)
	}
	switch {
	case strings.TrimRight(claims.Issuer, "/") != strings.TrimRight(p.issuer, "/"):
		return claims, errors.New("the ID token is from another issuer")
	case !claims.hasAudience(p.clientID):
		return claims, errors.New("the ID token is for another client")
	case claims.AuthorizedFor != "" && claims.AuthorizedFor != p.clientID:
		return claims, errors.New("the ID token was issued to another client")
	case claims.Expires < now.Add(-time.Minute).Unix():
		return claims, errors.New("the ID token has expired")
	case nonce == "" || claims.Nonce != nonce:
		return claims, errors.New("the ID token does not belong to this sign-in")
	case claims.Subject == "":
		return claims, errors.New("the ID token names nobody")
	}
	return claims, nil
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// verifyJWT checks an RS256 signature against the provider's published
// keys and returns the payload.
func (o *oidcCache) verifyJWT(ctx context.Context, m *oidcMetadata, token string) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("the ID token is not a signed token")
	}
	var header struct{ Alg, Kid string }
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &header) != nil {
		return nil, errors.New("the ID token header is unreadable")
	}
	if header.Alg != "RS256" {
		return nil, fmt.Errorf("the ID token is signed with %s; only RS256 is supported", header.Alg)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("the ID token signature is unreadable")
	}
	var set struct{ Keys []jwk }
	if err := oidcGetJSON(ctx, m.JWKSURI, &set); err != nil {
		return nil, fmt.Errorf("identity provider keys: %w", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || (header.Kid != "" && k.Kid != header.Kid) {
			continue
		}
		nb, err1 := base64.RawURLEncoding.DecodeString(k.N)
		eb, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(eb) == 0 || len(eb) > 4 {
			continue
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: int(new(big.Int).SetBytes(eb).Int64())}
		if pub.N.BitLen() < 2048 {
			continue
		}
		if rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig) == nil {
			return base64.RawURLEncoding.DecodeString(parts[1])
		}
	}
	return nil, errors.New("the ID token signature matches none of the identity provider's keys")
}
