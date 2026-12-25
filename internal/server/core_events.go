package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Account-level (core) events, served on core/v4, v5 and v6 events.
//
// Drive changes travel on the per-volume streams. The core stream tells a
// user (docs/server-behavior.md 5.11):
//
//   - their User object or used space changed: the response then carries
//     User, UsedSpace, UsedDriveSpace and ProductUsedSpace, which Windows uses
//     for its quota display;
//   - their settings changed (including 2FA): UserSettings, the whole object
//     as GET /core/v4/settings shows it;
//   - an address or its keys changed: Addresses, [{ID, Action, Address}]
//     with the address as GET /core/v4/addresses shows it (Action 2), or
//     {ID, Action: 0} for an address the user no longer has;
//   - they gained or lost access to a share: the response then carries
//     DriveShareRefresh {Action: 2}, which makes the SDK and Android reload
//     the shared-with-me list.
//
// The fields are flat on the response, as in Proton's core events. Several
// events in one page are folded into one response.
//
// core/v6 answers in the v6 layout instead (coreEventsV6 below): the
// changed objects are only named, as [{ID, Action}] lists, and the client
// fetches them.

const (
	userEventUser  = 1 // the User object or used space changed
	userEventShare = 2 // access to a share was gained, lost or changed
	userEventOrg   = 3 // the organization or its members changed
	// userEventContacts = 4 is in contact_groups.go.
	userEventSettings = 5 // the UserSettings object changed
	userEventAddress  = 6 // an address or its keys changed (target: address ID)
	// userEventCalendar* = 10 to 12 are in calendar.go.
	userEventOutgoingAccess = 13 // a recovery contact of the user's changed (target: access ID)
	userEventIncomingAccess = 14 // an access naming the user as contact changed (target: access ID)

	coreEventsPage  = 100
	refreshAll      = 255 // core Refresh bitmask: reload everything
	refreshContacts = 2   // core Refresh bit: reload contacts
)

// addUserEvent records an account-level event for a user.
func addUserEvent(q querier, userID string, kind int) error {
	return addUserEventTarget(q, userID, kind, "")
}

// addUserEventTarget records an account-level event about one object.
func addUserEventTarget(q querier, userID string, kind int, target string) error {
	if userID == "" {
		return nil
	}
	// Readers page by event ID, so one user's events commit in ID order.
	if err := store.Lock(q, "user_events:"+userID); err != nil {
		return err
	}
	_, err := q.Exec(`INSERT INTO user_events(user_id,kind,target,created) VALUES(?,?,?,?)`, userID, kind, target, store.Now())
	return err
}

// notifyShareMembers records a share-access event for every member of the
// shares selected by where (a condition on the shares table, aliased s).
func notifyShareMembers(q querier, where string, args ...any) error {
	return notifyUsers(q, `SELECT DISTINCT m.user_id FROM members m JOIN shares s ON s.id=m.share_id WHERE `+where, args...)
}

// notifyInvitees does the same for the people with a pending invitation to
// those shares, whose lists show the invitation.
func notifyInvitees(q querier, where string, args ...any) error {
	return notifyUsers(q, `SELECT DISTINCT i.invitee_user_id FROM invitations i JOIN shares s ON s.id=i.share_id WHERE `+where, args...)
}

// notifyUsers records a share-access event for each user the query selects.
func notifyUsers(q querier, query string, args ...any) error {
	rows, err := q.Query(query, args...)
	if err != nil {
		return err
	}
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range users {
		if err := addUserEvent(q, u, userEventShare); err != nil {
			return err
		}
	}
	return nil
}

// notifySharedItemMembers tells the members of the shares on a link that it
// left or came back to their Shared with me: trashing a shared item hides
// it from them, restoring it shows it again. Their apps reload that list
// on DriveShareRefresh; they do not follow the owner's volume events.
func notifySharedItemMembers(q querier, volumeID, linkID string) error {
	return notifyShareMembers(q, `s.volume_id=? AND s.link_id=? AND s.type<>1`, volumeID, linkID)
}

// latestUserEvent is the newest core event ID of a user, as clients store it.
func (s *Server) latestUserEvent(userID string) (string, error) {
	var id int64
	err := s.st.DB.QueryRow(`SELECT COALESCE(MAX(id),0) FROM user_events WHERE user_id=?`, userID).Scan(&id)
	return strconv.FormatInt(id, 10), err
}

