package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Post-quantum key profiles (docs/crypto-cnsa.md).
//
// Every key the web apps make (user, address, share, folder and file keys)
// is a v6 post-quantum OpenPGP key. Which algorithms it uses is a switch:
//
//   - "standard": Proton's own profile, ML-DSA-65 + Ed25519 signing and
//     ML-KEM-768 + X25519 encryption (RFC 9980).
//   - "cnsa": the CNSA 2.0 strength profile, ML-DSA-87 + ECDSA P-521 signing
//     and ML-KEM-1024 + ECDH P-521 encryption
//     (draft-ietf-openpgp-nist-bp-comp, algorithms 42 and 38).
//
// The server sets the default (VAULTDRIVE_CRYPTO_PROFILE); an organization's
// administrators may choose one for their organization. The client asks
// GET /core/v4/crypto/profile before it makes keys
// (web/pqc/cryptoProfile.ts). The profile only decides what new keys are:
// keys and data of the other profile keep working, so it can be switched
// back and forth to compare the two.

const (
	CryptoProfileStandard = "standard"
	CryptoProfileCNSA     = "cnsa"
)

// ValidCryptoProfile reports whether p names a profile.
func ValidCryptoProfile(p string) bool {
	return p == CryptoProfileStandard || p == CryptoProfileCNSA
}

// profileAlgorithms are the OpenPGP algorithms of a profile's keys.
type profileAlgorithms struct {
	Signing, Encryption int
}

var cryptoProfiles = map[string]profileAlgorithms{
	CryptoProfileStandard: {cryptocompat.AlgoMLDSA65Ed25519, cryptocompat.AlgoMLKEM768X25519},
	CryptoProfileCNSA:     {cryptocompat.AlgoMLDSA87P521, cryptocompat.AlgoMLKEM1024P521},
}

// keyProfile names the profile a key belongs to, or "" for any other key.
func keyProfile(info cryptocompat.KeyInfo) string {
	for name, a := range cryptoProfiles {
		if info.PrimaryAlgorithm != a.Signing || len(info.SubkeyAlgorithms) == 0 {
			continue
		}
		all := true
		for _, sub := range info.SubkeyAlgorithms {
			all = all && sub == a.Encryption
		}
		if all {
			return name
		}
	}
	return ""
}

func (s *Server) serverCryptoProfile() string {
	if ValidCryptoProfile(s.cfg.CryptoProfile) {
		return s.cfg.CryptoProfile
	}
	return CryptoProfileStandard
}

