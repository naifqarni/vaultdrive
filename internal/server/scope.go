package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync/atomic"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// requestScope is the organization scope an authenticated request's
// statements run with (scope.go and rls.go in package store).
//
//   - A signed-in user may touch their own organization's rows and those of
//     the organizations that shared something with them or invited them to
//     a share. Every route still checks the share itself; the scope bounds
//     what any query of the request can reach, so a missing filter cannot
//     reach an organization the caller has nothing to do with.
//   - A visitor of a public link may touch the organization that owns the
//     link's share, and nothing else.
//
// The organizations that shared with the user are what row-level security
// lets the request read besides its own.
func (s *Server) requestScope(c *ctx) (store.Scope, error) {
	return s.scopeFor(c.Context(), c.userID, c.tenantID, c.publicURL)
}

func (s *Server) scopeFor(ctx context.Context, userID, tenant, urlID string) (store.Scope, error) {
	if urlID != "" {
		var tenant string
		err := s.st.SystemQ("public link session: owner of the link").QueryRowContext(ctx,
			`SELECT v.tenant_id FROM share_urls u JOIN shares sh ON sh.id=u.share_id JOIN volumes v ON v.id=sh.volume_id WHERE u.id=?`,
			urlID).Scan(&tenant)
		if errors.Is(err, sql.ErrNoRows) {
			return store.Scope{}, errf(422, codeNotExists, "The link is no longer available")
		}
		if err != nil {
			return store.Scope{}, err
		}
		return store.TenantScope(tenant), nil
	}
	others, err := s.sharedTenants(ctx, userID, tenant)
	if err != nil {
		return store.Scope{}, err
	}
	return store.TenantScope(tenant, others...).ForPerson(userID), nil
}

// actingQ runs statements with the scope a request of userID, or of a
// visitor of the public link urlID, would have (requestScope): for checks
// made for them outside a request, such as those of open live-editing
// connections, so that row-level security bounds them as it bounds the
// person's requests. A user who has gone answers errNotFound.
func (s *Server) actingQ(ctx context.Context, userID, urlID string) (store.Q, error) {
	var tenant string
	if urlID == "" {
		err := s.st.DB.QueryRowContext(ctx, `SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&tenant)
		if errors.Is(err, sql.ErrNoRows) {
			return store.Q{}, errNotFound
		}
		if err != nil {
			return store.Q{}, err
		}
	}
	scope, err := s.scopeFor(ctx, userID, tenant, urlID)
	if err != nil {
		return store.Q{}, err
	}
	return s.st.With(store.WithScope(ctx, scope)), nil
}

// sharedTenants are the organizations other than tenant that hold a share
// userID is a member of or invited to.
func (s *Server) sharedTenants(ctx context.Context, userID, tenant string) ([]string, error) {
	rows, err := s.st.SystemQ("request scope: organizations that shared with the caller").QueryContext(ctx,
		`SELECT v.tenant_id FROM members m JOIN shares sh ON sh.id=m.share_id JOIN volumes v ON v.id=sh.volume_id
			WHERE m.user_id=?1 AND v.tenant_id<>?2
		UNION SELECT v.tenant_id FROM invitations i JOIN shares sh ON sh.id=i.share_id JOIN volumes v ON v.id=sh.volume_id
			WHERE i.invitee_user_id=?1 AND v.tenant_id<>?2`, userID, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// scopeRequest puts the request's scope (requestScope) on c, once its
// caller is known.
func (s *Server) scopeRequest(c *ctx) error {
	scope, err := s.requestScope(c)
	if err != nil {
		return err
	}
	rc := c.r.Context()
	if rescopeOf(rc) == nil {
		rc = context.WithValue(rc, rescopeKey{}, new(atomic.Bool))
	}
	c.r = c.r.WithContext(store.WithScope(rc, scope))
	return nil
}

// A request can move its caller to another organization: the first time a
// user's organization is needed, orgOf creates it, and the user's tenant
// and volumes move to it (triggers in 0008_tenants.sql). Statements after
// that, in the same request, need the new organization in their scope.
// tenantMoved marks the request whose statements ran with ctx, and the
// next c.Context() works the scope out again.
type rescopeKey struct{}

func rescopeOf(ctx context.Context) *atomic.Bool {
	f, _ := ctx.Value(rescopeKey{}).(*atomic.Bool)
	return f
}

// tenantMoved marks the request that q runs statements for, when q is the
// request's c.db(), so that its scope is worked out again.
func tenantMoved(q querier) {
	if sq, ok := q.(store.Q); ok {
		if f := rescopeOf(sq.Context()); f != nil {
			f.Store(true)
		}
	}
}

// rescope reads the caller's tenant again and scopes c with it.
func (c *ctx) rescope() {
	if c.publicURL != "" || c.userID == "" {
		return
	}
	var tenant string
	if err := c.s.st.SystemQ("request scope: the caller's organization changed").QueryRow(
		`SELECT tenant_id FROM users WHERE id=?`, c.userID).Scan(&tenant); err != nil {
		slog.Warn("re-scoping a request", "user", c.userID, "err", err)
		return
	}
	c.tenantID = tenant
	if err := c.s.scopeRequest(c); err != nil {
		slog.Warn("re-scoping a request", "user", c.userID, "err", err)
	}
}

// asUser is c acting for userID with that user's scope, for a request that
// has just created the account.
func (s *Server) asUser(c *ctx, userID string) (*ctx, error) {
	nc := &ctx{s: s, w: c.w, r: c.r, userID: userID}
	if err := c.db().QueryRowContext(c.Context(), `SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&nc.tenantID); err != nil {
		return nil, err
	}
	if err := s.scopeRequest(nc); err != nil {
		return nil, err
	}
	return nc, nil
}
