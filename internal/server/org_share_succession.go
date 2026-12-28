package server

// Owner succession for shares whose holder is gone.
//
// A share is managed by the person who holds it (the owner of its volume, or
// the administrator who holds an organization's shared drive) and by its
// members with full rights. When the holder is suspended, disabled in their
// organization or removed from it, and none of those managers is still
// active, nobody can invite people, change access or remove anyone any
// more, although every member keeps their access.
//
// Succession makes one of the remaining editors a manager of the share
// (full rights, permAdmin). It never moves a key: the heir must already be a
// member, so they already hold their own copy of the share passphrase's key
// packet, encrypted by whoever invited them. The server cannot give access
// to anyone who does not have it, and succession does not try to: an
// administrator who is not a member cannot make themselves one. Viewers are
// never heirs: managing a share includes writing to it, which the holder
// did not give them.
//
// What belongs to the organization, and so may be handed over:
//
//   - its shared drives, and shares of folders inside them, while their
//     holder is suspended, disabled or removed;
//   - the shares of an account the organization made and then closed
//     (users.closed_org), while it stays closed.
//
// Never the personal drive of anyone still open: someone who joined with
// their own account keeps their own files out of the organization's reach,
// and disabling or suspending a person must not hand their shares to the
// administrator who did it.
//
// Who may name the heir:
//
//   - an administrator of the share's organization, for any other remaining
//     editor of that organization, after confirming their password; never
//     for themselves, not even when they are the first editor left (they
//     could get there by disabling the editors ranked above them);
//   - the remaining member with the highest role (editor, then the longest
//     member), for themselves, only once the holder was removed: a
//     suspension may be lifted, and only an administrator decides to act
//     before then.
//
// Heirs are active members of the organization the share belongs to: never
// guests, people of a linked organization or suspended accounts. Every
// succession is in the organization's audit log (drive.share_succession),
// with the heir, their previous role and how the holder stood.
// See docs/share-succession.md.
//
// Both routes read and write under a named system scope (successionScope):
// a closed account's volumes are in the account's own tenant once it left
// the organization, so the caller's tenant scope does not reach them. The
// handlers check, before anything is shown or changed, that the share
// belongs to the caller's organization.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// successionScope is the context succession runs in. See above.
func successionScope(c *ctx) context.Context {
	return store.System(c.Context(), "share succession: shares of an organization's closed accounts and drives")
}

func (s *Server) shareSuccessionRoutes() {
	s.handle("GET /drive/v2/organization/orphaned-shares", true, s.listOrphanedShares)
	s.handle("POST /drive/v2/shares/{shareID}/members/{memberID}/succession", true, s.succeedShare)
}

// How the holder of a share stands, for succession.
const (
	holderActive    = ""
	holderSuspended = "suspended" // by the operator or the directory (SCIM, single sign-on)
	holderDisabled  = "disabled"  // by an organization administrator
	holderRemoved   = "removed"   // the account was closed, or left the organization
)

type orphanCandidate struct {
	memberID, userID, email string
	perms                   int
	created                 int64
}

type orphanShare struct {
	id, volumeID, linkID, orgID string
	holderID, holderState       string
	creator, driveName          string
	drive                       bool
	managed                     bool // an active person other than the holder manages it
	candidates                  []orphanCandidate
}

// orphaned reports whether the share needs a successor.
func (o *orphanShare) orphaned() bool { return o.holderState != holderActive && !o.managed }

// userState says how a user stands: suspended, disabled in the
// organization they are in, removed (closed, gone, or not in orgID when
// orgID is given), or active.
func userState(q querier, userID, orgID string) (string, error) {
	var name, closed string
	var suspended int64
	err := q.QueryRow(`SELECT name, suspended, closed_org FROM users WHERE id=?`, userID).Scan(&name, &suspended, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return holderRemoved, nil
	}
	if err != nil {
		return "", err
	}
	if name == "deleted-"+userID {
		return holderRemoved, nil
	}
	var state int
	var org string
	err = q.QueryRow(`SELECT org_id, state FROM org_members WHERE user_id=?`, userID).Scan(&org, &state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if orgID != "" {
			return holderRemoved, nil
		}
		state = memberStateEnabled
	case err != nil:
		return "", err
	case orgID != "" && org != orgID:
		return holderRemoved, nil
	}
	if suspended != 0 {
		return holderSuspended, nil
	}
	if state != memberStateEnabled {
		return holderDisabled, nil
	}
	return holderActive, nil
}

