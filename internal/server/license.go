package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/license"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Seat licensing (docs/licensing.md).
//
// A signed license (internal/license) sets how many seats and how much
// storage a customer bought, until when. It covers either the whole server
// (scope serverScope, an on-premises install) or one organization (scope is
// its ID, an organization on a hosted server). An organization's own license
// wins over the server's for that organization's limits and state; the
// server's seats count every account on the server.
//
// Licensing is off unless the server trusts a signing key (Config.LicenseKeys):
// without one, and for a tenant no license covers, the server behaves as it
// did before, with the limits the operator configured.
//
// Seats are checked wherever an account joins: an administrator adding or
// inviting a user, a first single sign-on, a SCIM provider provisioning or
// reactivating a user, sign-up, and the operator creating an organization.
// Storage is checked wherever quota is shared out. When a license has
// expired and its grace period is over, the tenants it covers turn
// read-only: everyone can still sign in, open, download, share and delete,
// but no file, folder or user can be added, so data is never locked away.

const (
	serverScope     = ""
	licenseCacheTTL = 30 * time.Second
	// Features a license can grant (license.License.Features). A license
	// with no feature list grants them all.
	featureSSO  = "sso"
	featureSCIM = "scim"
)

// licenseCache holds the verified licenses by scope. Every node reads them
// from the database, so one installed through any node reaches the others
// within licenseCacheTTL.
type licenseCache struct {
	mu     sync.Mutex
	loaded time.Time
	scopes map[string]license.License
}

func (s *Server) licensingOn() bool { return len(s.cfg.LicenseKeys) > 0 }

// licenses returns the installed licenses that verify, by scope.
func (s *Server) licenses() map[string]license.License { return s.licensesFrom(s.st.DB) }

// licensesFrom is licenses reading through q, which inside a transaction
// must be the transaction: a handler that holds one connection must not ask
// the pool for another (docs/storage.md).
func (s *Server) licensesFrom(q querier) map[string]license.License {
	if !s.licensingOn() {
		return nil
	}
	c := &s.lic
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.scopes != nil && time.Since(c.loaded) < licenseCacheTTL {
		return c.scopes
	}
	scopes := map[string]license.License{}
	rows, err := q.Query(`SELECT scope, token FROM licenses`)
	if err != nil {
		s.log.Error("license: read", "err", err)
		return c.scopes
	}
	defer rows.Close()
	for rows.Next() {
		var scope, token string
		if err := rows.Scan(&scope, &token); err != nil {
			s.log.Error("license: read", "err", err)
			return c.scopes
		}
		l, err := license.Parse(token, s.cfg.LicenseKeys)
		if err != nil || l.Org != scope {
			s.log.Warn("license: an installed license does not verify and is ignored", "scope", scope, "err", err)
			continue
		}
		scopes[scope] = l
	}
	if rows.Err() != nil {
		return c.scopes
	}
	c.scopes, c.loaded = scopes, time.Now()
	return scopes
}

func (s *Server) forgetLicenses() {
	s.lic.mu.Lock()
	s.lic.scopes = nil
	s.lic.mu.Unlock()
}

// licenseOf is the license that sets a tenant's state: its own, else the
// server's.
func (s *Server) licenseOf(tenant string) (license.License, bool) {
	return s.licenseOfFrom(s.st.DB, tenant)
}

func (s *Server) licenseOfFrom(q querier, tenant string) (license.License, bool) {
	all := s.licensesFrom(q)
	if l, ok := all[tenant]; ok && tenant != serverScope {
		return l, true
	}
	l, ok := all[serverScope]
	return l, ok
}

// tenantReadOnly reports whether a tenant's license has run out.
func (s *Server) tenantReadOnly(q querier, tenant string) bool {
	l, ok := s.licenseOfFrom(q, tenant)
	return ok && l.State(s.now()) == license.ReadOnly
}

// featureAllowed reports whether the tenant's license grants a feature.
func (s *Server) featureAllowed(tenant, feature string) bool {
	l, ok := s.licenseOf(tenant)
	return !ok || l.Has(feature)
}

