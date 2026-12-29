package store

import (
	"context"
	"fmt"
	"strings"
)

// Reads behind an organization's export (operator offboarding).

// TableColumns lists every table of the current schema with its columns.
func TableColumns(ctx context.Context, q Querier) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT table_name, column_name FROM information_schema.columns WHERE table_schema=current_schema()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var t, c string
		if err := rows.Scan(&t, &c); err != nil {
			return nil, err
		}
		out[t] = append(out[t], c)
	}
	return out, rows.Err()
}

// OrgAccounts lists the accounts of an organization's members, in any
// state.
func OrgAccounts(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, orgID)
}

// OrgExportSets are the kinds of id an organization's export gathers
// beyond its accounts, with the query listing each for an organization.
var orgExportSets = []struct{ set, query string }{
	{"member", `SELECT id FROM org_members WHERE org_id=?`},
	{"calendar", `SELECT c.id FROM calendars c JOIN org_members m ON m.user_id=c.owner_user_id WHERE m.org_id=?`},
	{"calmember", `SELECT cm.id FROM calendar_members cm JOIN calendars c ON c.id=cm.calendar_id JOIN org_members m ON m.user_id=c.owner_user_id WHERE m.org_id=?`},
	{"sharedevent", `SELECT e.shared_event_id FROM calendar_events e JOIN calendars c ON c.id=e.calendar_id JOIN org_members m ON m.user_id=c.owner_user_id WHERE m.org_id=?`},
	{"label", `SELECT l.id FROM labels l JOIN org_members m ON m.user_id=l.user_id WHERE m.org_id=?`},
}

// OrgExportIDs calls add for each id of an organization's members,
// calendars, calendar members, shared events and labels, with the kind
// of id it is.
func OrgExportIDs(ctx context.Context, q Querier, orgID string, add func(set, id string)) error {
	for _, o := range orgExportSets {
		ids, err := strings1(ctx, q, o.query, orgID)
		if err != nil {
			return fmt.Errorf("%s ids: %w", o.set, err)
		}
		for _, id := range ids {
			add(o.set, id)
		}
	}
	return nil
}

// EachRowWhereIn calls fn with each row of table whose column holds one
// of ids, in batches of 500, as column names and values. table and
// column come from the schema or the caller's fixed list, never from
// input. The values slice is reused between calls.
func EachRowWhereIn(ctx context.Context, q Querier, table, column string, ids []any, fn func(names []string, vals []any) error) error {
	for len(ids) > 0 {
		k := min(len(ids), 500)
		s := fmt.Sprintf(`SELECT * FROM %s WHERE %s IN (?%s)`, table, column, strings.Repeat(",?", k-1))
		if err := eachRow(ctx, q, s, ids[:k], fn); err != nil {
			return fmt.Errorf("%s.%s: %w", table, column, err)
		}
		ids = ids[k:]
	}
	return nil
}

func eachRow(ctx context.Context, q Querier, s string, args []any, fn func([]string, []any) error) error {
	rows, err := q.QueryContext(ctx, s, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return err
	}
	vals := make([]any, len(names))
	ptrs := make([]any, len(names))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if err := fn(names, vals); err != nil {
			return err
		}
	}
	return rows.Err()
}
