package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Postgres row-level security: the second guard behind the scope check
// (scope.go, guard.go, docs/architecture.md section 3a item 3).
//
// The server connects as the user that owns the schema; migrations and
// system-scoped statements run as that user. Statements under a tenant
// scope run as a second role, <user>_rls, which is not the owner, cannot
// log in and does not bypass row-level security. Its policies let it see
// a volume only when the volume's tenant_id is one of the tenants the
// guard put in the app.tenants setting, and every other scoped table's
// row only when its volume or share is visible. So a query that forgot its
// tenant filter finds nothing of other organizations, and a write cannot
// put a row into another organization's volume.
//
// Triggers keep derived columns right across organizations (a user's
// volumes move with them when they join one), so trigger functions run as
// their owner (SECURITY DEFINER) with a fixed search_path. Foreign key
// checks run as the table owner in Postgres already.
//
// enableRLS runs every time the store opens, after the migrations, and is
// safe to run again: it grants the role what it needs on tables created
// since, and creates any missing policy. When it cannot be set up (the
// database user may not create the role or take it on, or the role bypasses
// row-level security), the store does not open: the error says what an
// administrator has to run. Row-level security is the guard for the day
// the scope check misses a statement, so a server that quietly ran without
// it would look protected and not be. There is no switch to run without it.

// rlsPolicy names the current policy on every scoped table; a change to the
// policies gets a new name, and older ones are dropped.
const rlsPolicy = "vd_scope_v1"

// rlsTenants is the SQL for the tenants the guard set for the statement.
// With nothing set it is an empty list, which matches no row.
const rlsTenants = `string_to_array(current_setting('app.tenants', true), ',')`

// rlsExpr is a scoped table's policy: whether a row is visible (USING) and
// may be written (WITH CHECK).
func rlsExpr(table string, p scopePath) (using, check string) {
	switch p.via {
	case "":
		using = `tenant_id = ANY (` + rlsTenants + `)`
		// A volume is inserted with an empty tenant_id, which its insert
		// trigger fills in from its owner.
		check = `tenant_id = '' OR ` + using
	case "volume_id":
		using = `EXISTS (SELECT 1 FROM volumes v WHERE v.id = ` + table + `.volume_id)`
		check = using
	case "share_id":
		using = `EXISTS (SELECT 1 FROM shares s WHERE s.id = ` + table + `.share_id)`
		check = using
	case "link_id":
		using = `EXISTS (SELECT 1 FROM links l WHERE l.id = ` + table + `.link_id)`
		check = using
	case "share_url_id":
		using = `EXISTS (SELECT 1 FROM share_urls su WHERE su.id = ` + table + `.share_url_id)`
		check = using
	case "thread_id":
		using = `EXISTS (SELECT 1 FROM doc_threads t WHERE t.id = ` + table + `.thread_id)`
		check = using
	case "revision_id":
		using = `EXISTS (SELECT 1 FROM revisions r WHERE r.id = ` + table + `.revision_id)`
		check = using
	case "person":
		// The person the statement acts for (app.user, set by the guard
		// from Scope.User), and only within the scope's organizations: a
		// scope with no person sees none of these rows.
		using = table + `.user_id = current_setting('app.user', true) AND EXISTS (SELECT 1 FROM users u WHERE u.id = ` + table + `.user_id AND u.tenant_id = ANY (` + rlsTenants + `))`
		check = using
	case "user_id":
		// users has no policy of its own; its tenant_id is the
		// organization (or, outside one, the account itself).
		using = `EXISTS (SELECT 1 FROM users u WHERE u.id = ` + table + `.user_id AND u.tenant_id = ANY (` + rlsTenants + `))`
		check = using
	default:
		panic("store: unknown scope path " + p.via)
	}
	return using, check
}

// RLS reports whether Postgres row-level security is in force. It always is
// on a store from OpenPostgres; a read-only store (OpenPostgresReadOnly)
// does not set it up.
func (s *Store) RLS() bool {
	return s.rls.appRole() != ""
}

