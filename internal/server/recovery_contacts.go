package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Data recovery contacts: Proton's delegated access of the "social
// recovery" type (packages/account/delegatedAccess in the web clients).
//
//  1. The owner adds a contact, another account of this server
//     (POST account/v1/access). Their client makes a random token, encrypts
//     it to the contact's address key, signed with the owner's address key,
//     and sends copies of the owner's user keys locked with the token.
//  2. After a password reset by email or text message (account_reset_email.go)
//     the owner's old keys are inactive. The owner asks a contact for help
//     (PUT account/v1/access/{id}/recover); the contact is told by email.
//  3. The contact approves: their client reads the token encrypted to them
//     (GET .../token), and sends it back re-encrypted to the owner's new
//     address key (PUT .../token).
//  4. The owner's client reads the locked copies and the re-encrypted token
//     (GET .../keys), unlocks the old keys and reactivates them with
//     PUT core/v4/keys/user/{id} (account_extras.go), then sends new copies
//     under a new token (PUT account/v1/access/{id}), which ends the request.
//
// The server never has the token or the keys in clear: it stores what the
// clients send, checks that it is the right kind of OpenPGP data addressed
// to the right keys, and gives each side only its part: the contact the
// token encrypted to them, and only once asked; the owner the copies and
// the token re-encrypted to them, and only once a contact approved.
//
// Emergency access (the other type, which lets a contact sign in as the
// owner after a wait) is not offered: an access of that type is refused, as
// is signing in through one (refused_web.go).
//
// Against attackers:
//   - Adding a contact needs the password scope and the second factor. A
//     contact is an account the owner's organization may reach, in the same
//     organization when the owner shares one with others, never the owner,
//     a guest or a closed account; at most maxRecoveryContacts of them.
//   - Accounts that sign in through single sign-on and members whose
//     organization manages their keys have none: their administrator
//     recovers them. Sessions an administrator opened as a member act on
//     no access.
//   - Every access is found by its ID together with the caller's side of
//     it, so another account gets the same "does not exist" for an access
//     that is not theirs as for one that does not exist. A contact can't
//     read the owner's locked keys, and nothing here signs anyone in.
//   - Asking for help needs old keys to recover (an inactive user key the
//     access holds a copy of), is limited per owner, and is told to the
//     owner too, so that someone who took over the account by its recovery
//     email is seen. The owner is told by email when a contact is added,
//     removed, asked and approves; the contact when added and asked.
//   - Deleting an account removes its accesses both ways (userdelete.go).
const (
	accessTypeEmergency = 1
	accessTypeRecovery  = 2

	accessStateDisabled    = 0
	accessStateEnabled     = 1
	accessStateRecoverable = 3

	// maxRecoveryContacts is the clients' maxOutgoingRecoveryContacts.
	maxRecoveryContacts = 5
	// maxAccessMessage caps the armored token messages.
	maxAccessMessage = 16 << 10
	// maxAccessUserKeys caps the user key copies of one access.
	maxAccessUserKeys = 50
	// recoveryAsksPerOwner is how many times an owner may ask contacts for
	// help per login-limit window.
	recoveryAsksPerOwner = 5
	// recoveryAddsPerOwner is how many times an owner may try to add a
	// contact per login-limit window: each try looks an address up.
	recoveryAddsPerOwner = 10

	// incomingRecoveryTokenSent stands for the token a contact sent, in the
	// contact's own view of the access: the clients only test it for truth,
	// and the token itself is for the owner only.
	incomingRecoveryTokenSent = "sent"

	mailRecoveryContact = "recovery_contact"
)

var (
	errAccessNotFound = errf(http.StatusUnprocessableEntity, codeNotExists, "This recovery contact does not exist")
	errAccessByAdmin  = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Recovery contacts can't be changed from a session opened by an administrator")
	errAccessTarget   = errf(http.StatusUnprocessableEntity, codeInvalidValue, "A recovery contact's address can't change. Remove the contact and add the new one")
	errAccessPending  = errf(http.StatusUnprocessableEntity, codeNotAllowed, "This recovery contact is helping you unlock your data. Unlock it, or call off the request, first")
)

