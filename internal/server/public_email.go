package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Email codes on public links (a vaultdrive extension; Proton has no such
// feature, so these routes are our own).
//
// The owner of a public link can restrict it to a few email addresses. A
// visitor then has to prove one of them before the server answers anything
// about the link: the visitor asks for a code, the server mails it through
// the outbox, and the visitor trades the code for a grant. Only with a grant
// does /info hand out the SRP challenge and /auth the encrypted share keys.
//
// This is access control on top of the end-to-end encryption, not a
// replacement for it. The key still travels only in the link (or its custom
// password) and never reaches the server. What the check adds is that a
// forwarded or leaked link is useless to anyone who cannot read one of the
// listed mailboxes.
//
// Routes:
//
//	GET  /drive/urls/{token}/emails             the list (whoever manages the share)
//	PUT  /drive/urls/{token}/emails             {Emails: [...]}; [] lifts it
//	GET  /drive/urls/{token}/email-code         {EmailCodeRequired, Verified} for this caller
//	POST /drive/urls/{token}/email-code         {Email} -> a code by email
//	POST /drive/urls/{token}/email-code/verify  {Email, Code} -> {VerificationToken}
//
// The owner's routes go by the link's token rather than share and URL IDs
// because a client's sharing dialog holds the link itself.
//
// While a link is restricted and the caller has no grant, /info and /auth
// answer codeEmailCodeRequired with Details {EmailCodeRequired: true}. The
// grant is a bearer token: the verify call returns it and also sets it as an
// HttpOnly cookie (emailGrantCookie + token), so the web client's own
// requests carry it with no change; other clients send it in the header
// x-vd-link-verification. A grant lasts as long as a link session.
//
// A signed-in user passes without a code when one of their own addresses is
// on the list, and so does whoever manages the share.
//
// Limits: codes last 10 minutes and allow 5 wrong tries; a link and address
// get 5 codes per 15 minutes, a client address 20, a link 100. Over 24 hours
// (kept in the database, so they hold across nodes and restarts) a listed
// address is mailed at most 10 codes and may type 15 wrong ones, and a link
// mails 200 codes and takes 50 wrong codes. Only codes actually mailed, and
// wrong codes compared with a waiting code, count: requests for made-up
// addresses cannot spend a link's day. After the 50th wrong code the
// link refuses every code until its window ends or its owner saves the list
// again, and the owner is mailed once. Guessing a 6-digit code is then a
// 1-in-20,000 chance per link per day, where rotating client and listed
// addresses used to allow about 500 guesses every 15 minutes. Asking for a
// code for an address not on the list, or for one whose daily codes are
// spent, answers exactly like a real send, so the list cannot be probed, but
// nothing is mailed. Every send, refusal, success and failure goes into the
// owner's audit log.
const (
	linkCodeTTL        = 10 * time.Minute
	linkCodeMaxTries   = 5
	linkCodeSendsEmail = 5
	linkCodeSendsIP    = 20
	linkCodeSendsURL   = 100
	linkVerifyFailsIP  = 30
	// Per 24-hour window, in the database (linkDaily).
	linkCodeWindow        = 24 * time.Hour
	linkCodeDayFailsURL   = 50
	linkCodeDayFailsEmail = 15
	linkCodeDaySendsURL   = 200
	linkCodeDaySendsEmail = 10
	mailLinkCodeLocked    = "public_link_code_locked"
	maxLinkEmails         = 50
	emailGrantCookie      = "vd-link-"
	emailGrantHeader      = "x-vd-link-verification"

	// codeEmailCodeRequired is our own code, outside Proton's ranges, so a
	// client that does not know it shows the message.
	codeEmailCodeRequired = 200700
)

var errEmailCodeRequired = &apiError{Status: http.StatusUnprocessableEntity, Code: codeEmailCodeRequired,
	Message: "This link is restricted. Verify your email address to open it", Details: J{"EmailCodeRequired": true}}

func (s *Server) publicEmailRoutes() {
	s.handle("GET /drive/urls/{token}/emails", true, s.getURLEmails)
	s.handle("PUT /drive/urls/{token}/emails", true, s.setURLEmails)
	s.handle("GET /drive/urls/{token}/email-code", false, s.linkCodeStatus)
	s.handle("POST /drive/urls/{token}/email-code", false, s.sendLinkCode)
	s.handle("POST /drive/urls/{token}/email-code/verify", false, s.verifyLinkCode)
}

// urlEmails lists the addresses a link is restricted to; none means open.
func urlEmails(q querier, urlID string) ([]string, error) {
	rows, err := q.Query(`SELECT email FROM share_url_emails WHERE share_url_id=? ORDER BY email`, urlID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// urlRestricted reports whether a link takes only listed addresses. Gates
// ask restrictedQ, never the request's scope: row-level security shows the
// list through the link's organization, so a request whose scope missed it
// would see no list and let anyone through.
func urlRestricted(q querier, urlID string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM share_url_emails WHERE share_url_id=?`, urlID).Scan(&n)
	return n > 0, err
}

// restrictedQ reads whether a link the caller already resolved (u.ID, from
// its token) is restricted, whatever the request's scope.
func (s *Server) restrictedQ(c *ctx) store.Q {
	return s.st.With(store.System(c.Context(), "public link: is the link restricted"))
}

// validEmail is a loose check: one @, something on both sides, no spaces
// or line breaks, at most 254 bytes.
func validEmail(e string) bool {
	at := strings.LastIndexByte(e, '@')
	return at > 0 && at < len(e)-1 && len(e) <= 254 && !strings.ContainsAny(e, " \t\r\n,;<>\"")
}

// ownedShareURL loads the link of the path's token for whoever manages its
// share; anyone else is told it does not exist.
func (s *Server) ownedShareURL(c *ctx) (*shareURL, error) {
	u, err := s.getShareURLIn(c.db(), `u.token=?`, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if _, err := s.manageShare(c.db(), c.userID, u.ShareID); err != nil {
		return nil, errNotFound
	}
	return u, nil
}

func (s *Server) getURLEmails(c *ctx) (J, error) {
	u, err := s.ownedShareURL(c)
	if err != nil {
		return nil, err
	}
	emails, err := urlEmails(c.db(), u.ID)
	if err != nil {
		return nil, err
	}
	return J{"Emails": emails, "Available": s.cfg.Mailer != nil}, nil
}

func (s *Server) setURLEmails(c *ctx) (J, error) {
	var req struct{ Emails []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	u, err := s.ownedShareURL(c)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, e := range req.Emails {
		e = normEmail(e)
		if !validEmail(e) {
			return nil, errf(422, codeInvalidValue, "Invalid email address: "+e)
		}
		set[e] = true
	}
	if len(set) > maxLinkEmails {
		return nil, errf(422, codeInvalidValue, fmt.Sprintf("A link can be restricted to at most %d addresses", maxLinkEmails))
	}
	if len(set) > 0 && s.cfg.Mailer == nil {
		return nil, errf(422, codeNotAllowed, "Email codes need a mail server; ask your administrator to set one up")
	}
	emails := make([]string, 0, len(set))
	for e := range set {
		emails = append(emails, e)
	}
	sort.Strings(emails)
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM share_url_emails WHERE share_url_id=?`, u.ID); err != nil {
			return err
		}
		// Saving the list starts the daily code counts over, so it is how
		// the owner opens a link that too many wrong codes locked.
		if _, err := tx.Exec(`UPDATE share_urls SET code_window=0, code_sends=0, code_fails=0 WHERE id=?`, u.ID); err != nil {
			return err
		}
		now := store.Now()
		for _, e := range emails {
			if _, err := tx.Exec(`INSERT INTO share_url_emails(share_url_id,email,created) VALUES(?,?,?)`, u.ID, e, now); err != nil {
				return err
			}
		}
		if len(emails) == 0 {
			// Lifted: grants and codes have nothing left to guard.
			if _, err := tx.Exec(`DELETE FROM share_url_codes WHERE share_url_id=?`, u.ID); err != nil {
				return err
			}
			_, err := tx.Exec(`DELETE FROM share_url_grants WHERE share_url_id=?`, u.ID)
			return err
		}
		// Addresses taken off the list lose their codes, grants and open
		// sessions, and so do sessions opened before the link was
		// restricted. Such sessions stay and answer 2501, as after a
		// password change (public.go).
		in := strings.TrimSuffix(strings.Repeat("?,", len(emails)), ",")
		args := []any{u.ID}
		for _, e := range emails {
			args = append(args, e)
		}
		for _, q := range []string{
			`DELETE FROM share_url_codes WHERE share_url_id=? AND email NOT IN (` + in + `)`,
			`DELETE FROM share_url_grants WHERE share_url_id=? AND email NOT IN (` + in + `)`,
		} {
			if _, err := tx.Exec(q, args...); err != nil {
				return err
			}
		}
		// A session with no link shows to no organization, so only a system
		// scope may make one (as in public.go); u is the caller's own link.
		_, err := tx.ExecContext(store.System(c.Context(), "public link: end the sessions of a changed link"),
			`UPDATE public_sessions SET share_url_id='' WHERE share_url_id=? AND email NOT IN (`+in+`)`, args...)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.auditLink(c, u, "drive.public_link_emails_change", fmt.Sprintf("emails=%d", len(emails)))
	return J{"Emails": emails, "Available": s.cfg.Mailer != nil}, nil
}

// linkCodeStatus tells a visitor's client whether to ask for an email code
// before opening the link.
func (s *Server) linkCodeStatus(c *ctx) (J, error) {
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	restricted, err := urlRestricted(s.restrictedQ(c), u.ID)
	if err != nil {
		return nil, err
	}
	_, gateErr := s.emailGate(c, u)
	if gateErr != nil && !errors.Is(gateErr, errEmailCodeRequired) {
		return nil, gateErr
	}
	return J{"EmailCodeRequired": restricted, "Verified": restricted && gateErr == nil}, nil
}

func (s *Server) linkCodeHash(urlID, email, code string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("link-code\x00" + urlID + "\x00" + email + "\x00" + strings.TrimSpace(code)))
	return hex.EncodeToString(m.Sum(nil))
}

// auditLink records a step on a restricted link in the audit log of the
// link owner's organization (for an account the organization closed, the
// organization that closed it: linkPolicyTenant). Visitors have no account, so their events have
// no actor; the target names the link and the address typed (for the
// owner's change, the number of addresses).
func (s *Server) auditLink(c *ctx, u *shareURL, action, detail string) {
	ctx := context.WithoutCancel(c.Context())
	var tenant string
	if err := c.db().QueryRowContext(ctx, `SELECT `+linkPolicyTenant("us", "us.tenant_id")+` FROM shares sh JOIN volumes v ON v.id=sh.volume_id
		JOIN users us ON us.id=v.user_id WHERE sh.id=?`, u.ShareID).Scan(&tenant); err != nil {
		s.log.Error("audit: link tenant", "err", err, "action", action)
		return
	}
	s.appendAudit(ctx, auditRecord{tenant: tenant, user: c.userID, session: c.uid, action: action,
		target: "shareID=" + u.ShareID + ",urlID=" + u.ID + "," + detail, ip: s.clientIP(c.r)})
}

// sendLinkCode serves POST /drive/urls/{token}/email-code.
func (s *Server) sendLinkCode(c *ctx) (J, error) {
	var req struct{ Email string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	email := normEmail(req.Email)
	if !validEmail(email) {
		return nil, errf(422, codeInvalidValue, "Enter a valid email address")
	}
	emails, err := urlEmails(c.db(), u.ID)
	if err != nil {
		return nil, err
	}
	if len(emails) == 0 {
		return nil, errf(422, codeNotAllowed, "This link does not need an email code")
	}
	keys := []failLimit{
		{"linkcode:" + u.ID + ":" + email, linkCodeSendsEmail},
		{"linkcode-ip:" + s.clientIP(c.r), linkCodeSendsIP},
		{"linkcode-url:" + u.ID, linkCodeSendsURL},
	}
	tooMany := errf(422, codeTooManyAttempts, "Too many codes requested. Please try again later")
	if s.limited(keys) {
		return nil, tooMany
	}
	s.failedAll(keys)
	// The link's daily codes. Only codes mailed count, so that requests for
	// made-up addresses cannot use them up and keep the listed people from
	// getting one; but every request, listed address or not, is refused
	// once they are spent, so the refusal does not tell the list.
	if spent, err := s.linkReached(c.Context(), "share_urls", "code_sends", linkCodeDaySendsURL, `id=?`, u.ID); err != nil {
		return nil, err
	} else if spent {
		s.auditLink(c, u, "drive.public_link_code_refused", "email="+email+",reason=link_daily")
		return nil, tooMany
	}
	answer := J{"ExpiresIn": int(linkCodeTTL.Seconds())}
	listed := false
	for _, e := range emails {
		listed = listed || e == email
	}
	if !listed || !s.mailable(c, email) {
		// The same answer as a real send, so the list cannot be probed.
		s.auditLink(c, u, "drive.public_link_code_refused", "email="+email)
		return answer, nil
	}
	// The address's daily codes: past them, the same answer and no mail,
	// so the person is not flooded and the list still cannot be probed.
	if ok, _, err := s.linkDaily(c.Context(), "share_url_emails", "code_sends", linkCodeDaySendsEmail,
		`share_url_id=? AND email=?`, u.ID, email); err != nil {
		return nil, err
	} else if !ok {
		s.auditLink(c, u, "drive.public_link_code_refused", "email="+email+",reason=address_daily")
		return answer, nil
	}
	// Spent by requests at the same time: answered as sent, and not mailed.
	if ok, _, err := s.linkDaily(c.Context(), "share_urls", "code_sends", linkCodeDaySendsURL, `id=?`, u.ID); err != nil {
		return nil, err
	} else if !ok {
		s.auditLink(c, u, "drive.public_link_code_refused", "email="+email+",reason=link_daily")
		return answer, nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	if _, err := c.db().ExecContext(c.Context(), `INSERT INTO share_url_codes(share_url_id,email,code_hash,expires,tries) VALUES(?,?,?,?,0)
		ON CONFLICT(share_url_id,email) DO UPDATE SET code_hash=excluded.code_hash, expires=excluded.expires, tries=0`,
		u.ID, email, s.linkCodeHash(u.ID, email, code), s.now().Add(linkCodeTTL).Unix()); err != nil {
		return nil, err
	}
	subject, body := linkCodeMail(s.mailLang(s.st.DB, email, ""), s.brand(), code)
	s.queueMail(mailLinkCode, email, subject, body)
	s.auditLink(c, u, "drive.public_link_code_sent", "email="+email)
	return answer, nil
}

// verifyLinkCode serves POST /drive/urls/{token}/email-code/verify.
func (s *Server) verifyLinkCode(c *ctx) (J, error) {
	var req struct{ Email, Code string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	email := normEmail(req.Email)
	ipKey := []failLimit{{"linkverify-ip:" + s.clientIP(c.r), linkVerifyFailsIP}}
	if s.limited(ipKey) {
		return nil, errf(422, codeTooManyAttempts, "Too many wrong codes. Please try again later")
	}
	// A link with too many wrong codes today takes none, right or wrong.
	if locked, err := s.linkReached(c.Context(), "share_urls", "code_fails", linkCodeDayFailsURL, `id=?`, u.ID); err != nil {
		return nil, err
	} else if locked {
		return nil, errLinkCodeLocked
	}
	wrong := errf(422, codeInvalidValue, "Invalid or expired code")
	// miss answers a request that compared no code: none is waiting for
	// the address (or it is not listed), or it had its day's wrong codes.
	// Such a request cannot open the link, so it counts against the client
	// address only, not the daily caps: otherwise anyone holding the link,
	// knowing no listed address, could lock it with 50 made-up requests.
	miss := func() (J, error) {
		s.failedAll(ipKey)
		s.auditLink(c, u, "drive.public_link_code_failed", "email="+email)
		return nil, wrong
	}
	// An address that had its day's wrong codes gets no more comparisons.
	if capped, err := s.linkReached(c.Context(), "share_url_emails", "code_fails", linkCodeDayFailsEmail,
		`share_url_id=? AND email=?`, u.ID, email); err != nil {
		return nil, err
	} else if capped {
		return miss()
	}
	// Take one of the code's tries before comparing, in one statement, so
	// that guesses sent at the same time each spend a try: reading the count
	// first let a burst of parallel guesses all see it at zero.
	res, err := s.st.DB.ExecContext(c.Context(), `UPDATE share_url_codes SET tries=tries+1
		WHERE share_url_id=? AND email=? AND tries<? AND expires>=?`, u.ID, email, linkCodeMaxTries, s.now().Unix())
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		// No code, or one that expired or has no tries left.
		s.st.DB.ExecContext(c.Context(), `DELETE FROM share_url_codes WHERE share_url_id=? AND email=? AND (tries>=? OR expires<?)`,
			u.ID, email, linkCodeMaxTries, s.now().Unix())
		return miss()
	}
	// Take a wrong code of the address's and of the link's day before
	// comparing, as with the code's tries, so that guesses sent at the
	// same time cannot compare past the caps; a right code gives them back.
	ctx := c.Context()
	addrWhere, linkWhere := `share_url_id=? AND email=?`, `id=?`
	ok, addrFails, err := s.linkDaily(ctx, "share_url_emails", "code_fails", linkCodeDayFailsEmail, addrWhere, u.ID, email)
	if err != nil {
		return nil, err
	}
	if !ok {
		s.st.DB.ExecContext(ctx, `DELETE FROM share_url_codes WHERE share_url_id=? AND email=?`, u.ID, email)
		return miss()
	}
	ok, linkFails, err := s.linkDaily(ctx, "share_urls", "code_fails", linkCodeDayFailsURL, linkWhere, u.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		s.linkDailyRelease(ctx, "share_url_emails", addrWhere, u.ID, email)
		return nil, errLinkCodeLocked
	}
	release := func() {
		s.linkDailyRelease(ctx, "share_url_emails", addrWhere, u.ID, email)
		s.linkDailyRelease(ctx, "share_urls", linkWhere, u.ID)
	}
	fail := func() (J, error) {
		s.failedAll(ipKey)
		s.auditLink(c, u, "drive.public_link_code_failed", "email="+email)
		// Past the address's wrong codes today its waiting code goes, with
		// the same answer as any wrong code.
		if addrFails >= linkCodeDayFailsEmail {
			s.st.DB.ExecContext(ctx, `DELETE FROM share_url_codes WHERE share_url_id=? AND email=?`, u.ID, email)
		}
		// The link's: the one that reaches the cap locks it and tells the owner.
		if linkFails >= linkCodeDayFailsURL {
			s.auditLink(c, u, "drive.public_link_code_locked", fmt.Sprintf("fails=%d", linkFails))
			s.notifyLinkCodeLocked(c, u)
			return nil, errLinkCodeLocked
		}
		return nil, wrong
	}
	var hash string
	err = s.st.DB.QueryRowContext(ctx, `SELECT code_hash FROM share_url_codes WHERE share_url_id=? AND email=?`,
		u.ID, email).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) { // spent by a concurrent right guess
		release()
		return miss()
	}
	if err != nil {
		release()
		return nil, err
	}
	if !hmac.Equal([]byte(hash), []byte(s.linkCodeHash(u.ID, email, req.Code))) {
		return fail()
	}
	release()
	grant := newToken()
	expiresAt := s.now().Add(publicSessionTTL)
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// Spend the code; a second, concurrent use finds it gone.
		if err := changed(tx.Exec(`DELETE FROM share_url_codes WHERE share_url_id=? AND email=? AND code_hash=?`, u.ID, email, hash)); err != nil {
			return wrong
		}
		if _, err := tx.Exec(`DELETE FROM share_url_grants WHERE expires<?`, s.now().Unix()); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO share_url_grants(token_hash,share_url_id,email,expires) VALUES(?,?,?,?)`,
			hashToken(grant), u.ID, email, expiresAt.Unix())
		return err
	})
	if err != nil {
		return nil, err
	}
	http.SetCookie(c.w, &http.Cookie{Name: emailGrantCookie + u.Token, Value: grant, Path: "/", MaxAge: int(publicSessionTTL.Seconds()),
		HttpOnly: true, Secure: c.secure(), SameSite: http.SameSiteStrictMode})
	s.auditLink(c, u, "drive.public_link_code_verified", "email="+email)
	return J{"VerificationToken": grant, "Email": email, "ExpiresIn": int(publicSessionTTL.Seconds())}, nil
}

// emailGate lets a caller through to a link: always when the link is not
// restricted, otherwise with a grant for it, or as a signed-in user with a
// listed address or who manages the share. It returns the verified address
// ("" when none was needed or the caller is a user).
func (s *Server) emailGate(c *ctx, u *shareURL) (string, error) {
	restricted, err := urlRestricted(s.restrictedQ(c), u.ID)
	if err != nil || !restricted {
		return "", err
	}
	grant := c.r.Header.Get(emailGrantHeader)
	if grant == "" {
		if ck, err := c.r.Cookie(emailGrantCookie + u.Token); err == nil {
			grant = ck.Value
		}
	}
	if grant != "" {
		var email string
		err := c.db().QueryRowContext(c.Context(), `SELECT g.email FROM share_url_grants g JOIN share_url_emails e
			ON e.share_url_id=g.share_url_id AND e.email=g.email WHERE g.token_hash=? AND g.share_url_id=? AND g.expires>=?`,
			hashToken(grant), u.ID, s.now().Unix()).Scan(&email)
		if err == nil {
			return email, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	userID := c.userID
	if userID == "" && c.publicURL == "" {
		cc := &ctx{s: s, w: c.w, r: c.r}
		if s.authenticate(cc) == nil {
			userID = cc.userID
		}
	}
	if userID != "" && s.userPassesGate(c.db(), userID, u) {
		return "", nil
	}
	return "", errEmailCodeRequired
}

// userPassesGate reports whether a signed-in user may open a restricted
// link without a code: someone who manages the share, or a user holding a
// listed address that an admin did not attach without proof (unvouched).
func (s *Server) userPassesGate(q querier, userID string, u *shareURL) bool {
	if _, err := s.manageShare(q, userID, u.ShareID); err == nil {
		return true
	}
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM addresses a JOIN share_url_emails e ON e.email=LOWER(a.email)
		WHERE a.user_id=? AND e.share_url_id=? AND a.unvouched=0`, userID, u.ID).Scan(&n)
	return err == nil && n > 0
}

// addressVouched reports whether the server stands behind an address an
// organization's admin gives a member as the member's own: one on the
// server's own configured domain, which only this server hands out, or one
// on a domain the operator gave that organization (its custom domain once
// verified, or its SSO domain). Any other domain's mailbox may belong to
// someone else.
func (s *Server) addressVouched(q querier, orgID, email string) bool {
	at := strings.LastIndexByte(email, '@')
	if at < 0 {
		return false
	}
	domain := strings.ToLower(email[at+1:])
	if d := s.configuredDomain(); d != "" && domain == d {
		return true
	}
	var n int
	err := q.QueryRow(`SELECT (SELECT COUNT(*) FROM org_domains WHERE org_id=?1 AND domain=?2 AND verified<>0)
		+ (SELECT COUNT(*) FROM sso_providers WHERE org_id=?1 AND domain=?2)`, orgID, domain).Scan(&n)
	return err == nil && n > 0
}

// configuredDomain is the server's own mail domain as the operator set it
// (Domain, else PublicURL's host), never taken from a request.
func (s *Server) configuredDomain() string {
	if s.cfg.Domain != "" {
		return strings.ToLower(s.cfg.Domain)
	}
	host := strings.TrimPrefix(strings.TrimPrefix(s.cfg.PublicURL, "https://"), "http://")
	host = strings.SplitN(host, "/", 2)[0]
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(host)
}

// tokenGate is emailGate for the routes reached by a link's token: a link
// session already passed it when it was opened; anyone else is checked.
func (s *Server) tokenGate(c *ctx, u *shareURL) error {
	if c.publicURL != "" {
		return nil
	}
	_, err := s.emailGate(c, u)
	return err
}

// visitorGate is emailGate for routes a visitor's client calls with no
// sign-in of the route's own (the watermark routes): a link session of this
// link passed the gate when it was opened, and counts; so does a grant or a
// signed-in user who passes. Anyone else is asked for a code.
func (s *Server) visitorGate(c *ctx, u *shareURL) error {
	restricted, err := urlRestricted(s.restrictedQ(c), u.ID)
	if err != nil || !restricted {
		return err
	}
	if uid := c.r.Header.Get("x-pm-uid"); uid != "" {
		var accessHash string
		var expires int64
		err := s.st.DB.QueryRowContext(c.Context(), `SELECT access_hash, expires FROM public_sessions WHERE uid=? AND share_url_id=?`,
			uid, u.ID).Scan(&accessHash, &expires)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		token, _ := strings.CutPrefix(c.r.Header.Get("Authorization"), "Bearer ")
		if err == nil && hmac.Equal([]byte(accessHash), []byte(hashToken(token))) && expires >= store.Now() {
			return nil
		}
	}
	_, err = s.emailGate(c, u)
	return err
}

var errLinkCodeLocked = errf(422, codeTooManyAttempts,
	"This link takes no more codes today: too many wrong codes were typed. Ask the person who shared it to share it again")

// linkDaily adds one to a 24-hour counter (column col, with code_window,
// of the rows of table that where selects) unless it has reached limit. It
// reports whether it did and the count after. A window older than 24 hours
// starts over, with the row's other counter. No row (an address not on the
// list) counts as added, with 0.
func (s *Server) linkDaily(ctx context.Context, table, col string, limit int, where string, args ...any) (bool, int, error) {
	now := s.now().Unix()
	cut := now - int64(linkCodeWindow/time.Second)
	other := "code_fails"
	if col == "code_fails" {
		other = "code_sends"
	}
	var n int
	err := s.st.DB.QueryRowContext(ctx, `UPDATE `+table+` SET
		`+col+`=CASE WHEN code_window<=? THEN 1 ELSE `+col+`+1 END,
		`+other+`=CASE WHEN code_window<=? THEN 0 ELSE `+other+` END,
		code_window=CASE WHEN code_window<=? THEN ? ELSE code_window END
		WHERE `+where+` AND (code_window<=? OR `+col+`<?) RETURNING `+col,
		append([]any{cut, cut, cut, now}, append(args, cut, limit)...)...).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		var exists int
		if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE `+where, args...).Scan(&exists); err != nil {
			return false, 0, err
		}
		return exists == 0, 0, nil
	}
	return err == nil, n, err
}

// linkDailyRelease gives back a wrong code that linkDaily took for a code
// that turned out right.
func (s *Server) linkDailyRelease(ctx context.Context, table, where string, args ...any) {
	if _, err := s.st.DB.ExecContext(ctx, `UPDATE `+table+` SET code_fails=code_fails-1 WHERE `+where+` AND code_fails>0`, args...); err != nil {
		s.log.Warn("public link: daily wrong codes", "err", err)
	}
}

// linkReached reports whether the row of table that where selects (a link,
// or a link's listed address) has counted limit in column col (code_fails or
// code_sends) in its current window. No row has not.
func (s *Server) linkReached(ctx context.Context, table, col string, limit int, where string, args ...any) (bool, error) {
	var window int64
	var fails int
	err := s.st.DB.QueryRowContext(ctx, `SELECT code_window, `+col+` FROM `+table+` WHERE `+where, args...).Scan(&window, &fails)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return fails >= limit && window > s.now().Add(-linkCodeWindow).Unix(), nil
}

// notifyLinkCodeLocked mails the owner of the link's volume, at their
// addresses and verified recovery email, that it took too many wrong codes.
// It is sent once per lock, in the background, and never fails the request.
func (s *Server) notifyLinkCodeLocked(c *ctx, u *shareURL) {
	if s.cfg.Mailer == nil {
		return
	}
	go func() {
		ctx := context.Background()
		var owner string
		if err := s.st.SystemQ("public link: the owner to tell about a locked link").QueryRowContext(ctx,
			`SELECT user_id FROM volumes WHERE id=?`, u.VolumeID).Scan(&owner); err != nil {
			s.log.Error("locked link notice: owner", "url", u.ID, "err", err)
			return
		}
		subject, body := linkCodeLockedMail(s.userMailLang(s.st.DB, owner), s.brand(), linkCodeDayFailsURL)
		seen := map[string]bool{}
		for _, addr := range s.phraseResetRecipients(ctx, owner) {
			if seen[addr] || !s.outsideAddress(addr, s.cfg.PublicURL) {
				continue
			}
			seen[addr] = true
			s.queueMail(mailLinkCodeLocked, addr, subject, body)
		}
	}()
}
