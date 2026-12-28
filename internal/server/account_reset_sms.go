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

	"github.com/naifqarni/vaultdrive/internal/sms"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Password reset by text message, and the recovery phone it needs. It works
// as the reset by email (account_reset_email.go), with the same routes,
// limits, refusals and code table (channel "sms"):
//
//   - The owner sets a recovery phone (PUT core/v4/settings/phone, with the
//     password), verifies it with a code sent to it (POST
//     core/v4/verify/phone answers 9001; the client asks for the code with
//     POST core/v4/users/code {Type: "sms"} and retries with it), then turns
//     on "Allow recovery by phone" (PUT core/v4/settings/phone/reset, with
//     the password and second factor). A new number is unverified, turns
//     the option off and voids any code sent to the old one.
//   - On a server whose operator configured a text message provider
//     (Config.SMS) and turned the option on (Config.SMSReset), GET
//     core/v4/users/reset lists "sms" for every username, and POST
//     core/v4/reset {Method: "phone"} sends a code by text message, with the
//     answer of the email channel for every username.
//   - A code is bound to the number it was sent to and redeems only for it:
//     its HMAC covers "sms:" and the number, and the row's channel.
//   - After the reset, the recovery email (if verified) and the account's
//     own addresses get the email notice, and the phone a text message.
//
// Against SMS pumping (people making the server send many paid messages to
// numbers they profit from): reset codes go only to a number the owner stored
// with the password and verified, never to a number given in the request; a
// verification code goes only to the number the signed-in owner stored, and
// only while SMS reset is on; sends are limited per account, per client
// address and per number (across accounts); reset codes and verification
// codes each get at most Config.SMSMaxPerHour messages an hour; and the
// operator may allow some countries only (Config.SMSAllowedPrefixes).
const (
	smsPasswordResetCode = "password_reset_code"
	smsPasswordResetDone = "password_reset_done"
	smsPhoneCode         = "phone_verification_code"

	// phoneResetOptInKey, in user_settings, records that the owner turned
	// on "Allow recovery by phone" with their password.
	phoneResetOptInKey = "_phoneResetOptIn"

	defaultSMSMaxPerHour = 100
	phoneCodeTTL         = 10 * time.Minute
	maxPhoneCodeSends    = 3
	maxPhoneCodeSendsIP  = 10
	// maxPhoneCodeSendsNumber limits verification codes to one number,
	// whichever accounts store it.
	maxPhoneCodeSendsNumber = 3
	maxPhoneCodeTries       = 5
)

// smsEnabled says whether this server sends text messages at all.
func (s *Server) smsEnabled() bool { return s.cfg.SMS != nil }

// smsResetEnabled says whether this server offers password reset by text
// message.
func (s *Server) smsResetEnabled() bool { return s.smsEnabled() && s.cfg.SMSReset }

// normPhone is a phone number in E.164 form, if the server may send to it.
func normPhone(raw string) (string, bool) { return sms.Normalize(raw) }

func (s *Server) phoneAllowed(phone string) bool {
	return sms.Allowed(phone, s.cfg.SMSAllowedPrefixes)
}

// resetPhoneOf returns the recovery phone an account can be reset with, or
// "" when it cannot be reset by text message.
func (s *Server) resetPhoneOf(q querier, userID string) (string, error) {
	if userID == "" || !s.smsResetEnabled() {
		return "", nil
	}
	if ok, err := s.resettable(q, userID, phoneResetOptInKey); err != nil || !ok {
		return "", err
	}
	st, _, err := storedSettings(q, userID)
	if err != nil {
		return "", err
	}
	phone, status, reset := settingPhone(st)
	if phone == "" || status != 1 || reset != 1 || !s.phoneAllowed(phone) {
		return "", nil
	}
	return phone, nil
}

// settingPhone reads Phone from the settings: the number (normalized, ""
// if none or invalid), its Status and its Reset.
func settingPhone(st J) (string, float64, float64) {
	m, _ := st["Phone"].(map[string]any)
	raw, _ := m["Value"].(string)
	status, _ := m["Status"].(float64)
	reset, _ := m["Reset"].(float64)
	phone, ok := normPhone(raw)
	if !ok {
		phone = ""
	}
	return phone, status, reset
}

