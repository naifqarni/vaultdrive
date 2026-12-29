package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// An organization's own web address (org_domains.go) is the only place its
// accounts sign in, once it works: password and single sign-on sign-ins,
// sessions, renewals, session forks and account recovery are refused on the
// server's main address and every other host (mayUseHost, authenticate,
// authRefresh). The main address answers as it does for an unknown account
// (loginHostRefusal), so it does not tell who is a customer.
//
// "Works" means verified by the DNS check and used: one of the
// organization's accounts has reached the API there with a session
// (noteOrgHomeUsed), which only happens once the DNS, the certificate and
// the proxy all work. Until then, a half-finished setup, the main address
// stays open, so a new organization cannot be locked out by its own address.
//
// If the address stops working later (a certificate that cannot be renewed,
// a DNS change), the operator lets the organization use the main address
// again until a set time (PUT /api/organizations/{id}/domain/main-address),
// which is recorded in the audit log. Organizations without their own
// address, and personal accounts, keep the main address.

// orgHome is an organization's own address as orgHostCache keeps it.
type orgHome struct {
	used      int64 // when an account of it first used its address, 0 before
	mainUntil int64 // the operator's leave to use the main address ends then
}

// orgHomeOnly reports whether the accounts of the organization org sign in
// on its own address only.
func (s *Server) orgHomeOnly(org string) bool {
	if org == "" {
		return false
	}
	h := &s.orgHosts
	h.mu.Lock()
	home, ok := h.home[org]
	h.mu.Unlock()
	return ok && home.used != 0 && s.now().Unix() >= home.mainUntil
}

// noteOrgHomeUsed records, once, that a member of the organization org
// reached the API on the organization's own address with a full session.
// Its guests do not count: the organization did not choose them as people
// who prove its address works.
func (s *Server) noteOrgHomeUsed(c *ctx, org string) {
	r := c.r
	if host, ok := s.hostOrg(r); !ok || host != org {
		return
	}
	h := &s.orgHosts
	h.mu.Lock()
	home, ok := h.home[org]
	h.mu.Unlock()
	if !ok || home.used != 0 {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	marked, err := store.MarkOrgHomeUsed(ctx, s.st.DB, org, c.userID, s.now().Unix())
	if err != nil {
		s.log.Error("custom domains: recording the first use of an address", "org", org, "err", err)
		return
	}
	if !marked {
		// Not recorded: a guest, which doesn't count (and mustn't make every
		// server reload its hosts on each request), or another server got
		// there first, so this server's list is out of date.
		if g, err := store.GuestHost(ctx, s.st.DB, c.userID); err == nil && g == "" {
			s.reloadOrgHosts(ctx)
		}
		return
	}
	s.log.Info("custom domains: the organization's own address works; its accounts now sign in there only", "org", org)
	s.appendAudit(ctx, auditRecord{tenant: org, user: c.userID, session: c.uid, action: "org.domain_in_use", target: "organization=" + org + ",host=" + hostName(r.Host), ip: s.clientIP(r)})
	s.reloadOrgHosts(ctx)
	s.announceCacheDrop(cacheHosts, "")
}

// mainAddressMaxHours bounds the operator's leave for an organization's
// accounts to use the main address: long enough to fix a certificate or a
// DNS record, short enough that it is not forgotten.
const mainAddressMaxHours = 7 * 24

// allowMainAddress lets an organization's accounts sign in on the server's
// main address again for Hours hours, while its own address is being fixed.
func (a *adminAPI) allowMainAddress(r *http.Request) (any, error) {
	id := r.PathValue("id")
	var req struct{ Hours int64 }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1024)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	if req.Hours < 1 || req.Hours > mainAddressMaxHours {
		return nil, adminErr(http.StatusBadRequest, fmt.Sprintf("Hours must be between 1 and %d", mainAddressMaxHours))
	}
	until := a.s.now().Add(time.Duration(req.Hours) * time.Hour).Unix()
	if err := a.setMainUntil(r, id, until); err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_main_address_allowed", fmt.Sprintf("organization=%s,until=%d", id, until))
	return a.orgDomain(r)
}

// closeMainAddress ends that leave now.
func (a *adminAPI) closeMainAddress(r *http.Request) (any, error) {
	id := r.PathValue("id")
	if err := a.setMainUntil(r, id, 0); err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_main_address_closed", "organization="+id)
	return a.orgDomain(r)
}

func (a *adminAPI) setMainUntil(r *http.Request, id string, until int64) error {
	if err := store.SetOrgMainUntil(r.Context(), a.s.st.DB, id, until); errors.Is(err, store.ErrNotFound) {
		return adminErr(http.StatusNotFound, "This organization has no web address")
	} else if err != nil {
		return err
	}
	a.s.reloadOrgHosts(r.Context())
	a.s.announceCacheDrop(cacheHosts, "")
	return nil
}

// resetHomeUsed forgets that the organization's address was used, so its
// accounts can use the main address again until it is used once more: for
// an address that was marked as working before it really did.
func (a *adminAPI) resetHomeUsed(r *http.Request) (any, error) {
	id := r.PathValue("id")
	if err := store.ResetOrgHomeUsed(r.Context(), a.s.st.DB, id); errors.Is(err, store.ErrNotFound) {
		return nil, adminErr(http.StatusNotFound, "This organization has no web address")
	} else if err != nil {
		return nil, err
	}
	a.s.reloadOrgHosts(r.Context())
	a.s.announceCacheDrop(cacheHosts, "")
	a.record(r, id, "operator.org_home_reset", "organization="+id)
	return a.orgDomain(r)
}
