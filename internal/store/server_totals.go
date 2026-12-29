package store

import (
	"context"
	"fmt"
)

// The server's totals, for the operator's dashboard and the metrics.

// Totals are counts over the whole server.
type Totals struct {
	Users, Organizations, Sessions, ActiveSessions, Volumes, Files int64
	StorageUsedBytes, StorageQuotaBytes, PublicLinks               int64
	MailWaiting, MailOldestWaiting, MailGaveUp                     int64 // MailOldestWaiting: created time, 0 for none
	DatabaseBytes                                                  int64
}

// ServerTotals reads the totals. Sessions are active while their access
// token is valid at now; mail states are the outbox's waiting and given-up
// states.
func ServerTotals(ctx context.Context, q Querier, now int64, mailWaiting, mailGaveUp int) (Totals, error) {
	var t Totals
	for _, s := range []struct {
		dst *int64
		sql string
		arg []any
	}{
		{&t.Users, `SELECT COUNT(*) FROM users`, nil},
		{&t.Organizations, `SELECT COUNT(*) FROM organizations`, nil},
		{&t.Sessions, `SELECT COUNT(*) FROM sessions`, nil},
		{&t.ActiveSessions, `SELECT COUNT(*) FROM sessions WHERE access_expires > ?`, []any{now}},
		{&t.Volumes, `SELECT COUNT(*) FROM volumes`, nil},
		{&t.Files, `SELECT COUNT(*) FROM links WHERE type=2`, nil},
		{&t.StorageUsedBytes, `SELECT COALESCE(SUM(bytes),0) FROM volume_usage`, nil},
		{&t.StorageQuotaBytes, `SELECT COALESCE(SUM(max_space),0) FROM users`, nil},
		{&t.PublicLinks, `SELECT COUNT(*) FROM share_urls`, nil},
		{&t.MailWaiting, `SELECT COUNT(*) FROM mail_outbox WHERE state=?`, []any{mailWaiting}},
		{&t.MailOldestWaiting, `SELECT COALESCE(MIN(created),0) FROM mail_outbox WHERE state=?`, []any{mailWaiting}},
		{&t.MailGaveUp, `SELECT COUNT(*) FROM mail_outbox WHERE state=?`, []any{mailGaveUp}},
		{&t.DatabaseBytes, `SELECT pg_database_size(current_database())`, nil},
	} {
		if err := q.QueryRowContext(ctx, s.sql, s.arg...).Scan(s.dst); err != nil {
			return Totals{}, fmt.Errorf("stats: %s: %w", s.sql, err)
		}
	}
	return t, nil
}