func (s *Server) recoveryContactRoutes() {
	s.handle("POST /account/v1/access", true, s.addRecoveryContact)
	s.handle("GET /account/v1/access/incoming", true, s.listIncomingAccess)
	s.handle("GET /account/v1/access/outgoing", true, s.listOutgoingAccess)
	// incoming/{id}, outgoing/{id}, {id}/keys and {id}/token can't be
	// registered side by side with Go's router (dispatch).
	s.dispatch("GET /account/v1/access/{a}/{b}", []alt{
		{first: "incoming", param: "id", h: s.wrap("GET /account/v1/access/incoming/{id}", true, s.getIncomingAccess)},
		{first: "outgoing", param: "id", h: s.wrap("GET /account/v1/access/outgoing/{id}", true, s.getOutgoingAccess)},
		{second: "keys", param: "id", h: s.wrap("GET /account/v1/access/{id}/keys", true, s.recoveryKeys)},
		{second: "token", param: "id", h: s.wrap("GET /account/v1/access/{id}/token", true, s.recoveryUserKeyToken)},
	})
	s.handle("PUT /account/v1/access/{id}", true, s.updateRecoveryContact)
	refuse := func(c *ctx) (J, error) { return nil, errNoDelegatedAccess }
	s.dispatch("PUT /account/v1/access/{a}/{b}", []alt{
		{second: "delete", param: "id", h: s.wrap("PUT /account/v1/access/{id}/delete", true, s.deleteAccess)},
		{second: "reset", param: "id", h: s.wrap("PUT /account/v1/access/{id}/reset", true, s.resetAccess)},
		{second: "recover", param: "id", h: s.wrap("PUT /account/v1/access/{id}/recover", true, s.askRecovery)},
		{second: "token", param: "id", h: s.wrap("PUT /account/v1/access/{id}/token", true, s.approveRecovery)},
		// Emergency access: asking for it, and signing in with it.
		{second: "trigger", param: "id", h: s.wrap("PUT /account/v1/access/{id}/trigger", true, refuse)},
	})
	s.handle("POST /account/v1/access/{id}/auth", true, refuse)
}

// delegatedAccess is one row of delegated_accesses.
type delegatedAccess struct {
	id, source, sourceAddress, signatureKey string
	target, targetAddress, targetEmail      string
	sklRevision                             int64
	types, state                            int
	userKeyToken, userKeys                  string
	recoveryToken                           sql.NullString
	recoverableTime                         sql.NullInt64
	created                                 int64
}

const accessColumns = `id, source_user_id, source_address_id, signature_key_id, target_user_id, target_address_id, target_email,
	skl_revision, types, state, user_key_token, user_keys, recovery_token, recoverable_time, created`

func scanAccess(row interface{ Scan(...any) error }) (*delegatedAccess, error) {
	a := &delegatedAccess{}
	err := row.Scan(&a.id, &a.source, &a.sourceAddress, &a.signatureKey, &a.target, &a.targetAddress, &a.targetEmail,
		&a.sklRevision, &a.types, &a.state, &a.userKeyToken, &a.userKeys, &a.recoveryToken, &a.recoverableTime, &a.created)
	return a, err
}

// Which side of an access the caller must be on (loadAccess).
const (
	accessOwner   = "source_user_id"
	accessContact = "target_user_id"
)

