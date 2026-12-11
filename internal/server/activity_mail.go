package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// Activity emails, Nextcloud's "Send activity emails": each user picks the
// activity types to mail (activity.go) and how often, as soon as possible,
// hourly, daily or weekly. One email lists what happened since the last one.
//
// Item names are end-to-end encrypted, so unlike Nextcloud's the email can't
// say which file changed: it says who did what to a file or folder, and links
// to the Activity page, where the app decrypts the names.
//
// The mailer runs in the background (RunActivityMail). Each email moves the
// user's mailed_id with a compare-and-set before it is queued, so two server
// instances never send the same email; the outbox (mail_outbox.go) sends it
// and tries again if the mail provider fails.

const activityMailMax = 200 // entries per email; the rest follow in the next one

func batchDelay(batch int) int64 {
	switch batch {
	case batchASAP:
		return 0
	case batchDaily:
		return 24 * 3600
	case batchWeekly:
		return 7 * 24 * 3600
	}
	return 3600
}

// externalAddress reports whether mail to addr can be delivered
// (outsideAddress, with the server's public URL as its own host).
func (s *Server) externalAddress(addr string) bool {
	return s.outsideAddress(addr, s.cfg.PublicURL)
}

// RunActivityMail sends the activity emails that are due every interval until
// ctx ends. Without a mailer it does nothing.
func (s *Server) RunActivityMail(ctx context.Context, interval time.Duration) {
	if s.cfg.Mailer == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if n, err := s.SendActivityEmails(ctx); err != nil {
			s.log.Error("activity emails", "err", err)
		} else if n > 0 {
			s.log.Info("activity emails", "sent", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SendActivityEmails sends every activity email that is due and returns how
// many it sent.
func (s *Server) SendActivityEmails(ctx context.Context) (int, error) {
	if s.cfg.Mailer == nil {
		return 0, nil
	}
	type pending struct {
		user   string
		mailed int64
	}
	rows, err := s.st.SystemQ("activity emails").QueryContext(ctx, `SELECT user_id, mailed_id FROM activity_settings WHERE email_on=1`)
	if err != nil {
		return 0, err
	}
	var users []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.user, &p.mailed); err != nil {
			rows.Close()
			return 0, err
		}
		users = append(users, p)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	// One user's failure (a bounced address, say) does not hold up the others.
	sent := 0
	var errs []error
	for _, p := range users {
		if ctx.Err() != nil {
			break
		}
		ok, err := s.sendActivityEmail(ctx, p.user, p.mailed)
		if err != nil {
			errs = append(errs, fmt.Errorf("user %s: %w", p.user, err))
		} else if ok {
			sent++
		}
	}
	return sent, errors.Join(errs...)
}

func (s *Server) sendActivityEmail(ctx context.Context, userID string, mailed int64) (bool, error) {
	addr, err := s.activityEmailAddress(userID)
	if err != nil || addr == "" {
		return false, err
	}
	st, err := loadActivitySettings(s.st.SystemQ("activity emails"), userID)
	if err != nil {
		return false, err
	}
	entries, more, last, err := s.feed(feedQuery{userID: userID, after: mailed, forward: true, size: activityMailMax, email: true})
	if err != nil || last <= mailed {
		return false, err
	}
	now := s.now().Unix()
	if len(entries) > 0 && now < entries[0].Created+batchDelay(st.EmailBatch) {
		return false, nil // not due yet
	}
	// Claim the entries; another instance that got here first wins.
	res, err := s.st.SystemQ("activity emails").ExecContext(ctx, `UPDATE activity_settings SET mailed_id=?, mailed_at=? WHERE user_id=? AND mailed_id=?`,
		last, now, userID, mailed)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 || len(entries) == 0 {
		return false, err
	}
	subject, body, err := s.activityEmail(userID, entries, more)
	if err != nil {
		return false, err
	}
	// Through the outbox, so a digest the mail provider refuses is tried
	// again instead of being lost with the entries it claimed.
	id, err := s.enqueueMail(ctx, mailActivity, addr, subject, body)
	if err != nil {
		return false, fmt.Errorf("queue: %w", err)
	}
	if _, err := s.deliverMail(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// activitySentence says what an entry did, for reader, without the item's name.
func activitySentence(r *activityRow, reader string) string {
	targetIsReader := r.Target != "" && r.Target == reader
	item := "a file"
	if r.LinkType == linkFolder {
		item = "a folder"
	}
	switch r.Act {
	case actFolderCreate:
		return "created a folder"
	case actFileUpload:
		return "uploaded " + item
	case actFileEdit:
		return "changed " + item
	case actRevisionRestore:
		return "restored an earlier version of " + item
	case actRename:
		return "renamed " + item
	case actMove:
		return "moved " + item
	case actCopy:
		return "copied " + item
	case actTrash:
		return "moved " + item + " to the trash"
	case actRestore:
		return "restored " + item + " from the trash"
	case actDelete:
		return "deleted " + item + " permanently"
	case actShareInvite:
		if targetIsReader {
			return "shared " + item + " with you"
		}
		return "shared " + item + " with " + r.Detail
	case actShareJoin:
		return "joined " + item + " shared with them"
	case actShareRemove:
		if targetIsReader {
			return "removed you from " + item
		}
		return "removed " + r.Detail + " from " + item
	case actShareStop:
		return "stopped sharing " + item
	case actPublicLink:
		return "created a public link to " + item
	case actPublicLinkStop:
		return "deleted the public link to " + item
	}
	return "changed " + item
}

func (s *Server) activityEmail(reader string, entries []activityRow, more bool) (subject, body string, err error) {
	brand := s.brand()
	actors := map[string]J{}
	var b strings.Builder
	fmt.Fprintf(&b, "Here is what happened in your %s drive:\n\n", brand)
	for i := range entries {
		r := &entries[i]
		who := "Someone with a public link"
		if r.Actor != "" {
			a, err := s.activityActor(actors, r.Actor)
			if err != nil {
				return "", "", err
			}
			who = activityName(a)
		}
		at := time.Unix(r.Created, 0).UTC().Format("Jan 2, 15:04 UTC")
		fmt.Fprintf(&b, "- %s %s (%s)\n", who, activitySentence(r, reader), at)
	}
	if more {
		b.WriteString("- and more\n")
	}
	b.WriteString("\nFile and folder names are end-to-end encrypted, so they are not in this email. See them in the app:\n\n")
	if base := s.userSiteURL(context.Background(), reader); base != "" {
		fmt.Fprintf(&b, "%s/activity\n\n", appURLFrom(base, "drive"))
	}
	fmt.Fprintf(&b, "You receive this because you turned on activity emails. Change or turn them off on the Activity page, under Settings.\n")
	n := len(entries)
	subject = fmt.Sprintf("%d new activities in your %s drive", n, brand)
	if n == 1 {
		subject = fmt.Sprintf("New activity in your %s drive", brand)
	}
	return subject, b.String(), nil
}

func activityName(a J) string {
	name, _ := a["DisplayName"].(string)
	email, _ := a["Email"].(string)
	switch {
	case name != "" && email != "" && !strings.EqualFold(name, email):
		return fmt.Sprintf("%s (%s)", name, email)
	case email != "":
		return email
	case name != "":
		return name
	}
	return "A deleted account"
}

// appURLFrom is the address of a sibling web app of base: its host with the
// first label replaced, the way the apps find each other
// (drive.example.com -> account.example.com). A host with fewer than three
// labels is kept as it is.
func appURLFrom(base, app string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	labels := strings.Split(u.Hostname(), ".")
	// An IP address has no app label to swap: http://192.168.1.5 must not
	// become http://drive.168.1.5.
	if len(labels) >= 3 && net.ParseIP(u.Hostname()) == nil {
		labels[0] = app
		host := strings.Join(labels, ".")
		if p := u.Port(); p != "" {
			host += ":" + p
		}
		u.Host = host
	}
	u.Path = ""
	return strings.TrimRight(u.String(), "/")
}
