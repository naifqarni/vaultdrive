package server

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The security notice after a recovery-phrase password reset.
//
// A phrase reset sets a new password, ends every other session and removes
// the second factors (mnemonicResetPassword), so someone who found a
// written-down phrase gets past two-factor authentication. As Google,
// Microsoft and Proton do, and as NIST SP 800-63B (6.1.2.3) asks when an
// authenticator is replaced through recovery, the account's owner is told at
// once, at every address of the account and at its verified recovery email,
// so that a reset they did not make does not go unnoticed. For a member of
// an organization its administrators are told too: they can suspend the
// account and set things right.
//
// The notice is plain text and carries no secret and no link that signs in.
// It is queued after the reset is committed, in the background: nothing about
// it can hold up or fail the reset, which has already happened.
const (
	mailPhraseReset      = "recovery_phrase_reset"
	mailPhraseResetAdmin = "recovery_phrase_reset_admin"
	// phraseResetNotices is how many resets of one account are mailed per
	// limiter window; each needs the right phrase, so this only keeps a
	// repeated reset from flooding the mailboxes.
	phraseResetNotices = 5
	// phraseResetAdminsMax is the most administrators one notice goes to.
	phraseResetAdminsMax = 20
)

// phraseResetEvent is what the notice says about a reset.
type phraseResetEvent struct {
	userID, ip, client string
	when               time.Time
	factorsRemoved     bool
	// to is the account's own recipients, read before the reset.
	to []string
}

// phraseResetRecipients lists the account's addresses and its verified
// recovery email as they are before the reset. An error is logged: the
// reset goes ahead and the notice goes to what could be read.
func (s *Server) phraseResetRecipients(ctx context.Context, userID string) []string {
	to, err := memberNoticeRecipients(s.st.DB, userID)
	if err != nil {
		s.log.Error("recovery phrase reset notice: addresses", "user", userID, "err", err)
	}
	if st, err := s.loadSettings(userID); err == nil {
		email, _ := st["Email"].(map[string]any)
		addr, _ := email["Value"].(string)
		if status, _ := email["Status"].(float64); status == 1 && addr != "" {
			to = append(to, normEmail(addr))
		}
	}
	return to
}

// notifyPhraseReset sends the notices for a reset that was just committed,
// to the recipients read before it (phraseResetRecipients) and the
// organization's other administrators.
func (s *Server) notifyPhraseReset(c *ctx, factorsRemoved bool, to []string) {
	if s.cfg.Mailer == nil {
		return
	}
	key := []failLimit{{"phraseresetmail:" + c.userID, phraseResetNotices}}
	if s.limited(key) {
		s.log.Warn("recovery phrase reset notice not sent: too many resets", "user", c.userID)
		return
	}
	s.failedAll(key)
	ev := phraseResetEvent{userID: c.userID, to: to, ip: s.clientIP(c.r), when: s.now(), factorsRemoved: factorsRemoved,
		client: clientDescription(s.brand(), c.r.Header.Get("x-pm-appversion"), c.r.Header.Get("User-Agent"))}
	go s.sendPhraseResetNotices(ev)
}

func (s *Server) sendPhraseResetNotices(ev phraseResetEvent) {
	ctx := context.Background()
	db := s.st.DB
	var name string
	if err := db.QueryRowContext(ctx, `SELECT name FROM users WHERE id=?`, ev.userID).Scan(&name); err != nil {
		s.log.Error("recovery phrase reset notice", "user", ev.userID, "err", err)
		return
	}
	name = deviceLabel(publicEmail(name))
	to := ev.to
	var err error
	brand := s.brand()
	when := ev.when.UTC().Format("2 January 2006, 15:04 UTC")

	// The organization's other administrators. An account that is the
	// only administrator of its organization (as a personal account is of
	// its own) has nobody else to tell.
	var orgID, orgName string
	var admins []string
	if db.QueryRowContext(ctx, `SELECT o.id, o.name FROM org_members m JOIN organizations o ON o.id=m.org_id
		WHERE m.user_id=? AND m.state=1`, ev.userID).Scan(&orgID, &orgName) == nil {
		admins, err = queryStrings(ctx, db, `SELECT user_id FROM org_members WHERE org_id=? AND role=2 AND state=1 AND user_id<>? LIMIT ?`,
			orgID, ev.userID, phraseResetAdminsMax)
		if err != nil {
			s.log.Error("recovery phrase reset notice: administrators", "org", orgID, "err", err)
		}
	}

	subject, body := phraseResetMail(brand, name, when, ev, len(admins) > 0)
	seen := map[string]bool{}
	for _, addr := range to {
		if seen[addr] || !s.outsideAddress(addr, s.cfg.PublicURL) {
			continue
		}
		seen[addr] = true
		s.queueMail(mailPhraseReset, addr, subject, body)
	}
	subject, body = phraseResetAdminMail(brand, name, orgName, when, ev)
	for _, admin := range admins {
		addrs, err := memberNoticeRecipients(db, admin)
		if err != nil {
			s.log.Error("recovery phrase reset notice: administrator addresses", "user", admin, "err", err)
			continue
		}
		for _, addr := range addrs {
			if seen[addr] || !s.outsideAddress(addr, s.cfg.PublicURL) {
				continue
			}
			seen[addr] = true
			s.queueMail(mailPhraseResetAdmin, addr, subject, body)
		}
	}
}

