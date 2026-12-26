package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/naifqarni/vaultdrive/internal/mail"
)

func ignoreNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// The mail outbox (docs/system-map.md, rule 5).
//
// Every email the server sends for a user goes through here: invitations
// to a share and to an organization, sign-up verification codes, activity
// digests and calendar invitations to people outside the server
// (mail_send.go; those rows carry a complete message in the mime column).
// queueMail stores the message and tries to send it at
// once, in the background, so the request that caused it is not held up. A
// message the mail provider did not take stays in the outbox, and the worker
// (RunMail) tries it again, a few times, with growing pauses.
//
// A row is claimed before it is sent, by moving its next_try ahead with a
// compare-and-set on its attempt count, so two nodes, or the immediate try
// and the worker, never send the same message twice. A node that dies
// between claiming and sending leaves the row to be tried again when the
// claim runs out.
//
// Operator alerts (operator_monitor.go) are not queued: they report trouble, the
// database's included, and must not depend on it.
const (
	mailWaiting = 0
	mailSent    = 1
	mailGaveUp  = 2

	// mailClaim is how long a claimed message is left to the node that
	// claimed it.
	mailClaim = 2 * time.Minute
	// mailKeep is how long finished rows are kept for the operator to see
	// what was sent: without their bodies once sent, with them once given
	// up, so the operator can send a failed message again (operator_mail.go).
	mailKeep = 7 * 24 * time.Hour
	// mailBatch is how many messages one worker run takes.
	mailBatch = 50
)

// mailRetry is the pause before each further attempt; a message that fails
// once more after the last pause is given up.
var mailRetry = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// Message kinds, as stored in mail_outbox.kind.
const (
	mailShareInvite    = "share_invitation"
	mailExternalInvite = "share_invitation_external"
	mailOrgInvite      = "organization_invitation"
	mailSignupCode     = "signup_code"
	mailActivity       = "activity_digest"
	mailCalendar       = "calendar_invitation"
	mailCalendarShare  = "calendar_share_invitation"
	mailCalendarHeld   = "calendar_invitation_waiting"
	mailLinkCode       = "public_link_code"
	mailOrgDeletion    = "organization_deletion"
	mailDeviceAdmin    = "device_admin_reset"
	mailAdminSignIn    = "admin_sign_in_as_member"
	mailForgotUsername = "forgot_username"
)

// queueMail stores a message and sends it in the background. A failure to
// store it is logged and never fails the request: what the email announces
// already happened.
func (s *Server) queueMail(kind, to, subject, body string) {
	s.queueMailOK(kind, to, subject, body)
}

// queueMailOK is queueMail, reporting whether the message was queued.
func (s *Server) queueMailOK(kind, to, subject, body string) bool {
	id, err := s.enqueueMail(context.Background(), kind, to, subject, body)
	if err != nil {
		s.log.Error("mail not queued", "kind", kind, "err", err)
		return false
	}
	go func() {
		if _, err := s.deliverMail(context.Background(), id); err != nil {
			s.log.Error("mail outbox", "id", id, "err", err)
		}
	}()
	return true
}

// enqueueMail stores a message for the worker and returns its ID.
func (s *Server) enqueueMail(ctx context.Context, kind, to, subject, body string) (int64, error) {
	now := s.now().Unix()
	var id int64
	err := s.st.DB.QueryRowContext(ctx, `INSERT INTO mail_outbox(kind,recipient,subject,body,next_try,created) VALUES(?,?,?,?,?,?) RETURNING id`,
		kind, to, subject, body, now, now).Scan(&id)
	return id, err
}

// enqueueMailWith stores a message with header options (mail.Options) for
// the worker and returns its ID.
func (s *Server) enqueueMailWith(ctx context.Context, kind, to, subject, body string, o mail.Options) (int64, error) {
	opts, err := json.Marshal(o)
	if err != nil {
		return 0, err
	}
	now := s.now().Unix()
	var id int64
	err = s.st.DB.QueryRowContext(ctx, `INSERT INTO mail_outbox(kind,recipient,subject,body,options,next_try,created) VALUES(?,?,?,?,?,?,?) RETURNING id`,
		kind, to, subject, body, string(opts), now, now).Scan(&id)
	return id, err
}

// enqueueMailTx stores a message in tx, so that it is sent if and only if
// the change it announces is committed. Deliver the returned IDs after the
// commit (deliverSoon); the worker sends them otherwise.
func (s *Server) enqueueMailTx(tx *sql.Tx, kind, to, subject, body string) (int64, error) {
	now := s.now().Unix()
	var id int64
	err := tx.QueryRow(`INSERT INTO mail_outbox(kind,recipient,subject,body,next_try,created) VALUES(?,?,?,?,?,?) RETURNING id`,
		kind, to, subject, body, now, now).Scan(&id)
	return id, err
}

// deliverSoon sends stored messages in the background.
func (s *Server) deliverSoon(ids []int64) {
	for _, id := range ids {
		go func() {
			if _, err := s.deliverMail(context.Background(), id); err != nil {
				s.log.Error("mail outbox", "id", id, "err", err)
			}
		}()
	}
}

