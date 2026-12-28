package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// The mail outbox in the operator panel (docs/admin.md, "Email").
//
// The operator sees every message the server is sending or has sent in the
// last week (mailKeep): who it is for, what kind, how many tries, and the
// provider's last error. Never the text, which can hold a sign-in link or
// a code. A message given up (the dead letters) can be sent again once the
// mail provider works, or discarded; a waiting one can be sent at once.
// Sign-up and shared-link codes are shown without the code and not kept.

// mailSecretSubject are kinds whose subject carries a short-lived code:
// the panel shows them without it, and they are not kept to be sent again
// (the code has expired long before the operator could).
var mailSecretSubject = map[string]bool{mailSignupCode: true, mailLinkCode: true, mailPasswordResetCode: true}

// mailItemSubject are kinds whose subject names a user's item as the
// client revealed it for that email: a file's or calendar's name, an
// event's title. Those are end-to-end encrypted everywhere else, and the
// panel sees only what the server keeps in the clear about accounts, so it
// shows these subjects without them.
var mailItemSubject = map[string]bool{mailShareInvite: true, mailExternalInvite: true, mailCalendar: true, mailCalendarShare: true}

// redactSubject hides the code in a subject of a mailSecretSubject kind,
// and the whole subject of a mailItemSubject kind.
func redactSubject(kind, subject string) string {
	if mailItemSubject[kind] {
		return "(hidden: it names the user's item)"
	}
	if !mailSecretSubject[kind] {
		return subject
	}
	if i := strings.LastIndex(subject, ":"); i >= 0 {
		return subject[:i+1] + " ******"
	}
	return "******"
}

// mailStates names the outbox states for the panel, and back.
var mailStates = map[int]string{mailWaiting: "waiting", mailSent: "sent", mailGaveUp: "failed"}

func (a *adminAPI) mailRoutes(mux *adminMux) {
	a.handle(mux, "GET /api/mail", a.mailList)
	a.handle(mux, "POST /api/mail/{id}/retry", a.mailRetry)
	a.handle(mux, "DELETE /api/mail/{id}", a.mailDiscard)
}