// loadAccess finds an access by ID that the user is on the given side of.
func loadAccess(q querier, id, userID, side string) (*delegatedAccess, error) {
	a, err := scanAccess(q.QueryRow(`SELECT `+accessColumns+` FROM delegated_accesses WHERE id=? AND `+side+`=?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errAccessNotFound
	}
	return a, err
}

// loadEitherAccess finds an access the user is the owner or the contact of,
// and says which.
func loadEitherAccess(q querier, id, userID string) (*delegatedAccess, bool, error) {
	a, err := loadAccess(q, id, userID, accessOwner)
	if err == nil {
		return a, true, nil
	}
	if !errors.Is(err, errAccessNotFound) {
		return nil, false, err
	}
	a, err = loadAccess(q, id, userID, accessContact)
	return a, false, err
}

func listAccesses(q querier, side, userID string) ([]*delegatedAccess, error) {
	rows, err := q.Query(`SELECT `+accessColumns+` FROM delegated_accesses WHERE `+side+`=? ORDER BY created, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*delegatedAccess
	for rows.Next() {
		a, err := scanAccess(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func nullable[T any](v T, ok bool) any {
	if ok {
		return v
	}
	return nil
}

// outgoingJSON is an access as its owner sees it (OutgoingDelegatedAccessOutput).
func outgoingJSON(a *delegatedAccess) J {
	return J{
		"DelegatedAccessID": a.id, "State": a.state, "Types": a.types, "TargetEmail": a.targetEmail,
		"SourceAddressID": a.sourceAddress, "AccessibleTime": nil, "TriggerDelay": 0, "CreateTime": a.created,
		"RecoveryToken":   nullable(a.recoveryToken.String, a.recoveryToken.Valid),
		"RecoverableTime": nullable(a.recoverableTime.Int64, a.recoverableTime.Valid),
	}
}

// incomingJSON is an access as its contact sees it (IncomingDelegatedAccessOutput).
func incomingJSON(q querier, a *delegatedAccess) (J, error) {
	var email string
	if err := q.QueryRow(`SELECT email FROM addresses WHERE id=?`, a.sourceAddress).Scan(&email); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var token any
	if a.recoveryToken.Valid {
		token = incomingRecoveryTokenSent
	}
	return J{
		"DelegatedAccessID": a.id, "State": a.state, "Types": a.types, "TargetAddressID": a.targetAddress,
		"SourceEmail": publicEmail(email), "AccessibleTime": nil, "TriggerDelay": 0, "CreateTime": a.created,
		"RecoveryToken": token,
	}, nil
}

// requireOwnSession refuses sessions an administrator opened as a member:
// Proton's clients offer delegated access only to the account's own
// sessions (isSelf), and an administrator must not name contacts for, or
// recover the keys of, the member they act as.
func (s *Server) requireOwnSession(c *ctx) error {
	byAdmin, _, err := s.sessionByAdmin(c)
	if err != nil {
		return err
	}
	if byAdmin != 0 {
		return errAccessByAdmin
	}
	return nil
}

func (s *Server) listOutgoingAccess(c *ctx) (J, error) {
	return s.listAccessJSON(c, accessOwner)
}

func (s *Server) listIncomingAccess(c *ctx) (J, error) {
	return s.listAccessJSON(c, accessContact)
}

func (s *Server) listAccessJSON(c *ctx, side string) (J, error) {
	out := []J{}
	// An administrator's session as a member sees none, as in the clients.
	if byAdmin, _, err := s.sessionByAdmin(c); err != nil || byAdmin != 0 {
		return J{"DelegatedAccesses": out}, err
	}
	list, err := listAccesses(c.db(), side, c.userID)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		j, err := s.accessJSONFor(c.db(), a, side == accessOwner)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"DelegatedAccesses": out}, nil
}

func (s *Server) accessJSONFor(q querier, a *delegatedAccess, owner bool) (J, error) {
	if owner {
		return outgoingJSON(a), nil
	}
	return incomingJSON(q, a)
}

// requireOwnSessionToRead is requireOwnSession for reading one access:
// an administrator's session as a member finds none, as in the lists.
func (s *Server) requireOwnSessionToRead(c *ctx) error {
	if err := s.requireOwnSession(c); errors.Is(err, errAccessByAdmin) {
		return errAccessNotFound
	} else if err != nil {
		return err
	}
	return nil
}

func (s *Server) getOutgoingAccess(c *ctx) (J, error) {
	if err := s.requireOwnSessionToRead(c); err != nil {
		return nil, err
	}
	a, err := loadAccess(c.db(), c.r.PathValue("id"), c.userID, accessOwner)
	if err != nil {
		return nil, err
	}
	return J{"DelegatedAccess": outgoingJSON(a)}, nil
}

func (s *Server) getIncomingAccess(c *ctx) (J, error) {
	if err := s.requireOwnSessionToRead(c); err != nil {
		return nil, err
	}
	a, err := loadAccess(c.db(), c.r.PathValue("id"), c.userID, accessContact)
	if err != nil {
		return nil, err
	}
	j, err := incomingJSON(c.db(), a)
	if err != nil {
		return nil, err
	}
	return J{"DelegatedAccess": j}, nil
}

// accessPayload is what the owner's client sends to add a contact or to
// renew one (AddDelegatedAccessPayload).
type accessPayload struct {
	Types           int
	TargetEmail     string
	SourceAddressID string
	UserKeys        []struct{ UserKeyID, PrivateKey string }
	UserKeyToken    string
	TriggerDelay    int
	// PersistPasswordScope asks Proton to keep the password scope; the
	// scope here lasts its usual time either way.
	PersistPasswordScope bool
	srpProof
}

// checkAccessTypes refuses every type but recovery contacts, emergency
// access with the error the clients already show.
func checkAccessTypes(types int) error {
	if types == accessTypeRecovery {
		return nil
	}
	if types&^accessTypeRecovery != 0 {
		return errNoDelegatedAccess
	}
	return errBadInput
}

// addRecoveryContact answers POST account/v1/access.
func (s *Server) addRecoveryContact(c *ctx) (J, error) {
	var req accessPayload
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := checkAccessTypes(req.Types); err != nil {
		return nil, err
	}
	if err := s.requireOwnSession(c); err != nil {
		return nil, err
	}
	if err := c.requirePasswordScope(req.srpProof); err != nil {
		return nil, err
	}
	if reason, err := s.recoveryContactsBlocked(c.db(), c.userID); err != nil || reason != "" {
		return nil, errOr(err, errf(http.StatusUnprocessableEntity, codeNotAllowed, reason))
	}
	if !s.reserve("recoveryadd:"+c.userID, recoveryAddsPerOwner) {
		return nil, errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many recovery contacts added. Please try again later")
	}
	target, err := s.recoveryContactTarget(c, req.TargetEmail)
	if err != nil {
		return nil, err
	}
	checked, err := s.checkAccessPayload(c.db(), c.userID, target, &req)
	if err != nil {
		return nil, err
	}
	a := &delegatedAccess{id: store.NewID(), source: c.userID, sourceAddress: req.SourceAddressID,
		signatureKey: checked.signatureKey, sklRevision: checked.sklRevision, target: target.userID,
		targetAddress: target.addressID, targetEmail: target.email, types: accessTypeRecovery, state: accessStateEnabled,
		userKeyToken: req.UserKeyToken, userKeys: checked.userKeys, created: store.Now()}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM delegated_accesses WHERE source_user_id=?`, c.userID).Scan(&n); err != nil {
			return err
		}
		if n >= maxRecoveryContacts {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You can have at most 5 recovery contacts")
		}
		if err := tx.QueryRow(`SELECT COUNT(*) FROM delegated_accesses WHERE source_user_id=? AND target_user_id=?`, c.userID, target.userID).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "This person is already your recovery contact")
		}
		if _, err := tx.Exec(`INSERT INTO delegated_accesses(id, source_user_id, source_address_id, signature_key_id, skl_revision,
			target_user_id, target_address_id, target_email, types, state, user_key_token, user_keys, created, updated)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, a.id, a.source, a.sourceAddress, a.signatureKey, a.sklRevision,
			a.target, a.targetAddress, a.targetEmail, a.types, a.state, a.userKeyToken, a.userKeys, a.created, a.created); err != nil {
			return err
		}
		if err := accessEventsTx(tx, a); err != nil {
			return err
		}
		return s.auditRecoveryContact(tx, c, auditRecord{action: "account.recovery_contact_add", target: a.id})
	})
	if err != nil {
		return nil, err
	}
	s.recoveryContactAddedMails(c, a)
	return J{"DelegatedAccess": outgoingJSON(a)}, nil
}

// updateRecoveryContact answers PUT account/v1/access/{id}: the owner's
// client renews the copies and the token, after the owner's keys changed
// or recovered, or the contact's (a disabled access). Any request for help
// ends with it.
//
// Proton's client calls it on its own after key changes, so it needs no
// password; against a stolen session, it can't store the owner's own
// password-locked key as a copy, can't end a request for help while the
// access still holds a copy of a locked key, and is audited and told to
// the owner when it changes the copies or the token.
func (s *Server) updateRecoveryContact(c *ctx) (J, error) {
	var req accessPayload
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := checkAccessTypes(req.Types); err != nil {
		return nil, err
	}
	a, err := loadAccess(c.db(), c.r.PathValue("id"), c.userID, accessOwner)
	if err != nil {
		return nil, err
	}
	if err := s.requireOwnSession(c); err != nil {
		return nil, err
	}
	target, err := s.sameRecoveryContact(c, a, req.TargetEmail)
	if err != nil {
		return nil, err
	}
	if err := updateAllowed(c.db(), a); err != nil {
		return nil, err
	}
	checked, err := s.checkAccessPayload(c.db(), c.userID, target, &req)
	if err != nil {
		return nil, err
	}
	changed := req.UserKeyToken != a.userKeyToken || checked.userKeys != a.userKeys
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE delegated_accesses SET source_address_id=?, signature_key_id=?, skl_revision=?, target_address_id=?,
			target_email=?, state=?, user_key_token=?, user_keys=?, recovery_token=NULL, recoverable_time=NULL, updated=?
			WHERE id=? AND source_user_id=? AND state=?`, req.SourceAddressID, checked.signatureKey, checked.sklRevision, target.addressID,
			target.email, accessStateEnabled, req.UserKeyToken, checked.userKeys, store.Now(), a.id, c.userID, a.state)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This recovery contact changed meanwhile. Please try again")
		}
		if err := accessEventsTx(tx, a); err != nil {
			return err
		}
		if !changed {
			return nil
		}
		return s.auditRecoveryContact(tx, c, auditRecord{action: "account.recovery_contact_update", target: a.id})
	})
	if err != nil {
		return nil, err
	}
	if changed {
		s.recoveryContactUpdatedMail(c, a)
	}
	if a, err = loadAccess(c.db(), a.id, c.userID, accessOwner); err != nil {
		return nil, err
	}
	return J{"DelegatedAccess": outgoingJSON(a)}, nil
}

// sameRecoveryContact checks that a renewal names the access's own contact,
// first by the address stored, so that it can't be used to look up other
// addresses: every other address gets the same error.
func (s *Server) sameRecoveryContact(c *ctx, a *delegatedAccess, email string) (accessTarget, error) {
	if normEmail(email) == "" || normEmail(email) != normEmail(a.targetEmail) {
		return accessTarget{}, errAccessTarget
	}
	target, err := s.recoveryContactTarget(c, email)
	if err != nil {
		return accessTarget{}, err
	}
	if target.userID != a.target {
		return accessTarget{}, errAccessTarget
	}
	return target, nil
}

// updateAllowed refuses to renew an access a request for help is pending
// on while the owner still has a locked key the access holds a copy of:
// that would end the request, and leave the keys unrecoverable.
func updateAllowed(q querier, a *delegatedAccess) error {
	if a.state != accessStateRecoverable {
		return nil
	}
	locked, err := hasKeysToRecover(q, a.source, a.userKeys)
	if err != nil || locked {
		return errOr(err, errAccessPending)
	}
	return nil
}

// deleteAccess answers PUT account/v1/access/{id}/delete, from the owner
// or the contact: Types names the types to take away, and an access left
// with none is gone. Only recovery contacts exist here.
func (s *Server) deleteAccess(c *ctx) (J, error) {
	var req struct{ Types int }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Types&accessTypeRecovery == 0 {
		return nil, errBadInput
	}
	a, owner, err := loadEitherAccess(c.db(), c.r.PathValue("id"), c.userID)
	if err != nil {
		return nil, err
	}
	if err := s.requireOwnSession(c); err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM delegated_accesses WHERE id=?`, a.id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errAccessNotFound
		}
		if err := accessEventsTx(tx, a); err != nil {
			return err
		}
		return s.auditRecoveryContact(tx, c, auditRecord{action: "account.recovery_contact_remove", target: a.id})
	})
	if err != nil {
		return nil, err
	}
	s.recoveryContactRemovedMail(c, a, owner)
	return J{}, nil
}