// verifiedRecoveryEmail is the account's recovery email if it is verified,
// read through q (the reset's transaction).
func (s *Server) verifiedRecoveryEmail(q querier, userID string) (string, error) {
	st, _, err := storedSettings(q, userID)
	if err != nil {
		return "", err
	}
	email, _ := st["Email"].(map[string]any)
	addr, _ := email["Value"].(string)
	status, _ := email["Status"].(float64)
	if addr = normEmail(addr); status != 1 || !validEmail(addr) {
		return "", nil
	}
	return addr, nil
}

// The server's hourly budgets of text messages (store.TakeSMS). Reset
// codes and phone verification codes have separate budgets, so that
// spending one doesn't stop the other.
const (
	smsBudgetReset  = "reset"
	smsBudgetVerify = "verify"
)

func (s *Server) smsMaxPerHour() int {
	if s.cfg.SMSMaxPerHour > 0 {
		return s.cfg.SMSMaxPerHour
	}
	return defaultSMSMaxPerHour
}

// takeSMS takes one message from this hour's budget, or says it is used
// up. The budget is kept in the database, so a restart does not refill it;
// when it cannot be read, nothing is sent.
func (s *Server) takeSMS(budget string) bool {
	ctx, q, done := s.authQ(context.Background())
	defer done()
	ok, err := store.TakeSMS(ctx, q, budget, s.smsMaxPerHour(), s.now().Unix())
	if err != nil {
		s.log.Error("sms: read the hourly budget", "err", err)
		return false
	}
	if !ok {
		s.log.Warn("sms: the hourly cap is reached; no more text messages this hour", "max", s.smsMaxPerHour())
	}
	return ok
}

// sendSMS sends a text message in the background, so that how long the
// provider takes tells nothing about the account. The log never holds the
// text (it may be a code) nor the whole number.
func (s *Server) sendSMS(kind, to, text string) {
	if !s.smsEnabled() || !s.phoneAllowed(to) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*sms.Timeout)
		defer cancel()
		if err := s.cfg.SMS.Send(ctx, to, text); err != nil {
			s.log.Error("sms not sent", "kind", kind, "to", sms.Mask(to), "err", err)
			return
		}
		s.log.Info("sms sent", "kind", kind, "to", sms.Mask(to))
	}()
}

func (s *Server) phoneCodeHash(userID, phone, code string) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("phone-code\x00" + userID + "\x00" + phone + "\x00" + strings.TrimSpace(code)))
	return m.Sum(nil)
}

func (s *Server) forgetPhoneCode(userID string) {
	ctx, q, done := s.authQ(context.Background())
	defer done()
	if err := store.DeleteCode(ctx, q, store.CodePhone, userID); err != nil {
		s.log.Error("sms: forget phone code", "err", err)
	}
}

// sendPhoneCode serves POST core/v4/users/code with Type "sms": a code to
// verify the signed-in account's own recovery phone, never another number.
func (s *Server) sendPhoneCode(c *ctx, dest string) (J, error) {
	// A recovery phone is only used for password reset, so without it no
	// code is sent.
	if !s.smsResetEnabled() || s.authenticate(c) != nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Codes can only be sent to an email address")
	}
	st, err := s.loadSettings(c.userID)
	if err != nil {
		return nil, err
	}
	phone, status, _ := settingPhone(st)
	if phone != "" && status == 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your recovery phone is already verified")
	}
	if given, ok := normPhone(dest); phone == "" || !ok || given != phone {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Codes are only sent to your recovery phone. Change it under Recovery first")
	}
	if !s.phoneAllowed(phone) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This server cannot send text messages to this country")
	}
	// Per account, per client address and per number (whichever accounts
	// store it), taken at once so that parallel requests can't overrun them.
	limits := []failLimit{
		{"smssend:" + c.userID, maxPhoneCodeSends},
		{"smssend-ip:" + s.clientIP(c.r), maxPhoneCodeSendsIP},
		{"smssend-num:" + phone, maxPhoneCodeSendsNumber},
	}
	if !s.reserveAll(limits) {
		return nil, errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many codes sent. Please try again later")
	}
	if !s.takeSMS(smsBudgetVerify) {
		for _, l := range limits {
			s.unreserve(l.key)
		}
		return nil, errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many text messages were sent. Please try again later")
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	ctx, q, done := s.authQ(c.Context())
	defer done()
	if err := store.PutCode(ctx, q, store.CodePhone, c.userID, s.phoneCodeHash(c.userID, phone, code), time.Now().Add(phoneCodeTTL).Unix()); err != nil {
		return nil, err
	}
	s.sendSMS(smsPhoneCode, phone, fmt.Sprintf("Your %s code to verify your recovery phone is %s. Don't share it with anyone.", s.brand(), code))
	return J{}, nil
}

