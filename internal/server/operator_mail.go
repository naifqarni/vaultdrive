package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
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
	counts, err := store.MailCounts(ctx, s.st.DB)
	if err != nil {
		return nil, err
	}
	out := J{"waiting": int64(0), "sent": int64(0), "failed": int64(0)}
	for st, n := range counts {
		if name, ok := mailStates[st]; ok {
			out[name] = n
		}
	}
	return out, nil
}

// mailList lists the outbox, newest first. state is waiting, sent or
// failed (all when empty); q matches part of the recipient.
func (a *adminAPI) mailList(r *http.Request) (any, error) {
	offset, q := page(r)
	var f store.MailFilter
	if want := r.URL.Query().Get("state"); want != "" {
		found := false
		for st, name := range mailStates {
			if name == want {
				f.HasState, f.State, found = true, st, true
			}
		}
		if !found {
			return nil, adminErr(http.StatusBadRequest, "state must be waiting, sent or failed")
		}
	}
	if q != "" {
		f.RecipientLike = likePattern(q)
	}
	ctx := r.Context()
	total, msgs, err := store.MailPage(ctx, a.s.st.DB, f, adminPageSize, offset)
	if err != nil {
		return nil, err
	}
	list := []J{}
	for _, m := range msgs {
		e := J{"ID": m.ID, "Kind": m.Kind, "To": m.Recipient, "Subject": redactSubject(m.Kind, m.Subject), "State": mailStates[m.State],
			"Attempts": m.Attempts, "LastError": m.LastError, "CreateTime": m.Created, "FinishTime": m.Finished,
			// CanRetry: the text is still there to send again.
			"CanRetry": m.State != mailSent && m.HasText && !mailSecretSubject[m.Kind]}
		if m.State == mailWaiting {
			e["NextTry"] = m.NextTry
		}
		list = append(list, e)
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
	kind, state, hasText, err = store.OutboxMailState(r.Context(), a.s.st.DB, id)
	if errors.Is(err, store.ErrNotFound) {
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
	restarted, err := store.RestartMail(ctx, a.s.st.DB, id, st, mailWaiting, a.s.now().Unix())
	if err != nil {
		return nil, err
	}
	if !restarted {
		return nil, adminErr(http.StatusConflict, "The message changed meanwhile. Reload and try again")
	}
	sent, err := a.s.deliverMail(context.WithoutCancel(ctx), id)
	if err != nil {
		return nil, err
	}
	a.record(r, "", "operator.mail_retry", "message="+strconv.FormatInt(id, 10)+",sent="+strconv.FormatBool(sent))
	var lastErr string
	if !sent {
		// Best effort: the try is done and recorded either way.
		if lastErr, err = store.MailLastError(context.WithoutCancel(ctx), a.s.st.DB, id); err != nil {
			a.s.log.Warn("operator mail retry: reading the last error", "message", id, "err", err)
			lastErr = ""
		}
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
	if err := store.DeleteMail(r.Context(), a.s.st.DB, id); err != nil {
		return nil, err
	}
	a.record(r, "", "operator.mail_discard", "message="+strconv.FormatInt(id, 10))
	return J{}, nil
}