// loadOrphanShare loads a share with what succession needs to know about it:
// its organization, how its holder stands, whether anyone active still
// manages it, and the members who could succeed. A share that succession
// does not apply to (not a standard share or a shared drive, a deleted
// drive, a share outside any organization) is not found.
func loadOrphanShare(q querier, shareID string) (*orphanShare, error) {
	o := &orphanShare{id: shareID}
	var shareType int
	var volOrg, volName, closed string
	var volState int
	// closed_org counts only while the account is still closed.
	err := q.QueryRow(`SELECT s.volume_id, s.link_id, s.type, s.creator, v.user_id, v.org_id, v.name, v.state,
			CASE WHEN u.name='deleted-'||u.id THEN u.closed_org ELSE '' END, (v.share_id=s.id)
		FROM shares s JOIN volumes v ON v.id=s.volume_id LEFT JOIN users u ON u.id=v.user_id WHERE s.id=?`, shareID).
		Scan(&o.volumeID, &o.linkID, &shareType, &o.creator, &o.holderID, &volOrg, &volName, &volState, &closed, &o.drive)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	o.drive = o.drive && shareType == 1 && volOrg != ""
	switch {
	case volOrg != "":
		// A shared drive, or a share of a folder inside one: the drive's
		// organization, while the drive exists.
		if volState != 1 || (shareType != shareStandard && !o.drive) {
			return nil, errNotFound
		}
		o.orgID, o.driveName = volOrg, volName
	case shareType != shareStandard:
		return nil, errNotFound
	case closed != "":
		// The personal drive of an account the organization closed.
		o.orgID = closed
	default:
		// Anyone else's personal drive is theirs alone.
		return nil, errNotFound
	}
	if o.orgID == "" {
		return nil, errNotFound
	}
	if o.holderState, err = userState(q, o.holderID, o.orgID); err != nil {
		return nil, err
	}
	// The holder's own address when the account still has one: the share's
	// creator may be someone else (a drive handed over, a folder shared from
	// inside a drive).
	var holderEmail string
	if err := q.QueryRow(`SELECT email FROM addresses WHERE user_id=? ORDER BY ord, id LIMIT 1`, o.holderID).Scan(&holderEmail); err == nil {
		o.creator = holderEmail
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := q.Query(`SELECT m.id, m.user_id, m.email, `+memberPermsSQL+`, m.created
		FROM members m JOIN shares s ON s.id=m.share_id WHERE m.share_id=? ORDER BY m.created, m.id`, shareID)
	if err != nil {
		return nil, err
	}
	var all []orphanCandidate
	for rows.Next() {
		var m orphanCandidate
		if err := rows.Scan(&m.memberID, &m.userID, &m.email, &m.perms, &m.created); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, m := range all {
		if m.userID == o.holderID {
			continue
		}
		// A manager who is active anywhere still manages the share.
		if m.perms&permAdmin == permAdmin {
			st, err := userState(q, m.userID, "")
			if err != nil {
				return nil, err
			}
			if st == holderActive {
				o.managed = true
			}
		}
		st, err := userState(q, m.userID, o.orgID)
		if err != nil {
			return nil, err
		}
		// Only editors: managing a share includes writing to it.
		if st == holderActive && m.perms&permWrite == permWrite {
			o.candidates = append(o.candidates, m)
		}
	}
	// Highest role first, then the longest member.
	for i := 1; i < len(o.candidates); i++ {
		for j := i; j > 0 && o.candidates[j].perms > o.candidates[j-1].perms; j-- {
			o.candidates[j], o.candidates[j-1] = o.candidates[j-1], o.candidates[j]
		}
	}
	return o, nil
}

// listOrphanedShares lists, for an administrator of the organization, the
// shares and shared drives of the organization that need a successor, with
// the members who could succeed. Names of files and folders are encrypted,
// so a share is described by its holder's address and, for a drive, the
// drive's name.
func (s *Server) listOrphanedShares(c *ctx) (J, error) {
	errAdmin := errf(http.StatusForbidden, codeNotAllowed, "Only organization administrators can do this")
	if !s.planEnabled() || c.notGuest() != nil {
		return nil, errAdmin
	}
	// findOrg, not orgOf: listing makes no organization of one.
	db := s.st.With(successionScope(c))
	org, err := s.findOrg(db, c.userID)
	if errors.Is(err, store.ErrNotFound) {
		return J{"Shares": []J{}}, nil
	}
	if err != nil {
		return nil, err
	}
	// Taking over a departed holder's shares is managing users.
	if ok, err := c.orgAdminMay(db, org, "account.user.update"); err != nil {
		return nil, err
	} else if !ok {
		return nil, errAdmin
	}
	if st, err := userState(db, c.userID, org.id); err != nil || st != holderActive {
		return nil, errAdmin
	}
	// Shares whose holder is not active: suspended, disabled, closed, gone.
	rows, err := db.Query(`SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id
		LEFT JOIN users u ON u.id=v.user_id LEFT JOIN org_members om ON om.user_id=v.user_id
		WHERE (v.org_id=? AND v.state=1 AND (s.type=? OR v.share_id=s.id)
			AND (u.id IS NULL OR u.suspended<>0 OR u.closed_org<>'' OR om.state<>? OR om.org_id IS NULL OR om.org_id<>?))
		OR (v.org_id='' AND s.type=? AND u.closed_org=? AND u.name='deleted-'||u.id)
		ORDER BY s.created, s.id`, org.id, shareStandard, memberStateEnabled, org.id, shareStandard, org.id)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		o, err := loadOrphanShare(db, id)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// A closed account's share nobody can take over is not shown: it
		// would only tell who the person shared with.
		if o.orgID != org.id || !o.orphaned() || (!o.drive && len(o.candidates) == 0) {
			continue
		}
		cands := []J{}
		for _, m := range o.candidates {
			// An administrator never names themselves.
			if m.userID == c.userID {
				continue
			}
			cands = append(cands, J{"MemberID": m.memberID, "Email": m.email, "Permissions": m.perms, "InviteTime": m.created})
		}
		kind := "share"
		if o.drive {
			kind = "drive"
		}
		out = append(out, J{"ShareID": o.id, "VolumeID": o.volumeID, "LinkID": o.linkID, "Kind": kind,
			"DriveName": o.driveName, "HolderEmail": o.creator, "HolderState": o.holderState, "Candidates": cands})
	}
	return J{"Shares": out}, nil
}

var (
	errShareHasOwner = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"This share still has an owner or a manager. Only a share nobody can manage any more can be handed over.")
	errNotACandidate = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"Only a member of the share who is an active member of the organization can take it over. The server cannot give access to anyone else.")
	errNotYourTurn = errf(http.StatusForbidden, codeNotAllowed,
		"Only an organization administrator, or the remaining member with the highest role once the owner was removed, can take over this share.")
	errSuccessionPassword = errors.New("share succession: password needed")
	errNotYourself        = errf(http.StatusForbidden, codeNotAllowed,
		"An administrator cannot make themselves the manager. Ask another administrator.")
)