// resetAccess answers PUT account/v1/access/{id}/reset: the owner calls off
// a request for help, or the contact declines it. The access is enabled
// again, without a token for the owner.
func (s *Server) resetAccess(c *ctx) (J, error) {
	a, _, err := loadEitherAccess(c.db(), c.r.PathValue("id"), c.userID)
	if err != nil {
		return nil, err
	}
	if err := s.requireOwnSession(c); err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE delegated_accesses SET state=?, recovery_token=NULL, recoverable_time=NULL, updated=?
			WHERE id=? AND state=?`, accessStateEnabled, store.Now(), a.id, accessStateRecoverable)
		if err != nil {
			return err
		}
		if err := accessEventsTx(tx, a); err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return s.auditRecoveryContact(tx, c, auditRecord{action: "account.recovery_contact_reset", target: a.id})
	})
	if err != nil {
		return nil, err
	}
	a, owner, err := loadEitherAccess(c.db(), a.id, c.userID)
	if err != nil {
		return nil, err
	}
	if owner {
		return J{"OutgoingDelegatedAccess": outgoingJSON(a)}, nil
	}
	j, err := incomingJSON(c.db(), a)
	if err != nil {
		return nil, err
	}
	return J{"IncomingDelegatedAccess": j}, nil
}

// askRecovery answers PUT account/v1/access/{id}/recover: the owner, whose
// old keys are locked after a password reset, asks the contact for help.
func (s *Server) askRecovery(c *ctx) (J, error) {
	a, err := loadAccess(c.db(), c.r.PathValue("id"), c.userID, accessOwner)
	if err != nil {
		return nil, err
	}
	if err := s.requireOwnSession(c); err != nil {
		return nil, err
	}
	if a.state == accessStateRecoverable {
		return J{"DelegatedAccess": outgoingJSON(a)}, nil
	}
	if a.state != accessStateEnabled {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This recovery contact can't help until you turn them on again")
	}
	if ok, err := hasKeysToRecover(c.db(), c.userID, a.userKeys); err != nil {
		return nil, err
	} else if !ok {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "You have no locked data that this recovery contact can help unlock")
	}
	if err := s.contactStillAllowed(c.db(), a); err != nil {
		return nil, err
	}
	if !s.reserve("recoveryask:"+c.userID, recoveryAsksPerOwner) {
		return nil, errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many requests for help. Please try again later")
	}
	now := store.Now()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE delegated_accesses SET state=?, recovery_token=NULL, recoverable_time=?, updated=?
			WHERE id=? AND state=?`, accessStateRecoverable, now, now, a.id, accessStateEnabled)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This recovery contact changed meanwhile. Please try again")
		}
		if err := accessEventsTx(tx, a); err != nil {
			return err
		}
		return s.auditRecoveryContact(tx, c, auditRecord{action: "account.recovery_contact_request", target: a.id})
	})
	if err != nil {
		return nil, err
	}
	s.recoveryAskedMails(c, a)
	if a, err = loadAccess(c.db(), a.id, c.userID, accessOwner); err != nil {
		return nil, err
	}
	return J{"DelegatedAccess": outgoingJSON(a)}, nil
}