// enableRLS sets up row-level security on a migrated Postgres store.
func (s *Store) enableRLS(ctx context.Context) error {
	ctx = System(ctx, "row-level security setup")
	var user, schema string
	if err := s.DB.QueryRowContext(ctx, `SELECT current_user, current_schema()`).Scan(&user, &schema); err != nil {
		return err
	}
	role := user + "_rls"
	ok, why, err := s.ensureRole(ctx, user, role)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("row-level security cannot be set up, so the server does not start: %s (docs/storage.md, \"An ordinary database user\")", why)
	}
	qrole := pgx.Identifier{role}.Sanitize()
	qschema := pgx.Identifier{schema}.Sanitize()
	err = s.TxContext(WithLocks(ctx, "rls:"+schema), func(tx *sql.Tx) error {
		for _, q := range []string{
			`GRANT USAGE ON SCHEMA ` + qschema + ` TO ` + qrole,
			`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA ` + qschema + ` TO ` + qrole,
			`GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA ` + qschema + ` TO ` + qrole,
			`GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA ` + qschema + ` TO ` + qrole,
		} {
			if _, err := tx.Exec(q); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		// Trigger functions run as their owner, with this schema only.
		rows, err := tx.Query(`SELECT p.oid::regprocedure::text FROM pg_proc p
			WHERE p.pronamespace = current_schema()::regnamespace AND p.prorettype = 'trigger'::regtype
			AND NOT p.prosecdef`)
		if err != nil {
			return err
		}
		var fns []string
		for rows.Next() {
			var f string
			if err := rows.Scan(&f); err != nil {
				rows.Close()
				return err
			}
			fns = append(fns, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, f := range fns {
			if _, err := tx.Exec(`ALTER FUNCTION ` + f + ` SECURITY DEFINER SET search_path = ` + qschema + `, pg_temp`); err != nil {
				return err
			}
		}
		have := map[string]bool{}
		rows, err = tx.Query(`SELECT tablename || '/' || policyname FROM pg_policies WHERE schemaname = current_schema()`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return err
			}
			have[k] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		tables := make([]string, 0, len(ScopedTables))
		var guarded []string
		for t, p := range ScopedTables {
			if p != guardOnly {
				tables = append(tables, t)
			} else {
				guarded = append(guarded, t)
			}
		}
		sort.Strings(tables)
		// A guardOnly table has no policy: one left from when it had,
		// and row-level security with it, go.
		sort.Strings(guarded)
		for _, t := range guarded {
			qt := pgx.Identifier{t}.Sanitize()
			for k := range have {
				if name, ok := strings.CutPrefix(k, t+"/"); ok && strings.HasPrefix(name, "vd_scope") {
					if _, err := tx.Exec(`DROP POLICY ` + pgx.Identifier{name}.Sanitize() + ` ON ` + qt); err != nil {
						return err
					}
				}
			}
			if _, err := tx.Exec(`ALTER TABLE ` + qt + ` DISABLE ROW LEVEL SECURITY`); err != nil {
				return err
			}
		}
		for _, t := range tables {
			qt := pgx.Identifier{t}.Sanitize()
			if _, err := tx.Exec(`ALTER TABLE ` + qt + ` ENABLE ROW LEVEL SECURITY`); err != nil {
				return err
			}
			for k := range have {
				if name, ok := strings.CutPrefix(k, t+"/"); ok && strings.HasPrefix(name, "vd_scope") && name != rlsPolicy {
					if _, err := tx.Exec(`DROP POLICY ` + pgx.Identifier{name}.Sanitize() + ` ON ` + qt); err != nil {
						return err
					}
				}
			}
			if have[t+"/"+rlsPolicy] {
				continue
			}
			using, check := rlsExpr(t, ScopedTables[t])
			if _, err := tx.Exec(`CREATE POLICY ` + rlsPolicy + ` ON ` + qt + ` TO ` + qrole +
				` USING (` + using + `) WITH CHECK (` + check + `)`); err != nil {
				return fmt.Errorf("policy on %s: %w", t, err)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("row-level security: %w", err)
	}
	s.rls.role.Store(&role)
	return nil
}

// ensureRole makes sure role exists, cannot bypass row-level security, and
// may be taken on by user. It reports false and why when the database user
// is not allowed to set this up.
func (s *Store) ensureRole(ctx context.Context, user, role string) (bool, string, error) {
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return false, "", err
	}
	defer conn.Close()
	// Servers and tests starting together on one cluster take turns.
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtextextended('vaultdrive rls role', 0))`); err != nil {
		return false, "", err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtextextended('vaultdrive rls role', 0))`)
	qrole := pgx.Identifier{role}.Sanitize()
	var exists, bypass bool
	err = conn.QueryRowContext(ctx, `SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = $1`, role).Scan(&bypass)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return false, "", err
	default:
		exists = true
	}
	if !exists {
		if _, err := conn.ExecContext(ctx, `CREATE ROLE `+qrole+` NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT`); err != nil {
			if denied(err) {
				return false, fmt.Sprintf("the database user %q may not create the role %q; create it as an administrator: CREATE ROLE %s NOLOGIN NOBYPASSRLS; GRANT %s TO %s;", user, role, qrole, qrole, pgx.Identifier{user}.Sanitize()), nil
			}
			return false, "", err
		}
	} else if bypass {
		return false, fmt.Sprintf("the role %q bypasses row-level security", role), nil
	}
	var member bool
	// Postgres 16 split membership: taking on a role needs its SET option.
	if err := conn.QueryRowContext(ctx, `SELECT pg_has_role(current_user, $1,
		CASE WHEN current_setting('server_version_num')::int >= 160000 THEN 'SET' ELSE 'MEMBER' END)`, role).Scan(&member); err != nil {
		return false, "", err
	}
	if !member {
		if _, err := conn.ExecContext(ctx, `GRANT `+qrole+` TO `+pgx.Identifier{user}.Sanitize()); err != nil {
			if denied(err) {
				return false, fmt.Sprintf("the database user %q is not a member of %q; run as an administrator: GRANT %s TO %s;", user, role, qrole, pgx.Identifier{user}.Sanitize()), nil
			}
			return false, "", err
		}
	}
	// Prove the role can be taken on, in a transaction that changes nothing.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return false, "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT set_config('role', $1, true)`, role); err != nil {
		return false, fmt.Sprintf("the database user %q cannot take on the role %q: %v", user, role, err), nil
	}
	return true, "", nil
}

// denied reports a Postgres permission error.
func denied(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "42501"
}