// accountState is what the core event loop compares between polls: hashes
// of the User object, of the UserSettings object, and of each address as
// GET /core/v4/addresses shows it (with its keys).
type accountState struct {
	user, settings string
	addresses      map[string]string // address ID -> hash
}

func hashJSON(v any) (string, error) {
	b, err := json.Marshal(v) // map keys are sorted, so this is stable
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (s *Server) accountState(c *ctx) (accountState, error) {
	var st accountState
	u, err := s.userJSON(c.db(), c.userID)
	if err != nil {
		return st, err
	}
	if st.user, err = hashJSON(u); err != nil {
		return st, err
	}
	settings, err := s.loadSettings(c.userID)
	if err != nil {
		return st, err
	}
	if st.settings, err = hashJSON(settings); err != nil {
		return st, err
	}
	addrs, err := s.addressList(c)
	if err != nil {
		return st, err
	}
	st.addresses = make(map[string]string, len(addrs))
	for _, a := range addrs {
		// Type and DomainID depend on the host the request came in on when
		// the server has no configured domain, so they stay out of the hash:
		// polling through two host names would otherwise announce every
		// address on every poll.
		h := make(J, len(a))
		for k, v := range a {
			if k != "Type" && k != "DomainID" {
				h[k] = v
			}
		}
		if st.addresses[a["ID"].(string)], err = hashJSON(h); err != nil {
			return st, err
		}
	}
	return st, nil
}

// checkUserChanged compares the caller's User object, settings and
// addresses with the ones last announced, and records a user event for each
// that differs: userEventUser, userEventSettings, and userEventAddress with
// the address ID as target. Used space changes through uploads, deletes,
// copies and restores; settings through the settings, password, recovery
// and 2FA routes; addresses and their keys through the key routes, address
// settings and an organization admin's changes to a member. Comparing here
// catches all of them without hooking every write, and only ever looks at
// the caller's own account, so an event reaches no one else.
func (s *Server) checkUserChanged(c *ctx) error {
	now, err := s.accountState(c)
	if err != nil {
		return err
	}
	addrs, err := json.Marshal(now.addresses)
	if err != nil {
		return err
	}
	userID := c.userID
	// Most polls find nothing changed: answer those with a read, since a
	// transaction takes the database's write lock and every poll would
	// queue behind every write.
	var seenUser, seenSettings, seenAddrs string
	if err := c.db().QueryRow(`SELECT hash, settings, addresses FROM user_snapshots WHERE user_id=?`, userID).
		Scan(&seenUser, &seenSettings, &seenAddrs); err == nil &&
		seenUser == now.user && seenSettings == now.settings && seenAddrs == string(addrs) {
		return nil
	}
	return s.st.TxContext(store.WithLocks(context.WithoutCancel(c.Context()), "user:"+userID), func(tx *sql.Tx) error {
		var oldUser, oldSettings, oldAddrs string
		err := tx.QueryRow(`SELECT hash, settings, addresses FROM user_snapshots WHERE user_id=?`, userID).
			Scan(&oldUser, &oldSettings, &oldAddrs)
		if errors.Is(err, sql.ErrNoRows) {
			// First look: the client fetched the user when it signed in.
			_, err = tx.Exec(`INSERT INTO user_snapshots(user_id,hash,settings,addresses) VALUES(?,?,?,?)`,
				userID, now.user, now.settings, string(addrs))
			return err
		}
		if err != nil {
			return err
		}
		if oldUser == now.user && oldSettings == now.settings && oldAddrs == string(addrs) {
			return nil
		}
		if _, err := tx.Exec(`UPDATE user_snapshots SET hash=?, settings=?, addresses=? WHERE user_id=?`,
			now.user, now.settings, string(addrs), userID); err != nil {
			return err
		}
		if oldUser != now.user {
			if err := addUserEvent(tx, userID, userEventUser); err != nil {
				return err
			}
		}
		// '' is a snapshot from before settings and addresses were
		// compared: that first look records nothing, like a new snapshot.
		if oldSettings != "" && oldSettings != now.settings {
			if err := addUserEvent(tx, userID, userEventSettings); err != nil {
				return err
			}
		}
		if oldAddrs == "" || oldAddrs == string(addrs) {
			return nil
		}
		old := map[string]string{}
		if err := json.Unmarshal([]byte(oldAddrs), &old); err != nil {
			return err
		}
		var changed []string
		for id, h := range now.addresses {
			if old[id] != h {
				changed = append(changed, id)
			}
		}
		for id := range old {
			if _, ok := now.addresses[id]; !ok {
				changed = append(changed, id)
			}
		}
		sort.Strings(changed)
		for _, id := range changed {
			if err := addUserEventTarget(tx, userID, userEventAddress, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Server) coreLatestEvent(c *ctx) (J, error) {
	if err := s.checkUserChanged(c); err != nil {
		return nil, err
	}
	id, err := s.latestUserEvent(c.userID)
	if err != nil {
		return nil, err
	}
	return J{"EventID": id}, nil
}

// coreEventPage is one page of a user's core events: the events after the
// cursor, folded by kind.
type coreEventPage struct {
	since, last int64
	more        bool
	kinds       map[int]bool
	groups      []string         // contact groups named (userEventContacts)
	addresses   []string         // address IDs named (userEventAddress), each once
	calTargets  map[int][]string // calendar and delegated access events by kind (targetedKind)
	refresh     J                // set when the client must reload everything
}

// readCoreEvents reads the page after the cursor in the request path.
func (s *Server) readCoreEvents(c *ctx) (*coreEventPage, error) {
	latest, err := s.latestUserEvent(c.userID)
	if err != nil {
		return nil, err
	}
	since, perr := strconv.ParseInt(strings.TrimSpace(c.r.PathValue("id")), 10, 64)
	// The newest event of this user, not of the server: compared with the
	// server-wide counter, a cursor would tell any user how much every
	// other tenant is doing.
	newest, _ := strconv.ParseInt(latest, 10, 64)
	if perr != nil || since < 0 || since > newest {
		// A cursor this server never issued: the client reloads everything.
		return &coreEventPage{refresh: J{"EventID": latest, "More": 0, "Refresh": refreshAll}}, nil
	}
	if err := s.checkUserChanged(c); err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT id, kind, target FROM user_events WHERE user_id=? AND id>? ORDER BY id LIMIT ?`,
		c.userID, since, coreEventsPage+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	p := &coreEventPage{since: since, last: since, kinds: map[int]bool{}, calTargets: map[int][]string{}}
	seenAddr := map[string]bool{}
	n := 0
	for rows.Next() {
		var id int64
		var kind int
		var target string
		if err := rows.Scan(&id, &kind, &target); err != nil {
			return nil, err
		}
		if n == coreEventsPage {
			p.more = true
			break
		}
		n++
		p.last = id
		p.kinds[kind] = true
		if kind == userEventContacts && target != "" {
			p.groups = append(p.groups, target)
		}
		if kind == userEventAddress && target != "" && !seenAddr[target] {
			seenAddr[target] = true
			p.addresses = append(p.addresses, target)
		}
		if targetedKind(kind) {
			p.calTargets[kind] = append(p.calTargets[kind], target)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// Retention deleted events after this cursor (retention.go): reload
	// everything. Read after the page, so a deletion meanwhile is noticed.
	if floor, err := eventFloor(s.st.DB, coreSyncLog.prefix, c.userID); err != nil {
		return nil, err
	} else if since < floor {
		return &coreEventPage{refresh: J{"EventID": latest, "More": 0, "Refresh": refreshAll}}, nil
	}
	return p, nil
}

// targetedKind says whether events of a kind name their objects: the
// calendar kinds and the delegated access kinds.
func targetedKind(kind int) bool {
	return (kind >= userEventCalendar && kind <= userEventCalendarUserSettings) ||
		kind == userEventOutgoingAccess || kind == userEventIncomingAccess
}

func (p *coreEventPage) header() J {
	more := 0
	if p.more {
		more = 1
	}
	return J{"EventID": strconv.FormatInt(p.last, 10), "More": more, "Refresh": 0}
}

// addressEvents names the page's addresses with what the caller has now:
// Action 2 (update, which the clients also apply to an address they don't
// have yet) for an address of the caller's, 0 (delete) for one they no
// longer have. full adds the address itself, for v4 and v5.
func (s *Server) addressEvents(c *ctx, ids []string, full bool) ([]J, error) {
	list, err := s.addressList(c)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]J, len(list))
	for _, a := range list {
		byID[a["ID"].(string)] = a
	}
	out := make([]J, 0, len(ids))
	for _, id := range ids {
		a, ok := byID[id]
		switch {
		case !ok:
			out = append(out, J{"ID": id, "Action": eventActionDelete})
		case full:
			out = append(out, J{"ID": id, "Action": eventActionUpdate, "Address": a})
		default:
			out = append(out, J{"ID": id, "Action": eventActionUpdate})
		}
	}
	return out, nil
}

// Actions of the items in core event lists (EVENT_ACTIONS in the clients).
const (
	eventActionDelete = 0
	eventActionUpdate = 2
)

func (s *Server) coreEvents(c *ctx) (J, error) {
	p, err := s.readCoreEvents(c)
	if err != nil || p.refresh != nil {
		return p.refreshOr(err)
	}
	res := p.header()
	if p.kinds[userEventUser] {
		u, err := s.userJSON(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		res["User"] = u
		res["UsedSpace"] = u["UsedSpace"]
		res["UsedDriveSpace"] = u["UsedDriveSpace"]
		res["ProductUsedSpace"] = u["ProductUsedSpace"]
	}
	if p.kinds[userEventSettings] {
		st, err := s.loadSettings(c.userID)
		if err != nil {
			return nil, err
		}
		res["UserSettings"] = st
	}
	if len(p.addresses) > 0 {
		a, err := s.addressEvents(c, p.addresses, true)
		if err != nil {
			return nil, err
		}
		res["Addresses"] = a
	}
	if p.kinds[userEventOrg] && s.planEnabled() {
		o, err := s.organizationJSON(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		res["Organization"] = o
	}
	if p.kinds[userEventShare] {
		res["DriveShareRefresh"] = J{"Action": 2}
	}
	if p.kinds[userEventContacts] {
		// The apps reload contacts and contact emails, and update the
		// contact groups named (contact_groups.go).
		res["Refresh"] = refreshContacts
		labels, err := s.contactGroupEvents(c.db(), c.userID, p.groups)
		if err != nil {
			return nil, err
		}
		if len(labels) > 0 {
			res["Labels"] = labels
		}
	}
	if len(p.calTargets) > 0 {
		if err := s.calendarCoreEvents(c.db(), c.userID, p.calTargets, res); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func (p *coreEventPage) refreshOr(err error) (J, error) {
	if err != nil {
		return nil, err
	}
	return p.refresh, nil
}

// coreEventsV6 answers GET /core/v6/events/{id} in the v6 layout the
// Account app reads (CoreEventV6Response, packages/shared/lib/api/events.ts):
// each changed kind of object is a list of [{ID, Action}], and the app
// fetches the objects named (user/eventLoopV6.ts, userSettings/eventLoopV6.ts,
// addresses/eventLoopV6.ts, organization/eventLoopV6.ts). The cursor is the
// same as v4's and v5's.
//
// More and Refresh stay integers: the web app only tests them for truth,
// while the C# SDK, which polls v6 too, reads More as a number and Refresh
// as a bitmask (EventListResponse.cs), and so does its UsedSpace and
// UsedDriveSpace, which are kept. A truthy Refresh makes the web app reload
// the page, so it is set only when everything must be reloaded. Contacts,
// labels and calendars have v6 streams of their own, and shared-with-me is
// not read on v6, so those are not sent here.
func (s *Server) coreEventsV6(c *ctx) (J, error) {
	p, err := s.readCoreEvents(c)
	if err != nil || p.refresh != nil {
		return p.refreshOr(err)
	}
	res := p.header()
	if p.kinds[userEventUser] {
		u, err := s.userJSON(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		res["Users"] = []J{{"ID": c.userID, "Action": eventActionUpdate}}
		res["UsedSpace"] = u["UsedSpace"]
		res["UsedDriveSpace"] = u["UsedDriveSpace"]
	}
	if p.kinds[userEventSettings] {
		res["UserSettings"] = []J{{"ID": c.userID, "Action": eventActionUpdate}}
	}
	if len(p.addresses) > 0 {
		a, err := s.addressEvents(c, p.addresses, false)
		if err != nil {
			return nil, err
		}
		res["Addresses"] = a
	}
	if p.kinds[userEventOrg] && s.planEnabled() {
		o, err := s.organizationJSON(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		res["Organizations"] = []J{{"ID": o["ID"], "Action": eventActionUpdate}}
	}
	// Recovery contacts (delegatedAccess/eventLoopV6.ts).
	if err := delegatedAccessEvents(c.db(), c.userID, p.calTargets, res); err != nil {
		return nil, err
	}
	return res, nil
}