// recoveryUserKeyToken answers GET account/v1/access/{id}/token: the token
// encrypted to the contact, for the contact, once the owner asked for help.
func (s *Server) recoveryUserKeyToken(c *ctx) (J, error) {
	a, err := loadAccess(c.db(), c.r.PathValue("id"), c.userID, accessContact)
	if err != nil {
		return nil, err
	}
	if err := s.requireOwnSession(c); err != nil {
		return nil, err
	}
	if a.state != accessStateRecoverable {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This person hasn't asked you for help")
	}
	return J{"UserKeyToken": a.userKeyToken}, nil
}

// approveRecovery answers PUT account/v1/access/{id}/token: the contact
// sends the token re-encrypted to the owner's current address key.
func (s *Server) approveRecovery(c *ctx) (J, error) {
	var req struct{ RecoveryToken string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	a, err := loadAccess(c.db(), c.r.PathValue("id"), c.userID, accessContact)
	if err != nil {
		return nil, err
	}
	if err := s.requireOwnSession(c); err != nil {
		return nil, err
	}
	if a.state != accessStateRecoverable || a.recoveryToken.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This person hasn't asked you for help")
	}
	if err := s.contactStillAllowed(c.db(), a); err != nil {
		return nil, err
	}
	if err := checkMessageTo(c.db(), req.RecoveryToken, a.sourceAddress); err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE delegated_accesses SET recovery_token=?, updated=? WHERE id=? AND target_user_id=? AND state=? AND recovery_token IS NULL`,
			req.RecoveryToken, store.Now(), a.id, c.userID, accessStateRecoverable)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This person hasn't asked you for help")
		}
		if err := accessEventsTx(tx, a); err != nil {
			return err
		}
		return s.auditRecoveryContact(tx, c, auditRecord{action: "account.recovery_contact_approve", target: a.id})
	})
	if err != nil {
		return nil, err
	}
	s.recoveryApprovedMail(c, a)
	if a, err = loadAccess(c.db(), a.id, c.userID, accessContact); err != nil {
		return nil, err
	}
	j, err := incomingJSON(c.db(), a)
	if err != nil {
		return nil, err
	}
	return J{"DelegatedAccess": j}, nil
}

// recoveryKeys answers GET account/v1/access/{id}/keys: for the owner, once
// a contact approved, the user key copies, the token re-encrypted to the
// owner, and the address key that signed the token with the signed key
// list the client checks it against.
func (s *Server) recoveryKeys(c *ctx) (J, error) {
	a, err := loadAccess(c.db(), c.r.PathValue("id"), c.userID, accessOwner)
	if err != nil {
		return nil, err
	}
	if err := s.requireOwnSession(c); err != nil {
		return nil, err
	}
	if a.state != accessStateRecoverable || !a.recoveryToken.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your recovery contact hasn't approved your request yet")
	}
	var keys []J
	if err := json.Unmarshal([]byte(a.userKeys), &keys); err != nil {
		return nil, err
	}
	var skl any
	if a.sklRevision > 0 {
		l, err := scanSKL(c.db().QueryRow(`SELECT `+sklColumns+` FROM signed_key_lists WHERE address_id=? AND revision=?`, a.sourceAddress, a.sklRevision))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			skl = l
		}
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		return s.auditRecoveryContact(tx, c, auditRecord{action: "account.recovery_contact_recover", target: a.id})
	})
	if err != nil {
		return nil, err
	}
	return J{"UserKeys": keys, "RecoveryToken": a.recoveryToken.String, "SignatureAddressKeyID": a.signatureKey, "SignedKeyList": skl}, nil
}

// accessEventsTx tells both sides' event loops that the access changed
// (OutgoingDelegatedAccess and IncomingDelegatedAccess in core/v6 events),
// locking the two accounts' event streams in a fixed order.
func accessEventsTx(tx *sql.Tx, a *delegatedAccess) error {
	type ev struct {
		user string
		kind int
	}
	evs := []ev{{a.source, userEventOutgoingAccess}, {a.target, userEventIncomingAccess}}
	sort.Slice(evs, func(i, j int) bool { return evs[i].user < evs[j].user })
	for _, e := range evs {
		if err := addUserEventTarget(tx, e.user, e.kind, a.id); err != nil {
			return err
		}
	}
	return nil
}

// auditRecoveryContact writes r to the caller's audit log.
func (s *Server) auditRecoveryContact(tx *sql.Tx, c *ctx, r auditRecord) error {
	r.tenant, r.user, r.session = c.tenantID, c.userID, c.uid
	r.ip, r.requestID = s.clientIP(c.r), obs.RequestID(c.Context())
	return appendAuditTx(tx, r)
}

// delegatedAccessEvents names, in a core/v6 page, the accesses that
// changed: Action 2 for one the user still has on that side, 0 for one
// gone (deleted, or the user is no longer on it).
func delegatedAccessEvents(q querier, userID string, targets map[int][]string, res J) error {
	for _, k := range []struct {
		kind        int
		field, side string
	}{{userEventOutgoingAccess, "OutgoingDelegatedAccess", accessOwner}, {userEventIncomingAccess, "IncomingDelegatedAccess", accessContact}} {
		seen := map[string]bool{}
		var out []J
		for _, id := range targets[k.kind] {
			if seen[id] || id == "" {
				continue
			}
			seen[id] = true
			var n int
			if err := q.QueryRow(`SELECT COUNT(*) FROM delegated_accesses WHERE id=? AND `+k.side+`=?`, id, userID).Scan(&n); err != nil {
				return err
			}
			action := eventActionDelete
			if n > 0 {
				action = eventActionUpdate
			}
			out = append(out, J{"ID": id, "Action": action})
		}
		if len(out) > 0 {
			res[k.field] = out
		}
	}
	return nil
}

// errOr is err when there is one, else alt.
func errOr(err error, alt error) error {
	if err != nil {
		return err
	}
	return alt
}

// accessTime formats an event's time for the notices.
func accessTime() string { return time.Now().UTC().Format("2006-01-02 15:04") }
