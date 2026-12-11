package server

import (
	"net/http"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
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
	var p string
	err := q.QueryRow(`SELECT crypto_profile FROM organizations WHERE id=?`, orgID).Scan(&p)
	if err != nil {
		return "", ignoreNoRows(err)
	}
	return p, nil
}

// effectiveCryptoProfile is the profile for keys made in tenant orgID: the
// organization's choice, else the server's.
func (s *Server) effectiveCryptoProfile(q querier, orgID string) (profile, source string, err error) {
	p, err := orgCryptoProfile(q, orgID)
	if err != nil {
		return "", "", err
	}
	if ValidCryptoProfile(p) {
		return p, "organization", nil
	}
	return s.serverCryptoProfile(), "server", nil
}

// userOrgID is the organization a user is a member of, or "".
func userOrgID(q querier, userID string) (string, error) {
	var orgID string
	err := q.QueryRow(`SELECT org_id FROM org_members WHERE user_id=?`, userID).Scan(&orgID)
	return orgID, ignoreNoRows(err)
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

// getCryptoProfile serves GET /core/v4/crypto/profile.
func (s *Server) getCryptoProfile(c *ctx) (J, error) {
	tenant := ""
	if c.r.Header.Get("x-pm-uid") != "" && s.authenticateAny(c) == nil {
		var err error
		switch {
		case c.publicURL != "":
			var volumeOrg, owner string
			err = s.st.DB.QueryRow(`SELECT v.org_id, v.user_id FROM share_urls u JOIN shares s ON s.id=u.share_id
				JOIN volumes v ON v.id=s.volume_id WHERE u.id=?`, c.publicURL).Scan(&volumeOrg, &owner)
			tenant = volumeOrg
			if err == nil && tenant == "" {
				tenant, err = userOrgID(s.st.DB, owner)
			}
		case c.userID != "":
			tenant, err = userOrgID(s.st.DB, c.userID)
		}
		if err := ignoreNoRows(err); err != nil {
			return nil, err
		}
	}
	p, source, err := s.effectiveCryptoProfile(s.st.DB, tenant)
	if err != nil {
		return nil, err
	}
	return profileJSON(p, source, s.serverCryptoProfile()), nil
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
	if _, err := s.st.DB.Exec(`UPDATE organizations SET crypto_profile=? WHERE id=?`, body.Profile, org.id); err != nil {
		return nil, err
	}
	p, source, err := s.effectiveCryptoProfile(s.st.DB, org.id)
	if err != nil {
		return nil, err
	}
	return profileJSON(p, source, s.serverCryptoProfile()), nil
}