// mailCounts counts the outbox's messages by state.
func (s *Server) mailCounts(ctx context.Context) (J, error) {
	rows, err := s.st.DB.QueryContext(ctx, `SELECT state, COUNT(*) FROM mail_outbox GROUP BY state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := J{"waiting": int64(0), "sent": int64(0), "failed": int64(0)}
	for rows.Next() {
		var st int
		var n int64
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		if name, ok := mailStates[st]; ok {
			out[name] = n
		}
	}
	return out, rows.Err()
}

// mailList lists the outbox, newest first. state is waiting, sent or
// failed (all when empty); q matches part of the recipient.
func (a *adminAPI) mailList(r *http.Request) (any, error) {
	offset, q := page(r)
	conds, args := []string{}, []any{}
	if want := r.URL.Query().Get("state"); want != "" {
		found := false
		for st, name := range mailStates {
			if name == want {
				conds, args, found = append(conds, "state=?"), append(args, st), true
			}
		}
		if !found {
			return nil, adminErr(http.StatusBadRequest, "state must be waiting, sent or failed")
		}
	}
	if q != "" {
		conds, args = append(conds, `LOWER(recipient) COLLATE "C" ILIKE ? ESCAPE '\'`), append(args, likePattern(q))
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	ctx := r.Context()
	var total int64
	if err := a.s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM mail_outbox`+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := a.s.st.DB.QueryContext(ctx, `SELECT id, kind, recipient, subject, state, attempts, next_try, last_error, created, finished,
		body<>'' OR mime IS NOT NULL FROM mail_outbox`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, adminPageSize, offset)...)
	if err != nil {
		return nil, err
	}
	list := []J{}
	for rows.Next() {
		var id, nextTry, created, finished int64
		var kind, to, subject, lastErr string
		var st, attempts int
		var hasText bool
		if err := rows.Scan(&id, &kind, &to, &subject, &st, &attempts, &nextTry, &lastErr, &created, &finished, &hasText); err != nil {
			rows.Close()
			return nil, err
		}
		e := J{"ID": id, "Kind": kind, "To": to, "Subject": redactSubject(kind, subject), "State": mailStates[st], "Attempts": attempts,
			"LastError": lastErr, "CreateTime": created, "FinishTime": finished,
			// CanRetry: the text is still there to send again.
			"CanRetry": st != mailSent && hasText && !mailSecretSubject[kind]}
		if st == mailWaiting {
			e["NextTry"] = nextTry
		}
		list = append(list, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	counts, err := a.s.mailCounts(ctx)
	if err != nil {
		return nil, err
	}
	return J{"Messages": list, "Total": total, "Offset": offset, "PageSize": adminPageSize,
		"Counts": counts, "MailConfigured": a.s.cfg.Mailer != nil}, nil
}

// mailTarget reads the message a mail route names.
func (a *adminAPI) mailTarget(r *http.Request) (id int64, kind string, state int, hasText bool, err error) {
	id, err = strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, "", 0, false, adminErr(http.StatusNotFound, "No such message")
	}
	err = a.s.st.DB.QueryRowContext(r.Context(), `SELECT kind, state, body<>'' OR mime IS NOT NULL FROM mail_outbox WHERE id=?`, id).Scan(&kind, &state, &hasText)
	if errors.Is(err, sql.ErrNoRows) {
		err = adminErr(http.StatusNotFound, "No such message")
	}
	return
}

// mailRetry sends a failed or waiting message again now, with a fresh set
// of tries. It answers with the message's state after this try.
func (a *adminAPI) mailRetry(r *http.Request) (any, error) {
	id, kind, st, hasText, err := a.mailTarget(r)
	if err != nil {
		return nil, err
	}
	switch {
	case a.s.cfg.Mailer == nil:
		return nil, adminErr(http.StatusConflict, "This server has no email set up (SMTP)")
	case st == mailSent:
		return nil, adminErr(http.StatusConflict, "This message was sent already")
	case mailSecretSubject[kind] && st == mailGaveUp:
		return nil, adminErr(http.StatusConflict, "This message held a short-lived code that has expired. The person can ask for a new one")
	case !hasText:
		return nil, adminErr(http.StatusConflict, "This message's text was erased, so it cannot be sent again")
	}
	ctx := r.Context()
	res, err := a.s.st.DB.ExecContext(ctx, `UPDATE mail_outbox SET state=?, attempts=0, next_try=?, finished=0 WHERE id=? AND state=?`,
		mailWaiting, a.s.now().Unix(), id, st)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, adminErr(http.StatusConflict, "The message changed meanwhile. Reload and try again")
	}
	sent, err := a.s.deliverMail(context.WithoutCancel(ctx), id)
	if err != nil {
		return nil, err
	}
	a.record(r, "", "operator.mail_retry", "message="+strconv.FormatInt(id, 10)+",sent="+strconv.FormatBool(sent))
	var lastErr string
	if !sent {
		a.s.st.DB.QueryRowContext(ctx, `SELECT last_error FROM mail_outbox WHERE id=?`, id).Scan(&lastErr)
	}
	return J{"Sent": sent, "LastError": lastErr}, nil
}

// mailDiscard removes a message from the outbox: a waiting one is not
// sent, a failed one is not kept.
func (a *adminAPI) mailDiscard(r *http.Request) (any, error) {
	id, _, _, _, err := a.mailTarget(r)
	if err != nil {
		return nil, err
	}
	if _, err := a.s.st.DB.ExecContext(r.Context(), `DELETE FROM mail_outbox WHERE id=?`, id); err != nil {
		return nil, err
	}
	a.record(r, "", "operator.mail_discard", "message="+strconv.FormatInt(id, 10))
	return J{}, nil
}
