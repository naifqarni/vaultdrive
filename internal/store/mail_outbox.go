package store

import (
	"context"
	"database/sql"
	"errors"
)

// The outgoing mail queue (internal/server/mail_outbox.go). The states are
// the server's.

// QueuedMail is a message to store in the queue. Options (JSON of the
// header options) and MIME (a complete message) are optional: "" and nil.
type QueuedMail struct {
	Kind, Recipient, Subject, Body, Options string
	MIME                                    []byte
	Now                                     int64
}

// EnqueueMail stores a message, due now, and returns its ID.
func EnqueueMail(ctx context.Context, q Querier, m QueuedMail) (int64, error) {
	var mime any
	if m.MIME != nil {
		mime = m.MIME
	}
	var id int64
	err := q.QueryRowContext(ctxWrite(ctx), `INSERT INTO mail_outbox(kind,recipient,subject,body,options,mime,next_try,created) VALUES(?,?,?,?,?,?,?,?) RETURNING id`,
		m.Kind, m.Recipient, m.Subject, m.Body, m.Options, mime, m.Now, m.Now).Scan(&id)
	return id, err
}

// WaitingMail is a message waiting in the queue.
type WaitingMail struct {
	Kind, Recipient, Subject, Body, Options string
	MIME                                    []byte
	Attempts                                int
	NextTry                                 int64
}

// WaitingMailByID returns a message in state waiting, or ErrNotFound.
func WaitingMailByID(ctx context.Context, q Querier, id int64, waiting int) (WaitingMail, error) {
	var m WaitingMail
	err := q.QueryRowContext(ctx, `SELECT kind, recipient, subject, body, mime, options, attempts, next_try FROM mail_outbox WHERE id=? AND state=?`,
		id, waiting).Scan(&m.Kind, &m.Recipient, &m.Subject, &m.Body, &m.MIME, &m.Options, &m.Attempts, &m.NextTry)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return m, err
}

// ClaimMail counts an attempt at a waiting message and holds it until
// until. It reports false when another worker claimed it first (its
// attempts are no longer attempts).
func ClaimMail(ctx context.Context, q Querier, id int64, waiting, attempts int, until int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE mail_outbox SET attempts=attempts+1, next_try=? WHERE id=? AND state=? AND attempts=?`,
		until, id, waiting, attempts)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MailSent records that a message was sent, and drops its text.
func MailSent(ctx context.Context, q Querier, id int64, sent int, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE mail_outbox SET state=?, body='', mime=NULL, last_error='', finished=? WHERE id=?`, sent, now, id)
	return err
}

// MailGaveUp records that sending a message was given up, with the last
// error. dropText drops its text too.
func MailGaveUp(ctx context.Context, q Querier, id int64, gaveUp int, lastError string, now int64, dropText bool) error {
	s := `UPDATE mail_outbox SET state=?, last_error=?, finished=? WHERE id=?`
	if dropText {
		s = `UPDATE mail_outbox SET state=?, body='', mime=NULL, last_error=?, finished=? WHERE id=?`
	}
	_, err := q.ExecContext(ctxWrite(ctx), s, gaveUp, lastError, now, id)
	return err
}

// RetryMailAt schedules another try of a message, with the last error.
func RetryMailAt(ctx context.Context, q Querier, id, at int64, lastError string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE mail_outbox SET next_try=?, last_error=? WHERE id=?`, at, lastError, id)
	return err
}

// DueMail lists up to limit waiting messages due by now, oldest first.
func DueMail(ctx context.Context, q Querier, waiting int, now int64, limit int) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM mail_outbox WHERE state=? AND next_try<=? ORDER BY id LIMIT ?`, waiting, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteFinishedMail deletes the messages no longer waiting that finished
// before before.
func DeleteFinishedMail(ctx context.Context, q Querier, waiting int, before int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM mail_outbox WHERE state<>? AND finished<?`, waiting, before)
	return err
}
