// Package keycloak is the small part of Keycloak's admin REST API that the
// server uses to run sign-in for hosted customers: one realm per customer
// organization, with a client for vaultdrive and a first administrator who
// manages the realm's users (docs/admin.md, "Our single sign-on").
//
// The server signs in to Keycloak as a service account of the master realm
// (client credentials grant). That account needs Keycloak's "admin" role, or
// at least "create-realm" plus admin rights in the realms it creates.
package keycloak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

// Client talks to one Keycloak server.
type Client struct {
	// URL is where the server reaches Keycloak, such as
	// https://sso.example.com or http://keycloak:8080 inside a container
	// network. No trailing slash.
	URL string
	// PublicURL is the address browsers and the issuer use, when it differs
	// from URL. Empty means URL.
	PublicURL string
	// ClientID and Secret are the master realm's service account.
	ClientID, Secret string
	// LoginTheme, when set, is given to every new realm.
	LoginTheme string
	// SMTP is the mail server realms send their emails through (Keycloak's
	// smtpServer keys: host, port, from, auth, user, password, ssl,
	// starttls). Empty means realms send no email.
	SMTP map[string]string
	HTTP *http.Client

	mu     sync.Mutex
	token  string
	expiry time.Time
}

// ErrNotFound is returned when Keycloak answers 404.
var ErrNotFound = errors.New("keycloak: not found")

// ErrConflict is returned when Keycloak answers 409 (the name is taken).
var ErrConflict = errors.New("keycloak: already exists")

// Public is the base address for browsers and issuers.
func (c *Client) Public() string {
	if c.PublicURL != "" {
		return strings.TrimRight(c.PublicURL, "/")
	}
	return strings.TrimRight(c.URL, "/")
}

// Issuer is the OpenID Connect issuer of a realm.
func (c *Client) Issuer(realm string) string { return c.Public() + "/realms/" + url.PathEscape(realm) }

// ConsoleURL is the realm's own admin console, where its administrators
// manage users.
func (c *Client) ConsoleURL(realm string) string {
	return c.Public() + "/admin/" + url.PathEscape(realm) + "/console/"
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expiry) {
		return c.token, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.ClientID}, "client_secret": {c.Secret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+"/realms/master/protocol/openid-connect/token",
		strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("keycloak: sign-in: %w", err)
	}
	defer res.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("keycloak: the service account could not sign in (%d)", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil || out.AccessToken == "" {
		return "", errors.New("keycloak: unreadable token answer")
	}
	life := time.Duration(out.ExpiresIn) * time.Second
	if life <= 0 {
		life = time.Minute
	}
	c.token, c.expiry = out.AccessToken, time.Now().Add(life*3/4)
	return c.token, nil
}

// forgetToken makes the next request sign in again.
func (c *Client) forgetToken() {
	c.mu.Lock()
	c.token = ""
	c.mu.Unlock()
}

// do sends an admin API request. in is sent as JSON when not nil, out is
// filled from the answer when not nil. It returns the answer's Location.
//
// A token can lack rights it should have: on some Keycloak versions, one
// signed before a realm was made gets 403 in that realm. So a 403 is tried
// once more with a new token.
func (c *Client) do(ctx context.Context, method, p string, in, out any) (string, error) {
	var payload []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return "", err
		}
		payload = b
	}
	for try := 0; ; try++ {
		loc, err := c.doOnce(ctx, method, p, in != nil, payload, out)
		if errors.Is(err, errForbidden) && try == 0 {
			c.forgetToken()
			continue
		}
		if errors.Is(err, errForbidden) {
			return "", fmt.Errorf("keycloak: %s %s answered 403: the service account may not do this", method, p)
		}
		return loc, err
	}
}

var errForbidden = errors.New("keycloak: forbidden")

