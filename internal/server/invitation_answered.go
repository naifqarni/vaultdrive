package server

import (
	"sync"
	"time"
)

// answeredGrace is how long an accepted or rejected invitation still loads.
// The web client lists the invitations, then loads each one: an invitation
// answered in between (often by the same client) would otherwise fail the
// whole list with "Some invitations could not be loaded".
const answeredGrace = 2 * time.Minute

// maxAnswered bounds the memory the grace period may use.
const maxAnswered = 10000

type answeredInvitation struct {
	userID  string
	detail  J
	expires time.Time
}

// answeredInvitations holds recently answered invitations, as their invitee
// loaded them, in memory. Its zero value is ready to use.
type answeredInvitations struct {
	mu sync.Mutex
	m  map[string]answeredInvitation
}

func (a *answeredInvitations) put(id, userID string, detail J) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if a.m == nil {
		a.m = map[string]answeredInvitation{}
	}
	for k, v := range a.m {
		if now.After(v.expires) {
			delete(a.m, k)
		}
	}
	if len(a.m) >= maxAnswered {
		return
	}
	a.m[id] = answeredInvitation{userID: userID, detail: detail, expires: now.Add(answeredGrace)}
}

func (a *answeredInvitations) get(id, userID string) (J, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.m[id]
	if !ok || v.userID != userID || time.Now().After(v.expires) {
		return nil, false
	}
	return v.detail, true
}