// enqueueRawMail stores a complete message (headers and MIME body) for the
// worker and returns its ID. subject is kept for the operator's view only.
func (s *Server) enqueueRawMail(ctx context.Context, kind, to, subject string, msg []byte) (int64, error) {
	now := s.now().Unix()
	var id int64
	err := s.st.DB.QueryRowContext(ctx, `INSERT INTO mail_outbox(kind,recipient,subject,body,mime,next_try,created) VALUES(?,?,?,'',?,?,?) RETURNING id`,
		kind, to, subject, msg, now, now).Scan(&id)
	return id, err
}

// sendQueued sends one stored message, complete or plain, with its header
// options (JSON of mail.Options) when the mailer takes them.
func sendQueued(ctx context.Context, m mail.Sender, to, subject, body string, raw []byte, opts string) error {
	if len(raw) == 0 {
		var o mail.Options
		if opts != "" {
			if err := json.Unmarshal([]byte(opts), &o); err != nil {
				return err
			}
		}
		if ws, ok := m.(mail.OptionsSender); ok && o != (mail.Options{}) {
			return ws.SendWith(ctx, to, subject, body, o)
		}
		return m.Send(ctx, to, subject, body)
	}
	rs, ok := m.(mail.RawSender)
	if !ok {
		return errors.New("the mailer cannot send complete messages")
	}
	return rs.SendRaw(ctx, to, raw)
}

// deliverMail claims one waiting message and sends it. It reports whether
// the message was sent; a message that is not due, already claimed or
// finished is left alone.
func (s *Server) deliverMail(ctx context.Context, id int64) (bool, error) {
	m := s.cfg.Mailer
	if m == nil {
		return false, nil
	}
	var kind, to, subject, body, opts string
	var raw []byte
	var attempts int
	var nextTry int64
	err := s.st.DB.QueryRowContext(ctx, `SELECT kind, recipient, subject, body, mime, options, attempts, next_try FROM mail_outbox WHERE id=? AND state=?`,
		id, mailWaiting).Scan(&kind, &to, &subject, &body, &raw, &opts, &attempts, &nextTry)
	if err != nil {
		return false, ignoreNoRows(err)
	}
	now := s.now()
	if nextTry > now.Unix() {
		return false, nil
	}
	res, err := s.st.DB.ExecContext(ctx, `UPDATE mail_outbox SET attempts=attempts+1, next_try=? WHERE id=? AND state=? AND attempts=?`,
		now.Add(mailClaim).Unix(), id, mailWaiting, attempts)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err // another node has it
	}
	sendErr := sendQueued(ctx, m, to, subject, body, raw, opts)
	if sendErr == nil {
		s.m.mail.With(kind, "sent").Inc()
		_, err := s.st.DB.ExecContext(ctx, `UPDATE mail_outbox SET state=?, body='', mime=NULL, last_error='', finished=? WHERE id=?`, mailSent, s.now().Unix(), id)
		return true, err
	}
	msg := sendErr.Error()
	if len(msg) > 300 {
		msg = msg[:300]
	}
	if attempts >= len(mailRetry) {
		s.m.mail.With(kind, "gave_up").Inc()
		s.log.Error("email given up", "kind", kind, "attempts", attempts+1, "err", sendErr)
		// The text stays, for mailKeep, so the operator can try again
		// once the provider is fixed (operator_mail.go).
		// Not a short-lived code, which has expired by then (mailSecretSubject).
		q := `UPDATE mail_outbox SET state=?, last_error=?, finished=? WHERE id=?`
		if mailSecretSubject[kind] {
			q = `UPDATE mail_outbox SET state=?, body='', mime=NULL, last_error=?, finished=? WHERE id=?`
		}
		_, err := s.st.DB.ExecContext(ctx, q, mailGaveUp, msg, s.now().Unix(), id)
		return false, err
	}
	s.m.mail.With(kind, "retry").Inc()
	s.log.Warn("email not sent, will try again", "kind", kind, "attempt", attempts+1, "err", sendErr)
	_, err = s.st.DB.ExecContext(ctx, `UPDATE mail_outbox SET next_try=?, last_error=? WHERE id=?`, s.now().Add(mailRetry[attempts]).Unix(), msg, id)
	return false, err
}

// SendQueuedMail sends the waiting messages that are due and removes
// finished rows older than mailKeep. It returns how many it sent.
func (s *Server) SendQueuedMail(ctx context.Context) (int, error) {
	if s.cfg.Mailer == nil {
		return 0, nil
	}
	rows, err := s.st.DB.QueryContext(ctx, `SELECT id FROM mail_outbox WHERE state=? AND next_try<=? ORDER BY id LIMIT ?`,
		mailWaiting, s.now().Unix(), mailBatch)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	sent := 0
	for _, id := range ids {
		ok, err := s.deliverMail(ctx, id)
		if err != nil {
			return sent, err
		}
		if ok {
			sent++
		}
	}
	_, err = s.st.DB.ExecContext(ctx, `DELETE FROM mail_outbox WHERE state<>? AND finished<?`, mailWaiting, s.now().Add(-mailKeep).Unix())
	return sent, err
}

// RunMail sends queued mail every interval until ctx ends. Without a mailer
// it does nothing.
func (s *Server) RunMail(ctx context.Context, interval time.Duration) {
	if s.cfg.Mailer == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := s.SendQueuedMail(ctx); err != nil {
			s.log.Error("mail outbox", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
