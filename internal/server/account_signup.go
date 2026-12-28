package server

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/kt"
	"github.com/naifqarni/vaultdrive/internal/srpmod"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Client-side sign-up. The client generates the SRP verifier and every key
// itself, so the password never reaches the server:
//
//  1. POST /core/v4/users (or /users/external) with the username and the SRP
//     verifier creates a user without keys or addresses.
//  2. The client logs in with SRP.
//  3. POST /core/v4/addresses/setup creates the first address (internal
//     accounts; external accounts get theirs in step 1).
//  4. POST /core/v4/keys/setup uploads the locked user key and address keys.

const (
	defaultSignupQuota = 5 << 30
	codeUsernameTaken  = 12106
	codeEmailTaken     = 12107
	codeSignupDisabled = 12087
	// codeTokenInvalid is Proton's USER_CREATE_TOKEN_INVALID: a wrong or
	// expired verification code. ProtonCore iOS branches on it at /users/check.
	codeTokenInvalid    = 12087
	codeKeysAlreadySet  = 2500
	maxArmoredKeyLength = 64 << 10
)

var usernameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

func (s *Server) accountSignupRoutes() {
	s.handle("GET /core/v4/domains/available", false, s.availableDomains)
	// Newer clients (the Account app's sign-up) call it without the core/v4 prefix.
	s.handle("GET /domains/available", false, s.availableDomains)
	s.handle("GET /core/v4/users/available", false, s.usernameAvailable)
	s.handle("GET /core/v4/users/availableExternal", false, s.emailAvailable)
	s.handle("POST /core/v4/users", false, s.createUser)
	s.handle("POST /core/v4/users/external", false, s.createUserExternal)
	s.handle("POST /core/v4/users/code", false, s.sendSignupCode)
	s.handle("PUT /core/v4/users/check", false, s.checkSignupCode)
	s.handle("POST /core/v4/addresses/setup", true, s.setupAddress)
	s.handle("POST /core/v4/keys/setup", true, s.setupKeys)
	s.handle("POST /core/v4/auth/jwt", false, s.authJoinLink)
	s.handle("POST /core/v4/validate/email", false, func(c *ctx) (J, error) {
		var req struct{ Email string }
		if err := c.body(&req); err != nil || !strings.Contains(req.Email, "@") {
			return nil, errBadInput
		}
		return J{}, nil
	})
	s.handle("POST /core/v4/validate/phone", false, func(c *ctx) (J, error) { return J{}, nil })
}

// domain is the domain of addresses created on this server.
func (c *ctx) domain() string {
	if c.s.cfg.Domain != "" {
		return c.s.cfg.Domain
	}
	host := c.r.Host
	if c.s.cfg.PublicURL != "" {
		host = strings.TrimPrefix(strings.TrimPrefix(c.s.cfg.PublicURL, "https://"), "http://")
		host = strings.SplitN(host, "/", 2)[0]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(host)
}

// addressDomain is the domain for an address a visitor creates for
// themselves. It must come from the configuration: taken from the Host
// header, a sign-up could pick any domain it likes.
func (c *ctx) addressDomain() (string, error) {
	if c.s.cfg.Domain == "" && c.s.cfg.PublicURL == "" {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue,
			"This server has no address domain. Ask the administrator to set VAULTDRIVE_DOMAIN or VAULTDRIVE_PUBLIC_URL")
	}
	return c.domain(), nil
}

func (s *Server) availableDomains(c *ctx) (J, error) {
	return J{"Domains": []string{c.domain()}}, nil
}

