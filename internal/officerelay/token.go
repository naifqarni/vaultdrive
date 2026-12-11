package officerelay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Claims is what a connection token grants: one file, with or without the
// right to change it. The token is an HS256 JWT so that the browser can read
// its claims, though it has no need to.
type Claims struct {
	VolumeID string `json:"VolumeID"`
	LinkID   string `json:"LinkID"`
	UserID   string `json:"UserID"`
	// SessionUID is the session the token was issued to: the connection ends
	// with it.
	SessionUID string `json:"UID"`
	Write      bool   `json:"Write"`
	Name       string `json:"Name"`
	Expires    int64  `json:"exp"`
}

// TokenTTL is how long a token can be used to open a connection. The
// connection itself outlives it.
const TokenTTL = 5 * time.Minute

var jwtHeader = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

// SignToken issues a connection token, valid for TokenTTL unless c.Expires
// is set.
func SignToken(secret []byte, c Claims) string {
	if c.Expires == 0 {
		c.Expires = time.Now().Add(TokenTTL).Unix()
	}
	body, _ := json.Marshal(c)
	msg := jwtHeader + "." + base64.RawURLEncoding.EncodeToString(body)
	return msg + "." + base64.RawURLEncoding.EncodeToString(mac(secret, msg))
}

var errToken = errors.New("officerelay: invalid token")

// VerifyToken checks a token's signature and expiry.
func VerifyToken(secret []byte, token string) (*Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != jwtHeader {
		return nil, errToken
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac(secret, parts[0]+"."+parts[1])) {
		return nil, errToken
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errToken
	}
	c := &Claims{}
	if err := json.Unmarshal(body, c); err != nil || c.VolumeID == "" || c.LinkID == "" {
		return nil, errToken
	}
	if c.Expires < time.Now().Unix() {
		return nil, errToken
	}
	return c, nil
}

func mac(secret []byte, msg string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(msg))
	return m.Sum(nil)
}
