package kt

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// The Certificate Transparency log list (docs/key-transparency.md, "The CT
// log list").
//
// The web clients check that each epoch certificate carries SCTs from known
// CT logs, against a list compiled into the build, and turn key
// transparency off once that list is 70 days old (KT_DATA_VALIDITY_PERIOD in
// the client's constants/certificates.ts). Chrome works the same way: its CT
// checks stop when its copy of the list is over 70 days old, and its
// component updater keeps the copy fresh. The server plays that updater:
// it keeps Google's current list, signed by Google, and the patched clients
// use it when it is newer than their own. Google's signature is checked
// here and again in the browser, so the server cannot make up a list.

// CTLogListValidity is how long after its timestamp the clients use a list:
// KT_DATA_VALIDITY_PERIOD in the client.
const CTLogListValidity = 70 * 24 * time.Hour

// GoogleCTLogListKey is the key Google signs its CT log lists with
// (https://www.gstatic.com/ct/log_list/v3/log_list_pubkey.pem; RSA 4096,
// SHA-256 of the DER
// f1d8b68e50210d8e73d9a3e97f571773c52d7f28c0b1a71beee81d8562e6fd85). The
// same key is in web/scripts/key-transparency.mjs, which the tests check.
const GoogleCTLogListKey = `-----BEGIN PUBLIC KEY-----
MIICIjANBgkqhkiG9w0BAQEFAAOCAg8AMIICCgKCAgEAsu0BHGnQ++W2CTdyZyxv
HHRALOZPlnu/VMVgo2m+JZ8MNbAOH2cgXb8mvOj8flsX/qPMuKIaauO+PwROMjiq
fUpcFm80Kl7i97ZQyBDYKm3MkEYYpGN+skAR2OebX9G2DfDqFY8+jUpOOWtBNr3L
rmVcwx+FcFdMjGDlrZ5JRmoJ/SeGKiORkbbu9eY1Wd0uVhz/xI5bQb0OgII7hEj+
i/IPbJqOHgB8xQ5zWAJJ0DmG+FM6o7gk403v6W3S8qRYiR84c50KppGwe4YqSMkF
bLDleGQWLoaDSpEWtESisb4JiLaY4H+Kk0EyAhPSb+49JfUozYl+lf7iFN3qRq/S
IXXTh6z0S7Qa8EYDhKGCrpI03/+qprwy+my6fpWHi6aUIk4holUCmWvFxZDfixox
K0RlqbFDl2JXMBquwlQpm8u5wrsic1ksIv9z8x9zh4PJqNpCah0ciemI3YGRQqSe
/mRRXBiSn9YQBUPcaeqCYan+snGADFwHuXCd9xIAdFBolw9R9HTedHGUfVXPJDiF
4VusfX6BRR/qaadB+bqEArF/TzuDUr6FvOR4o8lUUxgLuZ/7HO+bHnaPFKYHHSm+
+z1lVDhhYuSZ8ax3T0C3FZpb7HMjZtpEorSV5ElKJEJwrhrBCMOD8L01EoSPrGlS
1w22i9uGHMn/uGQKo28u7AsCAwEAAQ==
-----END PUBLIC KEY-----
`

// MaxCTLogList and MaxCTLogListSignature bound what is read. Google's list
// is about 100 KiB and its signature 512 bytes.
const (
	MaxCTLogList          = 4 << 20
	MaxCTLogListSignature = 4 << 10
)

// CTLogList is what the server needs of a verified list.
type CTLogList struct {
	Version   string
	Timestamp time.Time
}

// Expires is when the clients stop using the list.
func (l CTLogList) Expires() time.Time { return l.Timestamp.Add(CTLogListValidity) }

var (
	ctLogID  = regexp.MustCompile(`^[A-Za-z0-9+/]{43}=$`)
	ctLogKey = regexp.MustCompile(`^[A-Za-z0-9+/]+=*$`)
)

// ParseCTLogListKey reads a PEM RSA public key.
func ParseCTLogListKey(pemKey string) (*rsa.PublicKey, error) {
	b, _ := pem.Decode([]byte(pemKey))
	if b == nil {
		return nil, errors.New("kt: CT log list key: not PEM")
	}
	k, err := x509.ParsePKIXPublicKey(b.Bytes)
	if err != nil {
		return nil, fmt.Errorf("kt: CT log list key: %w", err)
	}
	rk, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("kt: CT log list key: not RSA")
	}
	return rk, nil
}

// VerifyCTLogList checks a log list (log_list.json, as bytes) against its
// signature (log_list.sig: RSASSA-PKCS1-v1_5 with SHA-256, as Google signs
// it) and the shape the clients rely on, the same checks as
// web/scripts/key-transparency.mjs and the client patch make.
func VerifyCTLogList(key *rsa.PublicKey, list, sig []byte) (CTLogList, error) {
	if len(list) == 0 || len(list) > MaxCTLogList || len(sig) == 0 || len(sig) > MaxCTLogListSignature {
		return CTLogList{}, errors.New("kt: CT log list or signature empty or too large")
	}
	sum := sha256.Sum256(list)
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return CTLogList{}, errors.New("kt: CT log list: bad signature")
	}
	var v struct {
		Version   *string `json:"version"`
		Timestamp *string `json:"log_list_timestamp"`
		Operators []struct {
			Name      *string           `json:"name"`
			Logs      []json.RawMessage `json:"logs"`
			TiledLogs []json.RawMessage `json:"tiled_logs"`
		} `json:"operators"`
	}
	if err := json.Unmarshal(list, &v); err != nil {
		return CTLogList{}, fmt.Errorf("kt: CT log list: %w", err)
	}
	if v.Timestamp == nil || len(v.Operators) == 0 {
		return CTLogList{}, errors.New("kt: CT log list: not a v3 log list")
	}
	ts, err := time.Parse(time.RFC3339, *v.Timestamp)
	if err != nil {
		return CTLogList{}, errors.New("kt: CT log list: bad log_list_timestamp")
	}
	for _, op := range v.Operators {
		if op.Name == nil || op.Logs == nil || op.TiledLogs == nil {
			return CTLogList{}, errors.New("kt: CT log list: an operator without a name, logs or tiled_logs")
		}
		for _, raw := range append(append([]json.RawMessage{}, op.Logs...), op.TiledLogs...) {
			var l map[string]json.RawMessage
			var id, key string
			if err := json.Unmarshal(raw, &l); err != nil || json.Unmarshal(l["log_id"], &id) != nil || !ctLogID.MatchString(id) ||
				json.Unmarshal(l["key"], &key) != nil || !ctLogKey.MatchString(key) {
				return CTLogList{}, errors.New("kt: CT log list: a log with a malformed ID or key")
			}
			if state, ok := l["state"]; ok {
				var st map[string]json.RawMessage
				if json.Unmarshal(state, &st) != nil || st == nil {
					return CTLogList{}, errors.New("kt: CT log list: a log with a malformed state")
				}
			}
		}
	}
	out := CTLogList{Timestamp: ts.UTC()}
	if v.Version != nil {
		out.Version = *v.Version
	}
	return out, nil
}
