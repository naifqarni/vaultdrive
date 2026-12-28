package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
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
	// Whether the address may sign up: an organization's guest, or as the
	// sign-up mode allows.
	host, err := s.guestHostFor(c, addr)
	if err != nil {
		return nil, err
	}
	allowed := host != ""
	if !allowed {
		refusal := s.signupAllowed(c, addr)
		var api *apiError
		switch {
		case refusal == nil:
			allowed = true
		case !errors.As(refusal, &api):
			return nil, refusal
		default:
			// Mail is on here, so sign-up that is not open is verified
			// first (signupVerifiedFirst); open sign-up allows every
			// address, unless its mode changed just now.
			mode, err := s.signupMode(c.Context())
			if err != nil {
				return nil, err
			}
			if mode == SignupOpen {
				return nil, refusal
			}
		}
	}
	s.failed("emailsend:"+addr, maxEmailCodeSends)
	s.failedAll(others)
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	hash := s.emailCodeHash(addr, code)
	if !allowed {
		// The same answer, and the same work, as for an address that may
		// sign up, but no mail: nobody learns from this request whether
		// the address was invited. What is stored matches no code.
		hash = make([]byte, len(hash))
		if _, err := rand.Read(hash); err != nil {
			return nil, err
		}
	}
	ctx, q, done := s.authQ(c.Context())
	defer done()
	if err := store.PutCode(ctx, q, store.CodeEmail, addr, hash, time.Now().Add(emailCodeTTL).Unix()); err != nil {
		return nil, err
	}
	if allowed {
		// Written and queued after answering, so the answer takes as long
		// either way.
		go func() {
			subject, body := signupCodeMail(s.mailLang(s.st.DB, addr, ""), s.brand(), code)
			s.queueMail(mailSignupCode, addr, subject, body)
		}()
	}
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
	// A try is counted before the code is compared, so that parallel
	// guesses can't go past the limit; a right code gives it back.
	if !s.reserve(key, maxEmailCodeTries) {
		return errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many wrong codes. Ask for a new code later")
	}
	ctx, q, done := s.authQ(context.Background())
	defer done()
	have, err := store.CodeHash(ctx, q, store.CodeEmail, addr, time.Now().Unix())
	if errors.Is(err, store.ErrNotFound) {
		return wrong
	}
	if err != nil {
		s.unreserve(key)
		return err
	}
	if !hmac.Equal(have, s.emailCodeHash(addr, code)) {
		return wrong
	}
	if spend {
		ok, err := store.SpendCode(ctx, q, store.CodeEmail, addr, have)
		if err != nil {
			s.unreserve(key)
			return err
		}
		if !ok {
			return wrong // spent meanwhile by another request
		}
	}
	s.unreserve(key)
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