func (s *Server) nameTaken(name string) (bool, error) {
	var n int
	err := s.st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE name=?1`, name).Scan(&n)
	if err == nil && n == 0 {
		err = s.st.DB.QueryRow(`SELECT COUNT(*) FROM addresses WHERE email=?1`, name).Scan(&n)
	}
	return n > 0, err
}

func (s *Server) usernameAvailable(c *ctx) (J, error) {
	name := c.r.URL.Query().Get("Name")
	if local, dom, ok := strings.Cut(name, "@"); ok {
		if !strings.EqualFold(dom, c.domain()) {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This domain is not available")
		}
		name = local
	}
	// Without sign-up these checks would only tell strangers which accounts exist.
	if err := s.signupAllowed(c, name+"@"+c.domain()); err != nil {
		return nil, err
	}
	if !usernameRE.MatchString(name) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid username")
	}
	taken, err := s.nameTaken(name)
	if err == nil && !taken {
		taken, err = s.nameTaken(name + "@" + c.domain())
	}
	if err == nil && !taken {
		taken, err = s.spellingTaken(name + "@" + c.domain())
	}
	if err == nil && !taken {
		taken, err = s.nameSpellingTaken(name)
	}
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, errf(http.StatusConflict, codeUsernameTaken, "Username already used")
	}
	return J{}, nil
}

// nameSpellingTaken says whether another account's name (one that gets its
// address name@domain at its first sign-in) is another spelling of name.
func (s *Server) nameSpellingTaken(name string) (bool, error) {
	want := kt.CanonicalEmail(name + "@x")
	rows, err := s.st.DB.Query(`SELECT name FROM users WHERE name COLLATE "C" NOT ILIKE '%@%'`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return false, err
		}
		if kt.CanonicalEmail(n+"@x") == want {
			return true, nil
		}
	}
	return false, rows.Err()
}

// spellingTaken is checkAddressFree as a yes or no, outside a transaction.
func (s *Server) spellingTaken(email string) (bool, error) {
	err := s.checkAddressFree(s.st.DB, email)
	if errors.Is(err, errAddressTaken) {
		return true, nil
	}
	return false, err
}

// signupVerifiedFirst reports whether a sign-up must prove its address
// before the server says anything about it: on a server whose sign-up is
// not open, whether an address may sign up depends on who invited it (the
// operator's invitations, an organization's pending shares), and nobody may
// learn that about an address they cannot read the mail of. Without mail
// there is nothing to verify with, and no guest can sign up either.
func (s *Server) signupVerifiedFirst(c *ctx) (bool, error) {
	if !s.emailVerificationOn() {
		return false, nil
	}
	mode, err := s.signupMode(c.Context())
	return mode != SignupOpen, err
}

func (s *Server) emailAvailable(c *ctx) (J, error) {
	name := strings.TrimSpace(c.r.URL.Query().Get("Name"))
	if first, err := s.signupVerifiedFirst(c); err != nil {
		return nil, err
	} else if first {
		// The same answer for every address: the code sent next, and the
		// sign-up after it, are where an address that may not sign up is
		// refused (sendSignupCode, createUserExternal).
		if !strings.Contains(name, "@") {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid email address")
		}
		return J{}, nil
	}
	// An address a real organization shared with may become its guest.
	if host, err := s.guestHostFor(c, name); err != nil {
		return nil, err
	} else if host != "" {
		return J{}, nil
	}
	// Without sign-up these checks would only tell strangers which accounts exist.
	if err := s.signupAllowed(c, name); err != nil {
		return nil, err
	}
	if !strings.Contains(name, "@") {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid email address")
	}
	taken, err := s.nameTaken(name)
	if err == nil && !taken {
		taken, err = s.spellingTaken(name)
	}
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, errf(http.StatusConflict, codeEmailTaken, "Email address already used")
	}
	return J{}, nil
}

// srpAuth is the SRP verifier a client sends at sign-up and password change.
type srpAuth struct {
	Version   int
	ModulusID string
	Salt      string
	Verifier  string
}

func (a *srpAuth) decode() (salt, verifier []byte, err error) {
	bad := errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid SRP verifier")
	if a == nil || a.Version != 4 || a.ModulusID != srpmod.ID {
		return nil, nil, bad
	}
	salt, err1 := base64.StdEncoding.DecodeString(a.Salt)
	verifier, err2 := base64.StdEncoding.DecodeString(a.Verifier)
	if err1 != nil || err2 != nil || len(salt) != 10 || len(verifier) != 256 {
		return nil, nil, bad
	}
	return salt, verifier, nil
}

type signupRequest struct {
	Username string
	Email    string
	// Domain, sent by current web clients, asks for the address
	// Username@Domain to be created with the account, as Proton's API does.
	// Without it the client creates the address later (addresses/setup).
	Domain string
	Auth   *srpAuth
	// Token and TokenType carry a human verification token in the body;
	// for email it is "address:code" (email_verify.go).
	Token, TokenType string
}

func (s *Server) createUser(c *ctx) (J, error) {
	var req signupRequest
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !usernameRE.MatchString(req.Username) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid username")
	}
	// The account's address will be Username@domain, now or at address setup.
	if err := s.signupAllowed(c, req.Username+"@"+c.domain()); err != nil {
		return nil, err
	}
	var address string
	if req.Domain != "" {
		domain, err := c.addressDomain()
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(req.Domain, domain) {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This domain is not available")
		}
		address = req.Username + "@" + domain
	}
	return s.insertSignup(c, req.Username, address, req.Auth)
}

func (s *Server) createUserExternal(c *ctx) (J, error) {
	var req signupRequest
	if err := c.body(&req); err != nil {
		return nil, err
	}
	email := strings.TrimSpace(req.Email)
	if !strings.Contains(email, "@") || len(email) > 254 || strings.HasPrefix(strings.ToLower(email), guestPrefix) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid email address")
	}
	// Where sign-up is not open, the address is proven first, so that what
	// follows (an invitation, or none) is only told to its owner.
	first, err := s.signupVerifiedFirst(c)
	if err != nil {
		return nil, err
	}
	if first {
		if err := s.requireEmailVerification(c, email, req.Token, req.TokenType); err != nil {
			return nil, err
		}
	}
	// Someone a real organization shared with becomes its guest (org_guests.go),
	// whatever the sign-up mode: the invitation lets them in. Only with a
	// verified address, so only with mail: the guest gets what was shared
	// with that address.
	if mail := s.emailVerificationOn(); mail || !first {
		host, err := s.guestHostFor(c, email)
		if err != nil {
			return nil, err
		}
		if host != "" && !mail {
			// Open sign-up tells why at once; it must not hand the
			// invited address to whoever signs up with it unverified.
			// (Sign-up that is not open refuses it below, as any other.)
			mode, err := s.signupMode(c.Context())
			if err != nil {
				return nil, err
			}
			if mode == SignupOpen {
				return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Guest accounts need email on this server. Ask its administrator to set up mail")
			}
			host = ""
		}
		if host != "" {
			if !first {
				if err := s.requireEmailVerification(c, email, req.Token, req.TokenType); err != nil {
					return nil, err
				}
			}
			return s.signupGuest(c, host, email, req.Auth)
		}
	}
	// An address on a domain an organization claimed belongs to that
	// organization: its accounts come from the organization (members it
	// adds, its identity provider, its directory), never from sign-up.
	if _, domain, ok := cutLastAt(normEmail(email)); ok {
		if taken, err := domainClaimedByOther(c.db(), domain, ""); err != nil {
			return nil, err
		} else if taken {
			return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Accounts with addresses on this domain are created by their organization")
		}
	}
	if err := s.signupAllowed(c, email); err != nil {
		return nil, err
	}
	if !first {
		if err := s.requireEmailVerification(c, email, req.Token, req.TokenType); err != nil {
			return nil, err
		}
	}
	return s.insertSignup(c, email, email, req.Auth)
}

func (s *Server) insertSignup(c *ctx, name, email string, auth *srpAuth) (J, error) {
	salt, verifier, err := auth.decode()
	if err != nil {
		return nil, err
	}
	taken, err := s.nameTaken(name)
	if err == nil && !taken && email == "" {
		taken, err = s.nameTaken(name + "@" + c.domain())
	}
	if err == nil && !taken {
		// The address the account gets now (email) or at its first sign-in
		// (setupAddress) must not be another spelling of one in use.
		if email != "" {
			taken, err = s.spellingTaken(email)
		} else {
			taken, err = s.spellingTaken(name + "@" + c.domain())
			if err == nil && !taken {
				taken, err = s.nameSpellingTaken(name)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, errf(http.StatusConflict, codeUsernameTaken, "Username already used")
	}
	quota := s.cfg.SignupQuota
	if quota <= 0 {
		quota = defaultSignupQuota
	}
	userID := store.NewID()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created) VALUES(?,?,?,?,?,'',?,?)`,
			userID, name, strings.SplitN(name, "@", 2)[0], salt, verifier, quota, store.Now()); err != nil {
			return err
		}
		if email != "" {
			if err := s.checkAddressFree(tx, email); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO addresses(id,user_id,email,ord) VALUES(?,?,?,1)`, store.NewID(), userID, email); err != nil {
				return err
			}
		}
		// An invitation for this one address is used up (operator_signup_mode.go).
		addr := email
		if addr == "" {
			addr = name + "@" + c.domain()
		}
		_, err := tx.Exec(`DELETE FROM signup_invites WHERE pattern=?`, normEmail(addr))
		return err
	})
	if err != nil {
		if c := store.UniqueViolation(err); c == "addresses_email_key" {
			return nil, errf(http.StatusConflict, codeEmailTaken, "Email address already used")
		} else if c != "" {
			return nil, errf(http.StatusConflict, codeUsernameTaken, "Username already used")
		}
		return nil, err
	}
	uc, err := s.asUser(c, userID)
	if err != nil {
		return nil, err
	}
	return s.getUser(uc)
}

func (s *Server) setupAddress(c *ctx) (J, error) {
	var req struct{ Domain, DisplayName, Signature string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	domain, err := c.addressDomain()
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(req.Domain, domain) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This domain is not available")
	}
	var name string
	var n int
	if err := c.db().QueryRow(`SELECT name, (SELECT COUNT(*) FROM addresses WHERE user_id=?1) FROM users WHERE id=?1`, c.userID).Scan(&name, &n); err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeAlreadyExists, "The account already has an address")
	}
	addrID := store.NewID()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := s.checkAddressFree(tx, name+"@"+domain); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO addresses(id,user_id,email,ord) VALUES(?,?,?,1)`, addrID, c.userID, name+"@"+domain)
		return err
	})
	if err != nil {
		if store.IsUniqueViolation(err) {
			return nil, errf(http.StatusConflict, codeEmailTaken, "Email address already used")
		}
		return nil, err
	}
	if req.DisplayName != "" {
		if _, err := c.db().Exec(`UPDATE users SET display_name=? WHERE id=?`, req.DisplayName, c.userID); err != nil {
			return nil, err
		}
	}
	return s.addressByID(c, addrID)
}

