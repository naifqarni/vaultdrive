package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Links in emails go to the organization's own address (org_domains.go)
// when it has one, so its people, and the people it invites, use the same
// host they sign in on: a sign-in, a security key or a cookie on one host
// does not carry over to another.

// siteScheme is the scheme of the links the server sends outside a request.
func (s *Server) siteScheme() string {
	if strings.HasPrefix(s.cfg.PublicURL, "http://") {
		return "http"
	}
	return "https"
}

// orgSiteURL is the Drive address of an organization's verified web
// address under the server's own domain, such as
// https://drive.acme.example.com, or "" when it has none. A customer's own
// domain from before is left out: it is checked only until it is verified,
// and only for drive. and account., so a lapsed or repointed domain must not
// receive links that carry invitation tokens.
func (s *Server) orgSiteURL(ctx context.Context, orgID string) (string, error) {
	if orgID == "" {
		return "", nil
	}
	var d string
	err := s.st.DB.QueryRowContext(ctx, `SELECT domain FROM org_domains WHERE org_id=? AND verified=1`, orgID).Scan(&d)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if parent := s.customerParent(); parent == "" || !strings.HasSuffix(d, "."+parent) {
		return "", nil
	}
	return s.siteScheme() + "://drive." + d, nil
}

// serverSiteURL is the server's own Drive address, "" without a public URL.
func (s *Server) serverSiteURL() string {
	return strings.TrimRight(s.cfg.PublicURL, "/")
}

// orgSiteURLOrServer is the organization's own address, else the server's.
func (s *Server) orgSiteURLOrServer(ctx context.Context, orgID string) string {
	u, err := s.orgSiteURL(ctx, orgID)
	if err != nil {
		s.log.Error("custom domains: reading an organization's domain", "org", orgID, "err", err)
	}
	if u == "" {
		return s.serverSiteURL()
	}
	return u
}

// userSiteURL is the address of the user's organization, else the server's.
func (s *Server) userSiteURL(ctx context.Context, userID string) string {
	tenant, err := tenantOf(s.st.DB, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.log.Error("custom domains: reading a user's organization", "err", err)
	}
	return s.orgSiteURLOrServer(ctx, tenant)
}

// mailBaseURL is the base of the links in an email sent while answering a
// request, to invitee: the address of the organization the recipient's
// account belongs to (as the sender's organization sees them), else the
// server's own. Someone without an account signs up for a personal one,
// which lives on the server's own host, so they get that.
func (c *ctx) mailBaseURL(invitee string) string {
	var tenant string
	if c.userID != "" {
		tenant, _ = tenantOf(c.s.st.DB, c.userID)
	}
	if uid, _, ok, err := c.s.addressFor(c.s.st.DB, tenant, invitee); err == nil && ok {
		if t, err := tenantOf(c.s.st.DB, uid); err == nil {
			return c.s.orgSiteURLOrServerFor(c, t)
		}
	}
	return c.serverBaseURL()
}

// mailAppURL is the address of a sibling app for links in an email to
// invitee (see mailBaseURL and appURLFrom).
func (c *ctx) mailAppURL(app, invitee string) string {
	return appURLFrom(c.mailBaseURL(invitee), app)
}

// orgSiteURLOrServerFor is orgSiteURLOrServer for an email sent while
// answering a request: without a public URL, the server's address is the
// request's.
func (s *Server) orgSiteURLOrServerFor(c *ctx, orgID string) string {
	if u, err := s.orgSiteURL(c.Context(), orgID); err == nil && u != "" {
		return u
	}
	return c.serverBaseURL()
}