// checkPhoneCode checks a human verification token for the account's phone:
// the code, or "number:code" as the web client sends it. A right one is
// spent.
func (s *Server) checkPhoneCode(userID, phone, token string) error {
	wrong := errf(http.StatusUnprocessableEntity, codeTokenInvalid, "Invalid verification code")
	code := token
	if i := strings.LastIndexByte(token, ':'); i >= 0 {
		if p, ok := normPhone(token[:i]); !ok || p != phone {
			return wrong
		}
		code = token[i+1:]
	}
	// A try is taken before the code is compared, so that parallel guesses
	// can't go past the limit; once it is reached the code is void.
	key := "smscode:" + userID
	if !s.reserve(key, maxPhoneCodeTries) {
		s.forgetPhoneCode(userID)
		return errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many wrong codes. Ask for a new code later")
	}
	ctx, q, done := s.authQ(context.Background())
	defer done()
	want := s.phoneCodeHash(userID, phone, code)
	have, err := store.CodeHash(ctx, q, store.CodePhone, userID, time.Now().Unix())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.unreserve(key)
		return err
	}
	ok := err == nil && hmac.Equal(have, want)
	if ok {
		// Spent once: a parallel request with the same code loses.
		if ok, err = store.SpendCode(ctx, q, store.CodePhone, userID, have); err != nil {
			s.unreserve(key)
			return err
		}
	}
	if !ok {
		return wrong
	}
	s.succeeded(key)
	return nil
}

// verifyPhone serves POST core/v4/verify/phone: without a token it asks for
// human verification by text message (9001), with one it marks the
// recovery phone verified.
func (s *Server) verifyPhone(c *ctx) (J, error) {
	if !s.smsResetEnabled() {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This server cannot send text messages")
	}
	st, err := s.loadSettings(c.userID)
	if err != nil {
		return nil, err
	}
	phone, status, _ := settingPhone(st)
	if phone == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Add a recovery phone first")
	}
	if status == 1 {
		return J{}, nil
	}
	token, typ := verificationToken(c, "", "")
	if token == "" || typ != "sms" {
		hv := make([]byte, 16)
		rand.Read(hv)
		return nil, &apiError{Status: http.StatusUnprocessableEntity, Code: codeHumanVerificationRequired,
			Message: "Verify your recovery phone to continue",
			Details: J{"HumanVerificationMethods": []string{"sms"}, "HumanVerificationToken": hex.EncodeToString(hv)}}
	}
	if err := s.checkPhoneCode(c.userID, phone, token); err != nil {
		return nil, err
	}
	m, _ := st["Phone"].(map[string]any)
	m["Status"] = 1
	delete(m, "VDResetAvailable")
	return s.saveSetting(c.userID, "Phone", m)
}

// updateRecoveryPhone serves PUT core/v4/settings/phone: the number is kept
// in E.164 form, unverified. A new number turns "Allow recovery by phone"
// off and voids any code sent to the old one.
func (s *Server) updateRecoveryPhone(c *ctx) (J, error) {
	var req struct {
		srpProof
		Phone string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	phone := ""
	if strings.TrimSpace(req.Phone) != "" {
		var ok bool
		if phone, ok = normPhone(req.Phone); !ok {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid phone number. Give it with its country code, such as +966")
		}
		if !s.phoneAllowed(phone) {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This server cannot send text messages to this country")
		}
	}
	proof, err := s.requirePassword(c, req.srpProof)
	if err != nil {
		return nil, err
	}
	cur, err := s.loadSettings(c.userID)
	if err != nil {
		return nil, err
	}
	m, _ := cur["Phone"].(map[string]any)
	if m == nil {
		m = J{}
	}
	delete(m, "VDResetAvailable")
	if old, _, _ := settingPhone(cur); old != phone {
		m["Status"], m["Reset"] = 0, 0
		if _, err := c.db().Exec(`DELETE FROM password_reset_codes WHERE user_id=? AND channel=?`, c.userID, resetChannelSMS); err != nil {
			return nil, err
		}
		s.forgetPhoneCode(c.userID)
		if _, err := s.saveSetting(c.userID, phoneResetOptInKey, false); err != nil {
			return nil, err
		}
	}
	m["Value"] = nilIfEmpty(phone)
	res, err := s.saveSetting(c.userID, "Phone", m)
	if res != nil && proof != "" {
		res["ServerProof"] = proof
	}
	return res, err
}
