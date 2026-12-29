package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/mail"
	"github.com/naifqarni/vaultdrive/internal/store"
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
		s.exclusive(ctx, "activity-mail", func(ctx context.Context) {
			if n, err := s.SendActivityEmails(ctx); err != nil {
				s.log.Error("activity emails", "err", err)
			} else if n > 0 {
				s.log.Info("activity emails", "sent", n)
			}
		})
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
	users, err := store.ActivityMailUsers(ctx, s.st.SystemQ("activity emails"))
	if err != nil {
		return 0, err
	}
	// One user's failure (a bounced address, say) does not hold up the others.
	sent := 0
	var errs []error
	for _, p := range users {
		if ctx.Err() != nil {
			break
		}
		ok, err := s.sendActivityEmail(ctx, p.UserID, p.Mailed)
		if err != nil {
			errs = append(errs, fmt.Errorf("user %s: %w", p.UserID, err))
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
	if len(entries) == 0 {
		// Nothing to mail in what was scanned: move past it.
		_, err := store.ClaimActivityMail(ctx, s.st.SystemQ("activity emails"), userID, mailed, last, now)
		return false, err
	}
	subject, body, opts, err := s.activityEmail(userID, entries, more)
	if err != nil {
		return false, err
	}
	o, err := json.Marshal(opts)
	if err != nil {
		return false, err
	}
	// Claim the entries and queue the digest together: another instance
	// that claimed first wins, and a digest that can't be queued leaves its
	// entries unclaimed for the next round. Through the outbox, so a digest
	// the mail provider refuses is tried again.
	var id int64
	claimed := false
	err = s.st.TxContext(store.System(context.WithoutCancel(ctx), "activity emails"), func(tx *sql.Tx) error {
		var err error
		if claimed, err = store.ClaimActivityMail(context.TODO(), tx, userID, mailed, last, now); err != nil || !claimed {
			return err
		}
		id, err = store.EnqueueMail(context.TODO(), tx, store.QueuedMail{Kind: mailActivity, Recipient: addr, Subject: subject, Body: body,
			Options: string(o), Now: now})
		if err != nil {
			return fmt.Errorf("queue: %w", err)
		}
		return nil
	})
	if err != nil || !claimed {
		return false, err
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

func (s *Server) activityEmail(reader string, entries []activityRow, more bool) (subject, body string, o mail.Options, err error) {
	lang := s.userMailLang(s.st.SystemQ("activity emails"), reader)
	actors := map[string]J{}
	lines := make([]activityLine, 0, len(entries))
	for i := range entries {
		r := &entries[i]
		who := ""
		if r.Actor != "" {
			a, err := s.activityActor(actors, r.Actor)
			if err != nil {
				return "", "", o, err
			}
			who = activityName(a)
			if who == "" {
				who = "A deleted account"
				if lang == langArabic {
					who = "حساب محذوف"
				}
			}
		}
		lines = append(lines, activityLine{who: who, what: activityPhrase(lang, r, reader), at: time.Unix(r.Created, 0)})
	}
	link := ""
	if base := s.userSiteURL(context.Background(), reader); base != "" {
		link = appURLFrom(base, "drive") + "/activity"
		// Mail apps show an "unsubscribe" button for it (RFC 2369); the
		// Activity page is where these emails are turned off.
		o.ListUnsubscribe = link
	}
	subject, body = activityMail(lang, s.brand(), lines, more, link)
	return subject, body, o, nil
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
	return ""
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