func errFeature(feature string) error {
	return errf(http.StatusForbidden, codeNotAllowed, "The license does not include "+feature)
}

var (
	// Not codeInsufficientQuota: the web clients answer that one with their
	// "storage full" screens, which would send people to buy space.
	errLicenseReadOnly = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"The license has expired. Files can still be opened, downloaded and deleted, but nothing new can be added until it is renewed")
	errNoSeats = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"All seats of the license are taken. Remove a user or extend the license")
	errNoLicensedStorage = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"The license's storage is all shared out")
)

// licenseAdminErr turns a license refusal into the operator panel's error.
func licenseAdminErr(err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		return adminErr(http.StatusConflict, ae.Message)
	}
	return err
}

// checkWritable refuses new content on a volume whose tenant is read-only.
func (s *Server) checkWritable(q querier, volumeID string) error {
	if !s.licensingOn() {
		return nil
	}
	var tenant string
	if err := q.QueryRow(`SELECT tenant_id FROM volumes WHERE id=?`, volumeID).Scan(&tenant); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil // the caller answers for a missing volume
		}
		return err
	}
	if s.tenantReadOnly(q, tenant) {
		return errLicenseReadOnly
	}
	return nil
}

// serverSeatsUsed counts the accounts a server license's seats cover:
// everyone but guests, who are other organizations' users.
func serverSeatsUsed(q querier) (int64, error) {
	var n int64
	err := q.QueryRow(`SELECT COUNT(*) FROM users WHERE guest_of=''`).Scan(&n)
	return n, err
}

// serverStorageUsed is the storage shared out on the whole server: every
// account's quota and every organization drive's.
func serverStorageUsed(q querier) (int64, error) {
	var n int64
	err := q.QueryRow(serverStorageQuery).Scan(&n)
	return n, err
}

const serverStorageQuery = `SELECT COALESCE((SELECT SUM(max_space) FROM users WHERE guest_of=''),0) +
	COALESCE((SELECT SUM(max_space) FROM volumes WHERE org_id<>'' AND state=1),0)`

// orgSeatsUsed counts an organization's users, invited ones included, as
// checkOrgCapacity does.
func orgSeatsUsed(q querier, orgID string) (int64, error) {
	var n int64
	err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=?`, orgID).Scan(&n)
	return n, err
}

// checkServerLicense checks the server license, if there is one, for one
// more account (newSeat) and growth more bytes of shared-out storage. tx
// holds the server's license lock, so two sign-ups cannot take the last
// seat together.
func (s *Server) checkServerLicense(tx *sql.Tx, newSeat bool, growth int64) error {
	l, ok := s.licensesFrom(tx)[serverScope]
	if !ok {
		return nil
	}
	if err := store.Lock(tx, "license:server"); err != nil {
		return err
	}
	if l.State(s.now()) == license.ReadOnly && (newSeat || growth > 0) {
		return errLicenseReadOnly
	}
	if newSeat && l.Seats > 0 {
		n, err := serverSeatsUsed(tx)
		if err != nil {
			return err
		}
		if n >= l.Seats {
			return errNoSeats
		}
	}
	if growth > 0 && l.Storage > 0 {
		// The whole server's drives, whichever organization the request is
		// for: a named crossing (store/scope.go), so that row-level
		// security does not hide the others.
		var n int64
		err := tx.QueryRowContext(store.System(context.Background(), "server license storage"), serverStorageQuery).Scan(&n)
		if err != nil {
			return err
		}
		if n+growth > l.Storage {
			return errNoLicensedStorage
		}
	}
	return nil
}

// checkOrgLicense checks the organization's own license, when it is read
// only, for a new seat or more storage. Its seats and storage are applied
// through orgPlan, which checkOrgCapacity already enforces.
func (s *Server) checkOrgLicense(q querier, orgID string, newSeat bool, growth int64) error {
	l, ok := s.licensesFrom(q)[orgID]
	if ok && orgID != serverScope && l.State(s.now()) == license.ReadOnly && (newSeat || growth > 0) {
		return errLicenseReadOnly
	}
	return nil
}

// InstallLicense verifies a license file and installs it for the scope it
// names, replacing the one there.
func (s *Server) InstallLicense(ctx context.Context, file string) (license.License, error) {
	return s.installLicense(ctx, file, false)
}

// errLicenseOlder: InstallLicenseAtStart found a newer license installed.
var errLicenseOlder = errors.New("a newer license is already installed")

// InstallLicenseAtStart installs the license file given at start-up
// (-license-file), unless a license issued later is installed for the same
// scope: a renewal installed in the console survives a restart with the
// old file still configured. installed is false when it was kept.
func (s *Server) InstallLicenseAtStart(ctx context.Context, file string) (l license.License, installed bool, err error) {
	l, err = s.installLicense(ctx, file, true)
	if errors.Is(err, errLicenseOlder) {
		return l, false, nil
	}
	return l, err == nil, err
}

func (s *Server) installLicense(ctx context.Context, file string, keepNewer bool) (license.License, error) {
	if !s.licensingOn() {
		return license.License{}, errors.New("licensing is off: the server trusts no license signing key")
	}
	l, err := license.Parse(file, s.cfg.LicenseKeys)
	if err != nil {
		return l, err
	}
	if l.Org != serverScope {
		var n int
		if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations WHERE id=?`, l.Org).Scan(&n); err != nil {
			return l, err
		}
		if n == 0 {
			return l, errors.New("the license is for organization " + l.Org + ", which is not on this server")
		}
	}
	if keepNewer {
		if cur, ok := s.licenseOf(l.Org); ok && cur.Issued > l.Issued {
			return cur, errLicenseOlder
		}
	}
	_, err = s.st.DB.ExecContext(ctx, `INSERT INTO licenses(scope,token,installed) VALUES(?,?,?)
		ON CONFLICT(scope) DO UPDATE SET token=excluded.token, installed=excluded.installed`, l.Org, license.Token(file), store.Now())
	s.forgetLicenses()
	return l, err
}

