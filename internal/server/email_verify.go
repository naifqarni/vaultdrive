package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"
)

// Email verification at sign-up (security review item 11).
//
// With a mailer configured, creating an account for an outside email
// address (POST core/v4/users/external) needs proof that the person owns it.
// The flow is Proton's human verification by email, which its apps already
// implement:
//
//  1. Without a token, sign-up answers 9001 with HumanVerificationMethods
//     ["email"]. The app shows its "verify your email" step.
//  2. The app asks for a code: POST core/v4/users/code with
//     {Type: "email", Destination: {Address}}. The server mails a 6-digit code.
//  3. The app may check it (PUT core/v4/users/check, TokenType "email"), then
//     retries sign-up with the token "address:code", as the headers
//     x-pm-human-verification-token and -token-type, or as Token and TokenType
//     in the body.
//
// The verified address must be the one being registered. Codes last 10
// minutes, are checked against a hash kept in memory, and are spent by the
// sign-up. The email itself waits in the outbox until it is sent, and its
// text is erased from there once it is.
// Without a mailer nothing changes: codes are not checked, as before.

const (
	emailCodeTTL = 10 * time.Minute
	// maxEmailCodeSends is how many codes one address can be sent per
	// login-limit window; maxEmailCodeTries how many wrong codes it allows.
	maxEmailCodeSends = 5
	maxEmailCodeTries = 5
	// maxEmailCodeSendsIP and maxEmailCodeSendsAll cap the codes one client
	// address, and the whole server, can have mailed per window, so that
	// open sign-up cannot be used to mail many strangers.
	maxEmailCodeSendsIP  = 10
	maxEmailCodeSendsAll = 200
)

const codeHumanVerificationRequired = 9001

type emailCode struct {
	hash    []byte
	expires time.Time
}

func (s *Server) emailVerificationOn() bool { return s.cfg.Mailer != nil }

func normEmail(addr string) string { return strings.ToLower(strings.TrimSpace(addr)) }

func (s *Server) emailCodeHash(addr, code string) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("email-code\x00" + normEmail(addr) + "\x00" + strings.TrimSpace(code)))
	return m.Sum(nil)
}

// sendSignupCode serves POST core/v4/users/code.
func (s *Server) sendSignupCode(c *ctx) (J, error) {
	var req struct {
		Type        string
		Destination struct{ Address, Phone string }
	}
	if err := c.body(&req); err != nil {
		if !s.emailVerificationOn() && !s.smsEnabled() {
			return J{}, nil
		}
		return nil, err
	}
	// A code to verify the signed-in account's recovery phone
	// (account_reset_sms.go); sign-up never asks for one.
	if req.Type == "sms" {
		return s.sendPhoneCode(c, req.Destination.Phone)
	}
	if !s.emailVerificationOn() {
		return J{}, nil // nothing to send; any code is accepted
	}
	addr := normEmail(req.Destination.Address)
	host, err := s.guestHostFor(c, addr)
	if err != nil {
		return nil, err
	}
	if host == "" {
		if err := s.signupAllowed(c, addr); err != nil {
			return nil, err
		}
	}
	if req.Type != "email" || !strings.Contains(addr, "@") || len(addr) > 254 || strings.ContainsAny(addr, "\r\n") {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Codes can only be sent to an email address")
	}
	if !s.mailable(c, addr) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This address cannot receive mail")
	}
	if s.blocked("emailsend:"+addr, maxEmailCodeSends) {
		return nil, errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many codes sent to this address. Please try again later")
	}
	others := []failLimit{
		{"emailsend-ip:" + s.clientIP(c.r), maxEmailCodeSendsIP},
		{"emailsend-all", maxEmailCodeSendsAll},
	}
	if s.limited(others) {
		return nil, errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many codes sent. Please try again later")
	}
	s.failed("emailsend:"+addr, maxEmailCodeSends)
	s.failedAll(others)
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	s.mu.Lock()
	if s.emailCodes == nil {
		s.emailCodes = map[string]*emailCode{}
	}
	now := time.Now()
	for k, v := range s.emailCodes {
		if v.expires.Before(now) {
			delete(s.emailCodes, k)
		}
	}
	s.emailCodes[addr] = &emailCode{hash: s.emailCodeHash(addr, code), expires: now.Add(emailCodeTTL)}
	s.mu.Unlock()
	subject, body := signupCodeMail(s.mailLang(s.st.DB, addr, ""), s.brand(), code)
	s.queueMail(mailSignupCode, addr, subject, body)
	return J{}, nil
}

// emailToken splits an email verification token "address:code".
func emailToken(token string) (addr, code string, ok bool) {
	i := strings.LastIndexByte(token, ':')
	if i <= 0 {
		return "", "", false
	}
	return token[:i], token[i+1:], true
}

// checkEmailCode reports whether token proves ownership of addr, and spends
// the code when spend is set. Wrong codes count against the address.
func (s *Server) checkEmailCode(addr, token string, spend bool) error {
	wrong := errf(http.StatusUnprocessableEntity, codeTokenInvalid, "Invalid verification code")
	tAddr, code, ok := emailToken(token)
	if !ok || normEmail(tAddr) != normEmail(addr) {
		return wrong
	}
	addr = normEmail(addr)
	key := "emailcode:" + addr
	if s.blocked(key, maxEmailCodeTries) {
		return errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many wrong codes. Ask for a new code later")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.emailCodes[addr]
	if e == nil || e.expires.Before(time.Now()) {
		return wrong
	}
	if !hmac.Equal(e.hash, s.emailCodeHash(addr, code)) {
		s.mu.Unlock()
		s.failed(key, maxEmailCodeTries)
		s.mu.Lock()
		return wrong
	}
	if spend {
		delete(s.emailCodes, addr)
	}
	return nil
}

// verificationToken reads a human verification token from the headers the
// apps send, or from the body fields of sign-up.
func verificationToken(c *ctx, bodyToken, bodyType string) (string, string) {
	if t := c.r.Header.Get("x-pm-human-verification-token"); t != "" {
		return t, c.r.Header.Get("x-pm-human-verification-token-type")
	}
	return bodyToken, bodyType
}

// requireEmailVerification asks for, or checks, proof that the person owns
// the address being registered.
func (s *Server) requireEmailVerification(c *ctx, addr, bodyToken, bodyType string) error {
	if !s.emailVerificationOn() {
		return nil
	}
	token, typ := verificationToken(c, bodyToken, bodyType)
	if token == "" || typ != "email" {
		hv := make([]byte, 16)
		rand.Read(hv)
		return &apiError{Status: http.StatusUnprocessableEntity, Code: codeHumanVerificationRequired,
			Message: "Verify your email address to continue",
			Details: J{"HumanVerificationMethods": []string{"email"}, "HumanVerificationToken": hex.EncodeToString(hv)}}
	}
	return s.checkEmailCode(addr, token, true)
}