// succeedShare makes a remaining member the manager of a share nobody can
// manage any more. See the top of this file for who may.
func (s *Server) succeedShare(c *ctx) (J, error) {
	if !s.planEnabled() {
		return nil, errNotFound
	}
	if err := c.notGuest(); err != nil {
		return nil, errNotFound
	}
	var proof srpProof
	if c.r.ContentLength != 0 {
		if err := c.body(&proof); err != nil {
			return nil, err
		}
	}
	shareID, memberID := c.r.PathValue("shareID"), c.r.PathValue("memberID")
	// An administrator's grant needs the password. It is checked outside
	// the transaction (it has its own database work), and the transaction
	// runs again once it was given.
	asked := false
	run := func(tx *sql.Tx) error {
		// One succession at a time per share, also on Postgres: whoever
		// comes second sees the share managed.
		if _, err := tx.Exec(`UPDATE shares SET created=created WHERE id=?`, shareID); err != nil {
			return err
		}
		o, err := loadOrphanShare(tx, shareID)
		if err != nil {
			return err
		}
		// isAdmin: an administrator of the share's organization, whatever
		// their roles, who never names themselves. admin: one whose roles
		// let them act as one here.
		admin, isAdmin := false, false
		if m, err := s.findOrg(tx, c.userID); err == nil {
			isAdmin = m.id == o.orgID && m.isAdmin()
			if isAdmin {
				if admin, err = c.orgAdminMay(tx, m, "account.user.update"); err != nil {
					return err
				}
			}
			if admin {
				if st, err := userState(tx, c.userID, o.orgID); err != nil || st != holderActive {
					admin = false
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var self *orphanCandidate
		for i := range o.candidates {
			if o.candidates[i].userID == c.userID {
				self = &o.candidates[i]
			}
		}
		// Anyone else learns nothing about the share.
		if !admin && self == nil {
			return errNotFound
		}
		if !o.orphaned() {
			return errShareHasOwner
		}
		var heir *orphanCandidate
		for i := range o.candidates {
			if o.candidates[i].memberID == memberID {
				heir = &o.candidates[i]
			}
		}
		if heir == nil {
			return errNotACandidate
		}
		selfTurn := heir == self && o.holderState == holderRemoved && heir == &o.candidates[0]
		switch {
		case heir == self && isAdmin:
			// Not even on their own turn: an administrator could make it
			// their turn by disabling the editors ranked above them.
			return errNotYourself
		case selfTurn:
		case !admin:
			return errNotYourTurn
		default:
			if !asked {
				return errSuccessionPassword
			}
		}
		if err := changed(tx.Exec(`UPDATE members SET permissions=? WHERE id=? AND share_id=?`, permAdmin, heir.memberID, o.id)); err != nil {
			return err
		}
		if err := appendAuditTx(tx, auditRecord{tenant: o.orgID, user: c.userID, session: c.uid, action: "drive.share_succession",
			target: fmt.Sprintf("shareID=%s,memberID=%s,heir=%s,from=%d,holder=%s,holderState=%s", o.id, heir.memberID, heir.userID, heir.perms, o.holderID, o.holderState),
			ip:     s.clientIP(c.r), requestID: obs.RequestID(c.Context())}); err != nil {
			return err
		}
		if err := notifyShareMembers(tx, `s.id=?`, o.id); err != nil {
			return err
		}
		if o.drive {
			return addUserEvent(tx, heir.userID, userEventOrg)
		}
		return nil
	}
	err := s.st.TxContext(successionScope(c), run)
	if errors.Is(err, errSuccessionPassword) {
		if err := c.requirePasswordScope(proof); err != nil {
			return nil, err
		}
		asked = true
		err = s.st.TxContext(successionScope(c), run)
	}
	if err != nil {
		return nil, err
	}
	return J{"ShareID": shareID, "MemberID": memberID, "Permissions": permAdmin}, nil
}
