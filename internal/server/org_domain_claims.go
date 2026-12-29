package server

import (
	"context"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Email domains an organization has claimed (docs/architecture.md, section
// 3a). An organization claims a domain through its identity provider
// (sso_providers.domain: the addresses that sign in through it) or its
// custom domain (org_domains.domain: the host names its apps run under).
// Addresses on a claimed domain, or under it, belong to that organization:
// no other organization may give them to its members, and nobody may sign
// up with one on their own.

// domainSuffixes lists a domain and every domain above it: a.b.gov,
// b.gov, gov. A claim on b.gov covers mail.b.gov too.
func domainSuffixes(domain string) []string {
	domain = strings.Trim(strings.ToLower(strings.TrimSpace(domain)), ".")
	var out []string
	for domain != "" {
		out = append(out, domain)
		i := strings.IndexByte(domain, '.')
		if i < 0 {
			break
		}
		domain = domain[i+1:]
	}
	return out
}

// domainClaimedByOther reports whether an organization other than orgID
// claims the domain or a domain above it. orgID "" means any organization.
func domainClaimedByOther(q querier, domain, orgID string) (bool, error) {
	return store.DomainClaimedElsewhere(context.TODO(), q, domainSuffixes(domain), orgID)
}