// phraseResetMail is the notice to the account's owner.
func phraseResetMail(brand, account, when string, ev phraseResetEvent, member bool) (subject, body string) {
	var b strings.Builder
	fmt.Fprintf(&b, "The password of your %s account (%s) was reset with its recovery phrase on %s.\n\n", brand, account, when)
	fmt.Fprintf(&b, "From: %s\nApp: %s\n\n", ev.ip, ev.client)
	b.WriteString("Every other session of the account was signed out.")
	if ev.factorsRemoved {
		b.WriteString(" Two-factor authentication was turned off: the authenticator app, its recovery codes and the security keys were removed from the account.")
	}
	b.WriteString("\n\nIf this was you, there is nothing more to do")
	if ev.factorsRemoved {
		b.WriteString(", but turn two-factor authentication back on in your account's security settings")
	}
	b.WriteString(".\n\nIf this was not you, someone has your recovery phrase and can now sign in as you. ")
	if member {
		b.WriteString("Tell your organization's administrators or security team at once; they have been told about this reset too.")
	} else {
		b.WriteString("Contact the administrator of " + brand + " at once.")
	}
	b.WriteString(" If you can still sign in, change your password, set a new recovery phrase and turn two-factor authentication back on.\n\n")
	fmt.Fprintf(&b, "This is a security notice about your %s account. It contains no link: sign in the way you usually do.\n", brand)
	return fmt.Sprintf("Your %s password was reset with your recovery phrase", brand), b.String()
}

// phraseResetAdminMail is the notice to an administrator of the account's
// organization.
func phraseResetAdminMail(brand, account, org, when string, ev phraseResetEvent) (subject, body string) {
	if org = deviceLabel(org); org == "(no name)" {
		org = "your organization"
	} else {
		org = fmt.Sprintf("%q", org)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The password of %s, a member of %s on %s, was reset with the account's recovery phrase on %s.\n\n", account, org, brand, when)
	fmt.Fprintf(&b, "From: %s\nApp: %s\n\n", ev.ip, ev.client)
	b.WriteString("Every other session of the account was signed out.")
	if ev.factorsRemoved {
		b.WriteString(" Its two-factor authentication was turned off.")
	}
	b.WriteString("\n\nIf the member did not do this, someone has their recovery phrase and can sign in as them: suspend the account from the Users page of the organization's settings and contact the member. The reset is in the organization's audit log.\n\n")
	fmt.Fprintf(&b, "You received this because you are an administrator of %s. It contains no link.\n", org)
	return fmt.Sprintf("A member's %s password was reset with a recovery phrase", brand), b.String()
}

// clientDescription is a rough, safe-to-mail name of the app and browser that
// made a request: the app from x-pm-appversion, the browser and system from
// the User-Agent. Both are what the client says about itself.
func clientDescription(brand, appVersion, userAgent string) string {
	var parts []string
	if appVersion != "" {
		_, name := clientName(brand, appVersion)
		parts = append(parts, deviceLabel(name))
	}
	if b := browserFromUA(userAgent); b != "" {
		parts = append(parts, b)
	}
	if len(parts) == 0 {
		return "unknown"
	}
	return strings.Join(parts, ", ")
}

// browserFromUA names the browser and system of a User-Agent, as "Firefox on
// Windows", or "" when it names neither.
func browserFromUA(ua string) string {
	var browser, system string
	for _, b := range []struct{ token, name string }{
		{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"},
	} {
		if strings.Contains(ua, b.token) {
			browser = b.name
			break
		}
	}
	for _, o := range []struct{ token, name string }{
		{"Android", "Android"}, {"iPhone", "iOS"}, {"iPad", "iPadOS"}, {"Windows", "Windows"},
		{"Mac OS X", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	} {
		if strings.Contains(ua, o.token) {
			system = o.name
			break
		}
	}
	switch {
	case browser != "" && system != "":
		return browser + " on " + system
	case browser != "":
		return browser
	default:
		return system
	}
}
