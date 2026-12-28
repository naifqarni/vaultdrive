package server

import (
	"context"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Copies of organization settings that each server keeps for a few seconds
// (network allow-lists, session rules, verified custom domains) are dropped
// on every server when one of them changes the setting: the server that
// changes it says so over Postgres NOTIFY (store.Notify), and every server
// listening (RunCacheSync) drops its copy. Their TTLs stay as a backstop for
// a message missed while a server was not listening; a listener that
// reconnects drops everything.

const cacheChannel = "vaultdrive_cache"

// Kinds of cache message: "<kind>:<key>".
const (
	cacheNetwork = "network"  // key: organization (tenant)
	cacheSession = "session"  // key: organization (tenant)
	cacheHosts   = "orghosts" // no key: reload the verified domains
)

// RunCacheSync listens for other servers' cache messages until ctx ends.
func (s *Server) RunCacheSync(ctx context.Context) {
	s.st.Listen(ctx, cacheChannel, s.dropCaches, s.cacheMessage)
}

// announceCacheDrop tells every server, this one included once it hears
// it, to drop its copy of kind for key. The caller drops its own copy
// first, so one server needs no listener.
func (s *Server) announceCacheDrop(kind, key string) {
	ctx, cancel := context.WithTimeout(store.System(context.Background(), "cache sync"), 5*time.Second)
	defer cancel()
	if err := store.Notify(ctx, s.st.With(ctx), cacheChannel, kind+":"+key); err != nil {
		s.log.Error("cache sync: telling the other servers", "kind", kind, "err", err)
	}
}

func (s *Server) cacheMessage(payload string) {
	kind, key, _ := strings.Cut(payload, ":")
	switch kind {
	case cacheNetwork:
		s.dropNetworkPolicy(key)
	case cacheSession:
		s.dropSessionPolicy(key)
	case cacheHosts:
		s.expireOrgHosts()
	}
}

// dropCaches drops every copy: messages may have been missed.
func (s *Server) dropCaches() {
	s.networks.mu.Lock()
	s.networks.policies = nil
	s.networks.mu.Unlock()
	s.sessionPolicies.mu.Lock()
	s.sessionPolicies.policies = nil
	s.sessionPolicies.mu.Unlock()
	s.expireOrgHosts()
}

// expireOrgHosts makes the next request reload the verified domains.
func (s *Server) expireOrgHosts() {
	s.orgHosts.mu.Lock()
	s.orgHosts.loaded = time.Time{}
	s.orgHosts.mu.Unlock()
}