// licenseStatus describes a license and how much of it is used.
func (s *Server) licenseStatus(q querier, l license.License) (J, error) {
	var seats, storage int64
	var err error
	if l.Org == serverScope {
		if seats, err = serverSeatsUsed(q); err == nil {
			storage, err = serverStorageUsed(q)
		}
	} else {
		if seats, err = orgSeatsUsed(q, l.Org); err == nil {
			err = q.QueryRow(`SELECT COALESCE((SELECT SUM(COALESCE(u.max_space, m.invite_max_space, 0)) FROM org_members m
				LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=?1),0) +
				COALESCE((SELECT SUM(max_space) FROM volumes WHERE org_id=?1 AND state=1),0)`, l.Org).Scan(&storage)
		}
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	st := l.State(now)
	out := J{"ID": l.ID, "Customer": l.Customer, "OrganizationID": l.Org, "Seats": l.Seats, "SeatsUsed": seats,
		"Storage": l.Storage, "StorageUsed": storage, "Features": l.Features, "Issued": l.Issued, "Expires": l.Expires,
		"GraceDays": l.GraceDays, "State": string(st), "GraceEnds": int64(0), "DaysLeft": nil}
	if out["Features"] == nil {
		out["Features"] = []string{}
	}
	if l.Expires > 0 {
		out["GraceEnds"] = l.GraceEnds().Unix()
		end := time.Unix(l.Expires, 0)
		if st != license.Active {
			end = l.GraceEnds()
		}
		out["DaysLeft"] = max(0, int64(end.Sub(now).Hours()/24))
	}
	return out, nil
}

// orgLicenseSummary is the organization's own license in the operator's
// list of organizations, or nil.
func (s *Server) orgLicenseSummary(orgID string) any {
	s.lic.mu.Lock()
	l, ok := s.lic.scopes[orgID]
	s.lic.mu.Unlock()
	if !ok || orgID == serverScope {
		return nil
	}
	return J{"ID": l.ID, "Customer": l.Customer, "State": string(l.State(s.now())), "Seats": l.Seats, "Storage": l.Storage, "Expires": l.Expires}
}

// The operator panel's license routes (docs/licensing.md).
func (a *adminAPI) licenseRoutes(mux *adminMux) {
	a.handle(mux, "GET /api/license", a.getLicense)
	a.handle(mux, "PUT /api/license", a.putLicense)
	a.handle(mux, "DELETE /api/license", a.deleteLicense(false))
	a.handle(mux, "DELETE /api/organizations/{id}/license", a.deleteLicense(true))
}

func (a *adminAPI) getLicense(r *http.Request) (any, error) {
	all := a.s.licenses()
	out := J{"Enabled": a.s.licensingOn(), "Server": nil, "Organizations": []J{}}
	scopes := make([]string, 0, len(all))
	for k := range all {
		scopes = append(scopes, k)
	}
	sort.Strings(scopes)
	orgs := []J{}
	for _, scope := range scopes {
		st, err := a.s.licenseStatus(a.s.st.SystemQ("operator console"), all[scope])
		if err != nil {
			return nil, err
		}
		if scope == serverScope {
			out["Server"] = st
			continue
		}
		var name string
		if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT name FROM organizations WHERE id=?`, scope).Scan(&name); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		st["OrganizationName"] = name
		orgs = append(orgs, st)
	}
	out["Organizations"] = orgs
	return out, nil
}

func (a *adminAPI) putLicense(r *http.Request) (any, error) {
	var req struct{ License string }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 128<<10)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Send the license file's text as License")
	}
	if !a.s.licensingOn() {
		return nil, adminErr(http.StatusConflict, "Licensing is off: set VAULTDRIVE_LICENSE_PUBLIC_KEY, or use a build with the vendor's key")
	}
	l, err := a.s.InstallLicense(r.Context(), req.License)
	if err != nil {
		return nil, adminErr(http.StatusBadRequest, err.Error())
	}
	a.record(r, l.Org, "operator.license_install", "license="+l.ID+",customer="+l.Customer)
	return a.s.licenseStatus(a.s.st.SystemQ("operator console"), l)
}

func (a *adminAPI) deleteLicense(org bool) adminHandler {
	return func(r *http.Request) (any, error) {
		scope := serverScope
		if org {
			scope = r.PathValue("id")
		}
		res, err := a.s.st.DB.ExecContext(r.Context(), `DELETE FROM licenses WHERE scope=?`, scope)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, adminErr(http.StatusNotFound, "No license is installed there")
		}
		a.s.forgetLicenses()
		a.record(r, scope, "operator.license_remove", "scope="+scope)
		return nil, nil
	}
}

// orgLicenseRoutes: what an organization's administrators may read of the
// license that covers them.
func (s *Server) orgLicenseRoutes() {
	s.handle("GET /core/v4/organizations/license", true, s.getOrgLicense)
}

// getOrgLicense shows an organization's administrators the license that
// covers it: its own in full, or the server's state and dates only (its
// usage counts the whole server). License is null when licensing is off or
// nothing covers the organization.
func (s *Server) getOrgLicense(c *ctx) (J, error) {
	org, err := c.requireAnyOrgAdmin()
	if err != nil {
		return nil, err
	}
	l, err := s.orgLicenseView(c.db(), org.id)
	if err != nil {
		return nil, err
	}
	return J{"License": l}, nil
}

// orgLicenseView is what an organization's administrators see of the license
// that covers it (getOrgLicense, and the Subscription card of the overview),
// or nil.
func (s *Server) orgLicenseView(q store.Q, orgID string) (J, error) {
	if !s.licensingOn() {
		return nil, nil
	}
	if l, ok := s.licensesFrom(q)[orgID]; ok {
		return s.licenseStatus(q, l)
	}
	l, ok := s.licensesFrom(q)[serverScope]
	if !ok {
		return nil, nil
	}
	st := l.State(s.now())
	out := J{"ID": l.ID, "OrganizationID": serverScope, "State": string(st), "Expires": l.Expires, "GraceDays": l.GraceDays,
		"GraceEnds": int64(0), "Features": l.Features}
	if out["Features"] == nil {
		out["Features"] = []string{}
	}
	if l.Expires > 0 {
		out["GraceEnds"] = l.GraceEnds().Unix()
	}
	return out, nil
}