// orgCryptoProfile is an organization's own choice, or "" to follow the server.
func orgCryptoProfile(q querier, orgID string) (string, error) {
	if orgID == "" {
		return "", nil
	}
	p, err := store.OrgCryptoProfile(context.TODO(), q, orgID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return p, err
}

// effectiveCryptoProfile is the profile for keys made in tenant orgID: the
// organization's choice, else the server's.
func (s *Server) effectiveCryptoProfile(q querier, orgID string) (profile, source string, err error) {
	p, err := orgCryptoProfile(q, orgID)
	if err != nil {
		return "", "", err
	}
	// A choice weaker than the server's (stored before the server's profile
	// was raised) no longer counts.
	if ValidCryptoProfile(p) && profileStrength[p] >= profileStrength[s.serverCryptoProfile()] {
		return p, "organization", nil
	}
	return s.serverCryptoProfile(), "server", nil
}

// userOrgID is the organization a user is a member of, or "".
func userOrgID(q querier, userID string) (string, error) {
	orgID, err := store.MembershipOrg(context.TODO(), q, userID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return orgID, err
}

func (s *Server) cryptoProfileRoutes() {
	// Anyone may ask: a signed-in user gets their organization's profile, a
	// visitor of a public link the profile of the link's owner (anonymous
	// uploads make folder and file keys too), anyone else the server's.
	s.handle("GET /core/v4/crypto/profile", false, s.getCryptoProfile)
	s.handle("PUT /core/v4/crypto/profile", true, s.setCryptoProfile)
}

func profileJSON(profile, source, server string) J {
	a := cryptoProfiles[profile]
	return J{"Profile": profile, "Source": source, "ServerProfile": server,
		"SigningAlgorithm": a.Signing, "EncryptionAlgorithm": a.Encryption}
}

// callerTenant is the organization whose profile applies to the keys a
// request makes: the caller's own, or for a visitor of a public link the
// link owner's.
func (s *Server) callerTenant(c *ctx) (string, error) {
	tenant := ""
	var err error
	switch {
	case c.publicURL != "":
		var volumeOrg, owner string
		volumeOrg, owner, err = store.PublicLinkVolumeOwner(context.TODO(), s.st.SystemQ("crypto profile: public link owner"), c.publicURL)
		if errors.Is(err, store.ErrNotFound) {
			return "", nil // a link gone meanwhile: the server's profile
		}
		tenant = volumeOrg
		if err == nil && tenant == "" {
			tenant, err = userOrgID(s.st.DB, owner)
		}
	case c.userID != "":
		tenant, err = userOrgID(s.st.DB, c.userID)
	}
	return tenant, err
}

// getCryptoProfile serves GET /core/v4/crypto/profile.
func (s *Server) getCryptoProfile(c *ctx) (J, error) {
	tenant := ""
	if c.r.Header.Get("x-pm-uid") != "" && s.authenticateAny(c) == nil {
		var err error
		if tenant, err = s.callerTenant(c); err != nil {
			return nil, err
		}
	}
	p, source, err := s.effectiveCryptoProfile(s.st.DB, tenant)
	if err != nil {
		return nil, err
	}
	return profileJSON(p, source, s.serverCryptoProfile()), nil
}

// profileStrength orders the profiles: a key of a stronger profile is
// welcome where a weaker one is asked for, never the other way round.
var profileStrength = map[string]int{CryptoProfileStandard: 1, CryptoProfileCNSA: 2}

// requireDriveKeys checks new share, folder and file keys against the
// caller's profile (callerTenant): no key may be weaker than the profile.
//
//   - Under "cnsa" every key must be a CNSA key. Clients that only make v4
//     keys cannot create anything there, which is the point of the profile.
//   - Under "standard" a v6 key must be a post-quantum key of either
//     profile. v4 keys are still taken, as Proton's mobile and desktop
//     clients make them.
//
// Keys that already exist are never checked: data of the other profile
// keeps working.
func (s *Server) requireDriveKeys(c *ctx, armoredKeys ...string) error {
	return s.requireDriveKeysIn(c, "", armoredKeys...)
}

// volumeProfileTenant is the organization a volume belongs to: its own for a
// shared drive, else its owner's.
func volumeProfileTenant(q querier, volumeID string) (string, error) {
	// A volume that can't be read is refused: its profile can't be known,
	// and the caller's alone may be the weaker one.
	org, owner, err := store.VolumeOrgOwner(context.TODO(), q, volumeID)
	if errors.Is(err, store.ErrNotFound) {
		return "", errNotFound
	}
	if err != nil || org != "" {
		return org, err
	}
	return userOrgID(q, owner)
}

// requireDriveKeysIn is requireDriveKeys for keys that land in an existing
// volume: the stronger of the caller's profile and the volume's applies, so
// that a member of another organization who may write to a CNSA
// organization's share cannot put weaker keys there.
func (s *Server) requireDriveKeysIn(c *ctx, volumeID string, armoredKeys ...string) error {
	want, err := s.driveProfileIn(c, volumeID)
	if err != nil {
		return err
	}
	for _, armored := range armoredKeys {
		if !driveKeyMeets(want, armored) {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed,
				"New keys must use the "+want+" post-quantum profile")
		}
	}
	return nil
}

// driveProfileIn is the profile keys must meet when the caller puts them in
// a volume: the stronger of the caller's and the volume's ("" for a volume
// that is being created).
func (s *Server) driveProfileIn(c *ctx, volumeID string) (string, error) {
	tenant, err := s.callerTenant(c)
	if err != nil {
		return "", err
	}
	want, _, err := s.effectiveCryptoProfile(s.st.DB, tenant)
	if err != nil {
		return "", err
	}
	if volumeID != "" {
		// Every caller has passed the access check on volumeID, so the
		// request's own scope reaches it.
		vt, err := volumeProfileTenant(c.db(), volumeID)
		if err != nil {
			return "", err
		}
		if vt != tenant {
			vp, _, err := s.effectiveCryptoProfile(s.st.DB, vt)
			if err != nil {
				return "", err
			}
			if profileStrength[vp] > profileStrength[want] {
				want = vp
			}
		}
	}
	return want, nil
}

// driveKeyMeets reports whether a share, folder or file key is at least as
// strong as the profile asks. A v4 key, or one that does not parse, only
// meets "standard".
func driveKeyMeets(want, armored string) bool {
	info, err := cryptocompat.InspectKey(armored)
	if err != nil || info.Version != 6 {
		return want == CryptoProfileStandard
	}
	return profileStrength[keyProfile(info)] >= profileStrength[want]
}

// setCryptoProfile serves PUT /core/v4/crypto/profile {Profile}, for
// organization administrators: "standard" or "cnsa" for the organization's
// new keys, or "" to follow the server again.
func (s *Server) setCryptoProfile(c *ctx) (J, error) {
	var body struct{ Profile string }
	if err := c.body(&body); err != nil {
		return nil, err
	}
	if body.Profile != "" && !ValidCryptoProfile(body.Profile) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Profile must be standard, cnsa or empty")
	}
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	// The server's profile is a floor: an organization may choose a stronger
	// one, not a weaker one.
	if body.Profile != "" && profileStrength[body.Profile] < profileStrength[s.serverCryptoProfile()] {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"This server requires the "+s.serverCryptoProfile()+" profile or stronger")
	}
	if err := store.SetOrgCryptoProfile(context.TODO(), s.st.DB, org.id, body.Profile); err != nil {
		return nil, err
	}
	p, source, err := s.effectiveCryptoProfile(s.st.DB, org.id)
	if err != nil {
		return nil, err
	}
	return profileJSON(p, source, s.serverCryptoProfile()), nil
}