func (s *Server) addressByID(c *ctx, id string) (J, error) {
	all, err := s.getAddresses(c)
	if err != nil {
		return nil, err
	}
	for _, a := range all["Addresses"].([]J) {
		if a["ID"] == id {
			return J{"Address": a}, nil
		}
	}
	return nil, errNotFound
}

// addressKeyInput is an address key locked with a token that is encrypted
// to the user key (the "v2" key format; the only one this server accepts).
type addressKeyInput struct {
	AddressID  string
	PrivateKey string
	Token      string
	Signature  string
	Primary    int
	// The address's signed key list with this key in it. Optional until the
	// address has one (signed_key_lists.go).
	SignedKeyList *signedKeyList
}

func parseLockedKey(armored string) (*crypto.Key, error) {
	if len(armored) > maxArmoredKeyLength {
		return nil, errBadInput
	}
	k, err := crypto.NewKeyFromArmored(armored)
	if err != nil || !k.IsPrivate() {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid private key")
	}
	if unlocked, _ := k.IsUnlocked(); unlocked {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Private keys must be locked")
	}
	return k, nil
}

func (s *Server) insertAddressKey(tx *sql.Tx, userID string, in addressKeyInput) (string, error) {
	var owner string
	if err := tx.QueryRow(`SELECT user_id FROM addresses WHERE id=?`, in.AddressID).Scan(&owner); err != nil || owner != userID {
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			return "", errf(http.StatusUnprocessableEntity, codeNotExists, "Address not found")
		}
		return "", err
	}
	if in.Token == "" || in.Signature == "" {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Address keys need a token and a signature")
	}
	k, err := parseLockedKey(in.PrivateKey)
	if err != nil {
		return "", err
	}
	pub, err := k.GetArmoredPublicKey()
	if err != nil {
		return "", errBadInput
	}
	version := keyVersion(k)
	if version == 6 {
		if err := s.requireV6Keys(tx, userID); err != nil {
			return "", err
		}
		if err := s.requireProfileKey(tx, userID, in.PrivateKey); err != nil {
			return "", err
		}
	}
	// An address has one primary key per OpenPGP version (a v4 key, and a
	// v6 key once the user opted in to post-quantum keys): the clients
	// encrypt and sign with the v4 one and, where they support it, the v6
	// one. A new primary key replaces the primary of its own version only.
	if in.Primary == 1 {
		if _, err := tx.Exec(`UPDATE address_keys SET is_primary=0 WHERE address_id=? AND key_version=?`, in.AddressID, version); err != nil {
			return "", err
		}
	} else {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM address_keys WHERE address_id=? AND key_version=?`, in.AddressID, version).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			in.Primary = 1
		}
	}
	id := store.NewID()
	_, err = tx.Exec(`INSERT INTO address_keys(id,address_id,private_key,public_key,token,signature,is_primary,key_version) VALUES(?,?,?,?,?,?,?,?)`,
		id, in.AddressID, in.PrivateKey, pub, in.Token, in.Signature, in.Primary, version)
	return id, err
}

func (s *Server) setupKeys(c *ctx) (J, error) {
	var req struct {
		PrimaryKey  string
		KeySalt     string
		AddressKeys []addressKeyInput
		// A single sign-on member's first device: the new key passphrase,
		// encrypted with the device secret (auth_devices.go).
		EncryptedSecret string
		joinRequest
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if salt, err := base64.StdEncoding.DecodeString(req.KeySalt); err != nil || len(salt) != 16 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key salt")
	}
	if k, err := parseLockedKey(req.PrimaryKey); err != nil {
		return nil, err
	} else if keyVersion(k) != 4 {
		// Post-quantum (v6) keys come after an opt-in (keys_pqc.go), never at setup.
		return nil, errV6NotEnabled()
	}
	// The organization's copy, when there is one, must be of this key.
	if req.OrgPrimaryUserKey != "" {
		if err := sameKey(req.OrgPrimaryUserKey, req.PrimaryKey); err != nil {
			return nil, err
		}
	}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM user_keys WHERE user_id=?`, c.userID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeKeysAlreadySet, "Keys are already set up")
		}
		if _, err := tx.Exec(`INSERT INTO user_keys(id,user_id,private_key,is_primary) VALUES(?,?,?,1)`, store.NewID(), c.userID, req.PrimaryKey); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET key_salt=? WHERE id=?`, req.KeySalt, c.userID); err != nil {
			return err
		}
		for _, ak := range req.AddressKeys {
			if _, err := s.insertAddressKey(tx, c.userID, ak); err != nil {
				return err
			}
		}
		if err := s.recordSetupSKLs(tx, req.AddressKeys); err != nil {
			return err
		}
		if err := setSessionDeviceSecret(tx, c.userID, c.uid, req.EncryptedSecret); err != nil {
			return err
		}
		// A user invited by email also chooses their password here.
		if joined, err := s.finishJoin(tx, c.userID, req.joinRequest); err != nil {
			return err
		} else if !joined {
			if err := s.finishSSOJoin(tx, c.userID, req.joinRequest); err != nil {
				return err
			}
		}
		// A member whose keys the organization manages ends setup with
		// its copy waiting for an administrator's browser. Without one
		// (an administrator made the account and their browser has not set
		// its keys up yet), the administrator could never relock these
		// keys: their own browser sets the keys up instead.
		return refuseUncopiedSetup(tx, c.userID)
	})
	if err != nil {
		return nil, err
	}
	return s.getUser(c)
}

// recordSetupSKLs keeps the signed key lists that came with a batch of new
// address keys: for each address, the last list sent for it, checked against
// all of the address's new keys.
func (s *Server) recordSetupSKLs(tx *sql.Tx, keys []addressKeyInput) error {
	var order []string
	lists := map[string]*signedKeyList{}
	for _, ak := range keys {
		if _, ok := lists[ak.AddressID]; !ok {
			order = append(order, ak.AddressID)
			lists[ak.AddressID] = nil
		}
		if ak.SignedKeyList != nil {
			lists[ak.AddressID] = ak.SignedKeyList
		}
	}
	for _, id := range order {
		if err := s.recordSKL(tx, id, lists[id]); err != nil {
			return err
		}
	}
	return nil
}

// refuseUncopiedSetup refuses the first keys of a member whose keys the
// organization manages unless the organization's copy waits for an
// administrator (org_unprivatizations, ready).
func refuseUncopiedSetup(q querier, userID string) error {
	var managed, ready int
	if err := q.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN p.state=? THEN 1 ELSE 0 END),0) FROM org_members m
		LEFT JOIN org_unprivatizations p ON p.member_id=m.id WHERE m.user_id=? AND m.private=0`, unprivReady, userID).Scan(&managed, &ready); err != nil {
		return err
	}
	if managed > 0 && ready == 0 {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your organization sets up your account keys. Ask your administrator")
	}
	return nil
}