func (c *Client) doOnce(ctx context.Context, method, p string, hasBody bool, payload []byte, out any) (string, error) {
	tok, err := c.accessToken(ctx)
	if err != nil {
		return "", err
	}
	var body io.Reader
	if hasBody {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.URL, "/")+"/admin"+p, body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("keycloak: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusForbidden {
		return "", errForbidden
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		return "", ErrNotFound
	case res.StatusCode == http.StatusConflict:
		return "", ErrConflict
	case res.StatusCode == http.StatusRequestHeaderFieldsTooLarge:
		// The master realm's admin role grows with every realm, and so
		// does a token that lists roles: past about 130 realms it no longer
		// fits in a request. Keycloak checks admin rights from its own
		// records, so the token needs none.
		return "", fmt.Errorf("keycloak: the service account's token (%d bytes) is too big for a request: "+
			"remove the \"roles\" client scope from the %s client in the master realm (docs/admin.md, \"Our single sign-on\")", len(tok), c.ClientID)
	case res.StatusCode == http.StatusUnauthorized:
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
		return "", errors.New("keycloak: the service account's token was refused")
	case res.StatusCode >= 300:
		var e struct {
			Error        string `json:"error"`
			ErrorMessage string `json:"errorMessage"`
		}
		json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e)
		msg := e.ErrorMessage
		if msg == "" {
			msg = e.Error
		}
		return "", fmt.Errorf("keycloak: %s %s answered %d %s", method, p, res.StatusCode, msg)
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out); err != nil {
			return "", fmt.Errorf("keycloak: unreadable answer to %s %s", method, p)
		}
	}
	return res.Header.Get("Location"), nil
}

func rp(realm string, parts ...string) string {
	p := "/realms/" + url.PathEscape(realm)
	for _, s := range parts {
		p += "/" + url.PathEscape(s)
	}
	return p
}

// RealmSpec is what a new customer realm is made with.
type RealmSpec struct {
	Name, DisplayName string
	// TwoFactor makes every user set up an authenticator app at their next
	// sign-in, and asks for it at every sign-in after that.
	TwoFactor bool
}

// CreateRealm makes a realm with settings fit for a company: sign-in by
// email address, brute-force protection, a password policy, and its
// frontend address set to the public one, so its issuer is stable.
func (c *Client) CreateRealm(ctx context.Context, s RealmSpec) error {
	rep := map[string]any{
		"realm":                       s.Name,
		"displayName":                 s.DisplayName,
		"enabled":                     true,
		"sslRequired":                 "external",
		"registrationAllowed":         false,
		"registrationEmailAsUsername": true,
		"loginWithEmailAllowed":       true,
		"duplicateEmailsAllowed":      false,
		"resetPasswordAllowed":        true,
		"rememberMe":                  false,
		"bruteForceProtected":         true,
		"failureFactor":               10,
		"permanentLockout":            false,
		"passwordPolicy":              "length(12) and notUsername and notEmail and passwordHistory(3)",
		"internationalizationEnabled": true,
		"supportedLocales":            []string{"en", "ar"},
		"defaultLocale":               "en",
		"attributes":                  map[string]string{"frontendUrl": c.Public()},
	}
	if c.LoginTheme != "" {
		rep["loginTheme"] = c.LoginTheme
	}
	if len(c.SMTP) > 0 {
		rep["smtpServer"] = c.SMTP
	}
	if _, err := c.do(ctx, http.MethodPost, "/realms", rep, nil); err != nil {
		return err
	}
	// The token we hold may have no rights in the new realm yet.
	c.forgetToken()
	if s.TwoFactor {
		return c.SetTwoFactor(ctx, s.Name, true)
	}
	return nil
}

// SetTwoFactor makes setting up an authenticator app a default action for
// new users of the realm, or stops making it one.
func (c *Client) SetTwoFactor(ctx context.Context, realm string, on bool) error {
	_, err := c.do(ctx, http.MethodPut, rp(realm, "authentication", "required-actions", "CONFIGURE_TOTP"), map[string]any{
		"alias": "CONFIGURE_TOTP", "name": "Configure OTP", "providerId": "CONFIGURE_TOTP", "enabled": true, "defaultAction": on, "priority": 10,
	}, nil)
	return err
}

// TwoFactor reports whether new users of the realm must set up an
// authenticator app.
func (c *Client) TwoFactor(ctx context.Context, realm string) (bool, error) {
	var a struct {
		DefaultAction bool `json:"defaultAction"`
	}
	_, err := c.do(ctx, http.MethodGet, rp(realm, "authentication", "required-actions", "CONFIGURE_TOTP"), nil, &a)
	return a.DefaultAction, err
}

