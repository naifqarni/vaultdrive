package rts

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Claims is what a connection token grants: one document, at one commit, with
// the caller's Drive permissions on it. The Docs client decodes the token as a
// JWT without verifying it and reads Permissions to pick the editor's role, so
// the token is an HS256 JWT.
type Claims struct {
	VolumeID    string `json:"VolumeID"`
	LinkID      string `json:"LinkID"`
	CommitID    string `json:"CommitID"` // "" for a document without commits
	Permissions int    `json:"Permissions"`
	UserID      string `json:"UserID,omitempty"`
	ShareURLID  string `json:"ShareURLID,omitempty"` // set for a public-link visitor
	SessionUID  string `json:"UID,omitempty"`        // the session the token was issued to
	Expires     int64  `json:"exp"`
}

// CanWrite tells whether the holder may send document updates.
func (c *Claims) CanWrite() bool { return c.Permissions&2 != 0 }

// TokenTTL is how long a connection token can be used to open a connection.
// The connection itself outlives it; its rights are read again while it is
// open (Hub.Check).
const TokenTTL = 5 * time.Minute

var jwtHeader = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

// SignToken issues a connection token.
func SignToken(secret []byte, c Claims) string {
	if c.Expires == 0 {
		c.Expires = time.Now().Add(TokenTTL).Unix()
	}
	body, _ := json.Marshal(c)
	msg := jwtHeader + "." + base64.RawURLEncoding.EncodeToString(body)
	return msg + "." + base64.RawURLEncoding.EncodeToString(mac(secret, msg))
}

// VerifyToken checks a token's signature and expiry.
func VerifyToken(secret []byte, token string) (*Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != jwtHeader {
		return nil, errors.New("rts: malformed token")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac(secret, parts[0]+"."+parts[1])) {
		return nil, errors.New("rts: bad token signature")
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("rts: malformed token")
	}
	c := &Claims{}
	if err := json.Unmarshal(body, c); err != nil {
		return nil, errors.New("rts: malformed token")
	}
	if c.Expires < time.Now().Unix() {
		return nil, errors.New("rts: token expired")
	}
	return c, nil
}

func mac(secret []byte, msg string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(msg))
	return m.Sum(nil)
}
