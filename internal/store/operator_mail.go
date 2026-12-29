package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// The operator panel's view of the mail outbox
// (internal/server/operator_mail.go). States are the server's.

// MailCounts counts the outbox's messages by state.
func MailCounts(ctx context.Context, q Querier) (map[int]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT state, COUNT(*) FROM mail_outbox GROUP BY state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]int64{}
	for rows.Next() {
		var st int
		var n int64
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// OutboxMail is a message of the outbox as the panel lists it. HasText
// says whether its text is still there to send again.
type OutboxMail struct {
	ID                         int64
	Kind, Recipient, Subject   string
	State, Attempts            int
	NextTry, Created, Finished int64
	LastError                  string
	HasText                    bool
}

// MailFilter narrows the outbox's page: by state (when HasState), and by a
// LIKE pattern on the lower-case recipient (\ is the escape).
type MailFilter struct {
	HasState      bool
	State         int
	RecipientLike string
}

// MailPage counts the messages f picks and lists a page of them, newest
// first.
func MailPage(ctx context.Context, q Querier, f MailFilter, limit, offset int) (int64, []OutboxMail, error) {
	conds, args := []string{}, []any{}
	if f.HasState {
		conds, args = append(conds, "state=?"), append(args, f.State)
	}
	if f.RecipientLike != "" {
		conds, args = append(conds, `LOWER(recipient) COLLATE "C" ILIKE ? ESCAPE '\'`), append(args, f.RecipientLike)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM mail_outbox`+where, args...).Scan(&total); err != nil {
		return 0, nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT id, kind, recipient, subject, state, attempts, next_try, last_error, created, finished,
		body<>'' OR mime IS NOT NULL FROM mail_outbox`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []OutboxMail{}
	for rows.Next() {
		var m OutboxMail
		if err := rows.Scan(&m.ID, &m.Kind, &m.Recipient, &m.Subject, &m.State, &m.Attempts, &m.NextTry, &m.LastError, &m.Created,
			&m.Finished, &m.HasText); err != nil {
			return 0, nil, err
		}
		out = append(out, m)
	}
	return total, out, rows.Err()
}

// OutboxMailState returns a message's kind and state and whether its text
// is still there, or ErrNotFound.
func OutboxMailState(ctx context.Context, q Querier, id int64) (kind string, state int, hasText bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT kind, state, body<>'' OR mime IS NOT NULL FROM mail_outbox WHERE id=?`, id).Scan(&kind, &state, &hasText)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return kind, state, hasText, err
}

// RestartMail gives a message in state from a fresh set of tries, due now.
// It reports false when the message has left that state meanwhile.
func RestartMail(ctx context.Context, q Querier, id int64, from, waiting int, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE mail_outbox SET state=?, attempts=0, next_try=?, finished=0 WHERE id=? AND state=?`,
		waiting, now, id, from)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MailLastError returns why the last try at a message failed, or
// ErrNotFound.
func MailLastError(ctx context.Context, q Querier, id int64) (string, error) {
	var s string
	err := q.QueryRowContext(ctx, `SELECT last_error FROM mail_outbox WHERE id=?`, id).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return s, err
}

// DeleteMail removes a message from the outbox.
func DeleteMail(ctx context.Context, q Querier, id int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM mail_outbox WHERE id=?`, id)
	return err
}