// DeleteRealm deletes a realm and every user in it.
func (c *Client) DeleteRealm(ctx context.Context, realm string) error {
	_, err := c.do(ctx, http.MethodDelete, rp(realm), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// RealmExists checks that a realm is there: nil, ErrNotFound, or the
// failure to ask.
func (c *Client) RealmExists(ctx context.Context, realm string) error {
	var rep struct {
		Realm string `json:"realm"`
	}
	if _, err := c.do(ctx, http.MethodGet, rp(realm), nil, &rep); err != nil {
		return err
	}
	if rep.Realm != realm {
		return ErrNotFound
	}
	return nil
}

// DeleteClient removes a client from a realm. A client that is already gone
// is not an error.
func (c *Client) DeleteClient(ctx context.Context, realm, clientID string) error {
	id, err := c.clientUUID(ctx, realm, clientID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodDelete, rp(realm, "clients", id), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// DeleteClientByID removes the client with this ID (not client ID) from a
// realm. Gone already, or an empty ID, is not an error.
func (c *Client) DeleteClientByID(ctx context.Context, realm, id string) error {
	if id == "" {
		return nil
	}
	_, err := c.do(ctx, http.MethodDelete, rp(realm, "clients", id), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// ClientSpec is the vaultdrive client of a realm.
type ClientSpec struct {
	ClientID     string
	RedirectURIs []string
	// BackchannelLogoutURL is called by Keycloak when a user's session ends
	// there, so the server can end theirs too.
	BackchannelLogoutURL string
}

func (s ClientSpec) rep() map[string]any {
	return map[string]any{
		"clientId":                  s.ClientID,
		"name":                      "vaultdrive",
		"protocol":                  "openid-connect",
		"enabled":                   true,
		"publicClient":              false,
		"clientAuthenticatorType":   "client-secret",
		"standardFlowEnabled":       true,
		"implicitFlowEnabled":       false,
		"directAccessGrantsEnabled": false,
		"serviceAccountsEnabled":    false,
		"frontchannelLogout":        false,
		"redirectUris":              s.RedirectURIs,
		"webOrigins":                []string{"+"},
		"attributes": map[string]string{
			"pkce.code.challenge.method":               "S256",
			"backchannel.logout.url":                   s.BackchannelLogoutURL,
			"backchannel.logout.session.required":      "true",
			"backchannel.logout.revoke.offline.tokens": "true",
		},
	}
}

// CreateClient registers the client and returns its secret.
func (c *Client) CreateClient(ctx context.Context, realm string, s ClientSpec) (string, error) {
	if _, err := c.do(ctx, http.MethodPost, rp(realm, "clients"), s.rep(), nil); err != nil {
		return "", err
	}
	id, err := c.clientUUID(ctx, realm, s.ClientID)
	if err != nil {
		return "", err
	}
	var sec struct {
		Value string `json:"value"`
	}
	if _, err := c.do(ctx, http.MethodGet, rp(realm, "clients", id, "client-secret"), nil, &sec); err != nil {
		return "", err
	}
	if sec.Value == "" {
		return "", errors.New("keycloak: the new client has no secret")
	}
	return sec.Value, nil
}

// UpdateClient sets the client's redirect and logout addresses again.
func (c *Client) UpdateClient(ctx context.Context, realm string, s ClientSpec) error {
	id, err := c.clientUUID(ctx, realm, s.ClientID)
	if err != nil {
		return err
	}
	return c.UpdateClientByID(ctx, realm, id, s)
}

// UpdateClientByID is UpdateClient for the client with this ID (not client
// ID), so that no other client of that name is ever changed.
func (c *Client) UpdateClientByID(ctx context.Context, realm, id string, s ClientSpec) error {
	if id == "" {
		return ErrNotFound
	}
	rep := s.rep()
	rep["id"] = id
	_, err := c.do(ctx, http.MethodPut, rp(realm, "clients", id), rep, nil)
	return err
}

// ClientUUID is the ID of the realm's client with this client ID, or
// ErrNotFound.
func (c *Client) ClientUUID(ctx context.Context, realm, clientID string) (string, error) {
	return c.clientUUID(ctx, realm, clientID)
}

func (c *Client) clientUUID(ctx context.Context, realm, clientID string) (string, error) {
	var list []struct {
		ID       string `json:"id"`
		ClientID string `json:"clientId"`
	}
	if _, err := c.do(ctx, http.MethodGet, rp(realm, "clients")+"?clientId="+url.QueryEscape(clientID), nil, &list); err != nil {
		return "", err
	}
	for _, cl := range list {
		if cl.ClientID == clientID {
			return cl.ID, nil
		}
	}
	return "", ErrNotFound
}

// User is a realm user as the server sees it.
type User struct {
	ID            string `json:"id,omitempty"`
	Username      string `json:"username,omitempty"`
	Email         string `json:"email,omitempty"`
	FirstName     string `json:"firstName,omitempty"`
	LastName      string `json:"lastName,omitempty"`
	Enabled       bool   `json:"enabled"`
	EmailVerified bool   `json:"emailVerified"`
}

// CreateUser makes an enabled user whose email is verified, with a
// temporary password they must change at their first sign-in, or with no
// password when temporaryPassword is empty (SendSetupEmail lets them choose
// one). It returns the user's ID.
func (c *Client) CreateUser(ctx context.Context, realm string, u User, temporaryPassword string) (string, error) {
	u.Enabled, u.EmailVerified = true, true
	if u.Username == "" {
		u.Username = u.Email
	}
	rep := map[string]any{
		"username": u.Username, "email": u.Email, "firstName": u.FirstName, "lastName": u.LastName,
		"enabled": true, "emailVerified": true,
	}
	if temporaryPassword != "" {
		rep["credentials"] = []map[string]any{{"type": "password", "value": temporaryPassword, "temporary": true}}
	}
	loc, err := c.do(ctx, http.MethodPost, rp(realm, "users"), rep, nil)
	if err != nil {
		return "", err
	}
	if loc != "" {
		return path.Base(loc), nil
	}
	found, err := c.FindUser(ctx, realm, u.Email)
	if err != nil {
		return "", err
	}
	return found.ID, nil
}

// FindUser finds a user by exact email address.
func (c *Client) FindUser(ctx context.Context, realm, email string) (User, error) {
	var list []User
	if _, err := c.do(ctx, http.MethodGet, rp(realm, "users")+"?exact=true&email="+url.QueryEscape(email), nil, &list); err != nil {
		return User{}, err
	}
	for _, u := range list {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}
	return User{}, ErrNotFound
}

// ResetPassword gives a user a new temporary password.
func (c *Client) ResetPassword(ctx context.Context, realm, userID, temporaryPassword string) error {
	_, err := c.do(ctx, http.MethodPut, rp(realm, "users", userID, "reset-password"),
		map[string]any{"type": "password", "value": temporaryPassword, "temporary": true}, nil)
	return err
}

// realmAdminRoles are what a customer's administrator gets in their realm:
// they manage its users and see its settings and sign-in events, and cannot
// change its clients or delete it.
var realmAdminRoles = []string{"manage-users", "view-users", "query-users", "query-groups", "view-realm", "view-events"}

// GrantRealmAdmin gives a user the right to manage the realm's users in its
// admin console.
func (c *Client) GrantRealmAdmin(ctx context.Context, realm, userID string) error {
	mgmt, err := c.clientUUID(ctx, realm, "realm-management")
	if err != nil {
		return err
	}
	var roles []map[string]any
	if _, err := c.do(ctx, http.MethodGet, rp(realm, "clients", mgmt, "roles"), nil, &roles); err != nil {
		return err
	}
	var grant []map[string]any
	for _, r := range roles {
		for _, want := range realmAdminRoles {
			if r["name"] == want {
				grant = append(grant, r)
			}
		}
	}
	if len(grant) == 0 {
		return errors.New("keycloak: the realm has no realm-management roles")
	}
	_, err = c.do(ctx, http.MethodPost, rp(realm, "users", userID, "role-mappings", "clients", mgmt), grant, nil)
	return err
}

// Users lists every user of the realm.
func (c *Client) Users(ctx context.Context, realm string) ([]User, error) {
	const page = 200
	var all []User
	for first := 0; ; first += page {
		var list []User
		if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?briefRepresentation=true&first=%d&max=%d", rp(realm, "users"), first, page), nil, &list); err != nil {
			return nil, err
		}
		all = append(all, list...)
		if len(list) < page || len(all) > 1_000_000 {
			return all, nil
		}
	}
}

// Group is a realm group.
type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TopGroup finds the realm's top-level group with exactly this name.
// ErrNotFound when the realm has no such group.
func (c *Client) TopGroup(ctx context.Context, realm, name string) (Group, error) {
	var groups []Group
	if _, err := c.do(ctx, http.MethodGet, rp(realm, "groups")+"?exact=true&briefRepresentation=true&search="+url.QueryEscape(name), nil, &groups); err != nil {
		return Group{}, err
	}
	for _, g := range groups {
		if g.Name == name && g.ID != "" {
			return g, nil
		}
	}
	return Group{}, ErrNotFound
}

// GroupMembers lists the direct members of the realm's top-level group with
// exactly this name. ErrNotFound when the realm has no such group, so that a
// caller can tell a missing group from an empty one.
func (c *Client) GroupMembers(ctx context.Context, realm, group string) ([]User, error) {
	g, err := c.TopGroup(ctx, realm, group)
	if err != nil {
		return nil, err
	}
	return c.Members(ctx, realm, g.ID)
}

// Members lists the direct members of the group with this ID.
func (c *Client) Members(ctx context.Context, realm, groupID string) ([]User, error) {
	const page = 200
	var all []User
	for first := 0; ; first += page {
		var list []User
		if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?briefRepresentation=true&first=%d&max=%d", rp(realm, "groups", groupID, "members"), first, page), nil, &list); err != nil {
			return nil, err
		}
		all = append(all, list...)
		if len(list) < page || len(all) > 1_000_000 {
			return all, nil
		}
	}
}

// SubGroups lists the direct subgroups of the group with this ID, at most
// limit of them (Keycloak 23 or later).
func (c *Client) SubGroups(ctx context.Context, realm, groupID string, limit int) ([]Group, error) {
	const page = 100
	var all []Group
	for first := 0; ; first += page {
		var list []Group
		if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?briefRepresentation=true&first=%d&max=%d", rp(realm, "groups", groupID, "children"), first, page), nil, &list); err != nil {
			return nil, err
		}
		all = append(all, list...)
		if len(all) > limit {
			return nil, fmt.Errorf("keycloak: the group has more than %d subgroups", limit)
		}
		if len(list) < page {
			return all, nil
		}
	}
}

// SetEnabled lets a user sign in again, or stops them.
func (c *Client) SetEnabled(ctx context.Context, realm, userID string, on bool) error {
	_, err := c.do(ctx, http.MethodPut, rp(realm, "users", userID), map[string]any{"enabled": on}, nil)
	return err
}

// DeleteUser deletes a user. A user that is already gone is not an error.
func (c *Client) DeleteUser(ctx context.Context, realm, userID string) error {
	_, err := c.do(ctx, http.MethodDelete, rp(realm, "users", userID), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// ErrNoMail is returned by SendSetupEmail when Client.SMTP is empty.
var ErrNoMail = errors.New("keycloak: no mail server is set up")

// SendSetupEmail emails a user a link to choose their password (and set up
// two-factor when the realm asks for it). The link works for lifespan, and
// ends at redirectURI, which must be one of clientID's redirect addresses.
// The realm's mail server is set to Client.SMTP first, so realms made
// before it was set send mail too.
func (c *Client) SendSetupEmail(ctx context.Context, realm, userID, clientID, redirectURI string, lifespan time.Duration) error {
	if len(c.SMTP) == 0 {
		return ErrNoMail
	}
	if _, err := c.do(ctx, http.MethodPut, rp(realm), map[string]any{"smtpServer": c.SMTP}, nil); err != nil {
		return err
	}
	q := url.Values{"lifespan": {fmt.Sprint(int(lifespan.Seconds()))}}
	if clientID != "" && redirectURI != "" {
		q.Set("client_id", clientID)
		q.Set("redirect_uri", redirectURI)
	}
	_, err := c.do(ctx, http.MethodPut, rp(realm, "users", userID, "execute-actions-email")+"?"+q.Encode(), []string{"UPDATE_PASSWORD"}, nil)
	return err
}
