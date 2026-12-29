package store

import (
	"context"
	"database/sql"
	"errors"
)

// Small lookups from across the server: invitation emails, the Nextcloud
// move's progress, a session's app version, domain claims, the per-account
// file cap, and recent mail to an address.

// InvitationEmails are the inviter and invitee of an invitation of shareID,
// or ErrNotFound. external picks the invitations of people without an
// account.
func InvitationEmails(ctx context.Context, q Querier, external bool, id, shareID string) (inviter, invitee string, err error) {
	query := `SELECT inviter_email, invitee_email FROM invitations WHERE id=? AND share_id=?`
	if external {
		query = `SELECT inviter_email, invitee_email FROM external_invitations WHERE id=? AND share_id=?`
	}
	err = q.QueryRowContext(ctx, query, id, shareID).Scan(&inviter, &invitee)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return inviter, invitee, err
}

// NextcloudMove is the progress of a person's move from Nextcloud.
type NextcloudMove struct {
	State                             string
	Folders, Files, Bytes             int64
	DoneFiles, DoneBytes, FailedFiles int64
	SharesDone, SharesSkipped         int64
	Started, Updated, Finished        int64
}

// GetNextcloudMove is a person's move, or ErrNotFound.
func GetNextcloudMove(ctx context.Context, q Querier, userID string) (NextcloudMove, error) {
	var m NextcloudMove
	err := q.QueryRowContext(ctx, `SELECT state, folders, files, bytes, done_files, done_bytes, failed_files, shares_done, shares_skipped, started, updated, finished
		FROM nextcloud_migrations WHERE user_id=?`, userID).Scan(&m.State, &m.Folders, &m.Files, &m.Bytes, &m.DoneFiles, &m.DoneBytes,
		&m.FailedFiles, &m.SharesDone, &m.SharesSkipped, &m.Started, &m.Updated, &m.Finished)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return m, err
}

// PutNextcloudMove stores a person's move.
func PutNextcloudMove(ctx context.Context, q Querier, userID string, m NextcloudMove) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO nextcloud_migrations(user_id,state,folders,files,bytes,done_files,done_bytes,failed_files,shares_done,shares_skipped,started,updated,finished)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET state=excluded.state, folders=excluded.folders, files=excluded.files, bytes=excluded.bytes,
		done_files=excluded.done_files, done_bytes=excluded.done_bytes, failed_files=excluded.failed_files, shares_done=excluded.shares_done,
		shares_skipped=excluded.shares_skipped, started=excluded.started, updated=excluded.updated, finished=excluded.finished`,
		userID, m.State, m.Folders, m.Files, m.Bytes, m.DoneFiles, m.DoneBytes, m.FailedFiles, m.SharesDone, m.SharesSkipped,
		m.Started, m.Updated, m.Finished)
	return err
}

// SetSessionAppVersion records the app version a session's client sent.
func SetSessionAppVersion(ctx context.Context, q Querier, uid, version string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET app_version=? WHERE uid=? AND app_version<>?`, version, uid, version)
	return err
}

// DomainClaimedElsewhere reports whether an organization other than orgID
// signs in with, or holds, one of the domains.
func DomainClaimedElsewhere(ctx context.Context, q Querier, domains []string, orgID string) (bool, error) {
	if len(domains) == 0 {
		return false, nil
	}
	in := inList(len(domains))
	args := append(append(anys(domains), orgID), append(anys(domains), orgID)...)
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM sso_providers WHERE domain IN (`+in+`) AND org_id<>?)
		+ (SELECT COUNT(*) FROM org_domains WHERE domain IN (`+in+`) AND org_id<>?)`, args...).Scan(&n)
	return n > 0, err
}

// OwnerLinkCount counts the links in all the volumes of the owner of
// volumeID, trashed ones and drafts included.
func OwnerLinkCount(ctx context.Context, q Querier, volumeID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM links WHERE volume_id IN
		(SELECT id FROM volumes WHERE user_id=(SELECT user_id FROM volumes WHERE id=?))`, volumeID).Scan(&n)
	return n, err
}

// MailsSentTo counts the queued mails of a kind to a recipient (case
// ignored) created after since.
func MailsSentTo(ctx context.Context, q Querier, kind, recipient string, since int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM mail_outbox WHERE kind=? AND LOWER(recipient)=LOWER(?) AND created>?`, kind, recipient, since).Scan(&n)
	return n, err
}
