package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// The rules of recovery contacts (recovery_contacts.go): who may have them,
// who may be one, and what the clients' encrypted parts must look like.

// recoveryContactsBlocked says why an account may not have recovery
// contacts, or "": it signs in through single sign-on, or its organization
// manages its keys. Their administrator recovers those accounts.
func (s *Server) recoveryContactsBlocked(q querier, userID string) (string, error) {
	if sso, err := isSSO(q, userID); err != nil || sso {
		return "Your account signs in through your organization, which recovers it: it can't have recovery contacts", err
	}
	if refused, err := s.passwordRefusedBySSO(q, userID); err != nil || refused {
		return "Your organization requires single sign-on and recovers your account: it can't have recovery contacts", err
	}
	var managed int
	if err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=? AND private=0`, userID).Scan(&managed); err != nil {
		return "", err
	}
	if managed > 0 {
		return "Your organization manages your account and recovers it: it can't have recovery contacts", nil
	}
	return "", nil
}

// accessTarget is the account a recovery contact's address belongs to.
type accessTarget struct{ userID, addressID, email string }

var errNoSuchContact = errf(http.StatusUnprocessableEntity, codeNotExists, "There is no account with this address on this server")

// recoveryContactTarget finds the account behind the address the owner
// typed: one their organization may reach (addressFor), with keys, open,
// not a guest, not the owner, and allowed by contactAllowed.
func (s *Server) recoveryContactTarget(c *ctx, email string) (accessTarget, error) {
	email = strings.TrimSpace(email)
	if email == "" || len(email) > 320 {
		return accessTarget{}, errBadInput
	}
	userID, addressID, ok, err := s.addressFor(c.db(), c.tenantID, email)
	if err != nil {
		return accessTarget{}, err
	}
	if !ok {
		return accessTarget{}, errNoSuchContact
	}
	if userID == c.userID {
		return accessTarget{}, errf(http.StatusUnprocessableEntity, codeNotAllowed, "You can't be your own recovery contact")
	}
	if open, err := contactOpen(c.db(), userID); err != nil {
		return accessTarget{}, err
	} else if !open {
		return accessTarget{}, errNoSuchContact
	}
	if ok, err := contactAllowed(c.db(), c.userID, userID); err != nil {
		return accessTarget{}, err
	} else if !ok {
		return accessTarget{}, errContactOutsideOrg
	}
	var stored string
	if err := c.db().QueryRow(`SELECT email FROM addresses WHERE id=?`, addressID).Scan(&stored); err != nil {
		return accessTarget{}, err
	}
	return accessTarget{userID: userID, addressID: addressID, email: publicEmail(stored)}, nil
}

var errContactOutsideOrg = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your recovery contacts must be members of your organization")

// contactOpen says whether an account can act as a recovery contact: it is
// not a guest, closed, suspended, a disabled member or a member whose
// organization manages its keys (whose administrator could open a token
// encrypted to it).
func contactOpen(q querier, userID string) (bool, error) {
	var suspended, scimSuspended int
	var name, closedOrg, guestOf string
	err := q.QueryRow(`SELECT suspended, scim_suspended, name, closed_org, guest_of FROM users WHERE id=?`, userID).
		Scan(&suspended, &scimSuspended, &name, &closedOrg, &guestOf)
	if err != nil {
		return false, ignoreNoRows(err)
	}
	if suspended != 0 || scimSuspended != 0 || closedOrg != "" || guestOf != "" || name == "deleted-"+userID {
		return false, nil
	}
	var unfit int
	if err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=? AND (state=0 OR private=0)`, userID).Scan(&unfit); err != nil {
		return false, err
	}
	return unfit == 0, nil
}

// contactAllowed says whether target may be owner's recovery contact as
// far as organizations go: when the owner shares an organization with
// others, the contact must be an enabled member of it. An account alone in
// its own organization may name any account it can reach.
func contactAllowed(q querier, owner, target string) (bool, error) {
	var orgID string
	err := q.QueryRow(`SELECT org_id FROM org_members WHERE user_id=?`, owner).Scan(&orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	others, err := orgWithOthers(q, orgID)
	if err != nil || !others {
		return !others, err
	}
	var n int
	err = q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=? AND org_id=? AND state=1`, target, orgID).Scan(&n)
	return n > 0, err
}

// contactStillAllowed checks, before help is asked or given, that the
// contact is still open and allowed, and the owner still may have one:
// either may have left the organization, been closed, or become managed
// since the contact was added.
func (s *Server) contactStillAllowed(q querier, a *delegatedAccess) error {
	if reason, err := s.recoveryContactsBlocked(q, a.source); err != nil || reason != "" {
		return errOr(err, errf(http.StatusUnprocessableEntity, codeNotAllowed, reason))
	}
	if open, err := contactOpen(q, a.target); err != nil || !open {
		return errOr(err, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This recovery contact's account is closed"))
	}
	if ok, err := contactAllowed(q, a.source, a.target); err != nil || !ok {
		return errOr(err, errContactOutsideOrg)
	}
	return nil
}

// checkedPayload is what checkAccessPayload found.
type checkedPayload struct {
	signatureKey string // the source address's primary key, which signs the token
	sklRevision  int64  // the source address's signed key list then
	userKeys     string // the copies as stored (JSON)
}

// checkAccessPayload checks what the owner's client sends: an address of
// the owner's with an active primary key, a token encrypted to one of the
// contact's address keys, and copies of the owner's own active user keys,
// each locked and with the stored key's fingerprint.
func (s *Server) checkAccessPayload(q querier, owner string, target accessTarget, req *accessPayload) (checkedPayload, error) {
	var out checkedPayload
	if req.TriggerDelay != 0 {
		return out, errNoDelegatedAccess
	}
	err := q.QueryRow(`SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE a.id=? AND a.user_id=? AND k.is_primary=1 AND k.id NOT IN (SELECT key_id FROM inactive_address_keys)
		ORDER BY k.id LIMIT 1`, req.SourceAddressID, owner).Scan(&out.signatureKey)
	if errors.Is(err, sql.ErrNoRows) {
		return out, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid source address")
	} else if err != nil {
		return out, err
	}
	if out.sklRevision, err = latestSKLRevision(q, req.SourceAddressID); err != nil {
		return out, err
	}
	if err := checkMessageTo(q, req.UserKeyToken, target.addressID); err != nil {
		return out, err
	}
	out.userKeys, err = checkUserKeyCopies(q, owner, req.UserKeys)
	return out, err
}

// checkUserKeyCopies checks the owner's user key copies and returns them as
// stored. A copy may not be the stored key itself, locked with the owner's
// password: the contact could not help with it, and the server would hold
// it for whoever learns the password.
func checkUserKeyCopies(q querier, owner string, copies []struct{ UserKeyID, PrivateKey string }) (string, error) {
	invalid := errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid user keys")
	if len(copies) == 0 || len(copies) > maxAccessUserKeys {
		return "", invalid
	}
	seen := map[string]bool{}
	out := make([]J, 0, len(copies))
	for _, k := range copies {
		if seen[k.UserKeyID] || len(k.PrivateKey) > maxArmoredKeyLength {
			return "", invalid
		}
		seen[k.UserKeyID] = true
		var stored string
		err := q.QueryRow(`SELECT private_key FROM user_keys WHERE id=? AND user_id=? AND active=1`, k.UserKeyID, owner).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) {
			return "", invalid
		} else if err != nil {
			return "", err
		}
		have, err := cryptocompat.InspectKey(stored)
		if err != nil {
			return "", err
		}
		copied, err := cryptocompat.ValidateLockedPrivateKey(k.PrivateKey)
		if err != nil || copied.Fingerprint != have.Fingerprint || sameArmoredKey(k.PrivateKey, stored) {
			return "", invalid
		}
		out = append(out, J{"UserKeyID": k.UserKeyID, "PrivateKey": k.PrivateKey})
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// sameArmoredKey says whether two armored private keys hold the same
// packets, whatever their armor headers and line breaks.
func sameArmoredKey(a, b string) bool {
	if strings.TrimSpace(a) == strings.TrimSpace(b) {
		return true
	}
	da, errA := cryptocompat.Dearmor(a, cryptocompat.ArmorPrivateKey)
	db, errB := cryptocompat.Dearmor(b, cryptocompat.ArmorPrivateKey)
	return errA == nil && errB == nil && bytes.Equal(da, db)
}

// checkMessageTo checks that armored is an encrypted OpenPGP message of a
// sane size addressed to an active key of the address (and only to keys of
// that address), so a token can't be stored for anyone else to open.
func checkMessageTo(q querier, armored, addressID string) error {
	invalid := errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid encrypted token")
	if armored == "" || len(armored) > maxAccessMessage {
		return invalid
	}
	if _, err := cryptocompat.ValidateArmoredMessage(armored); err != nil {
		return invalid
	}
	data, err := cryptocompat.Dearmor(armored, cryptocompat.ArmorMessage)
	if err != nil {
		return invalid
	}
	ids, ok := recipients(data)
	if !ok || len(ids) == 0 {
		return invalid
	}
	keys, err := activeAddressKeyIDs(q, addressID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if id == 0 || !keys[id] {
			return invalid
		}
	}
	return nil
}

// activeAddressKeyIDs are the OpenPGP key IDs (primary keys and subkeys)
// of an address's active keys.
func activeAddressKeyIDs(q querier, addressID string) (map[uint64]bool, error) {
	rows, err := q.Query(`SELECT public_key FROM address_keys WHERE address_id=? AND id NOT IN (SELECT key_id FROM inactive_address_keys)`, addressID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint64]bool{}
	for rows.Next() {
		var pub string
		if err := rows.Scan(&pub); err != nil {
			return nil, err
		}
		ids, _ := cryptocompat.KeyIDs(pub)
		for _, id := range ids {
			out[id] = true
		}
	}
	return out, rows.Err()
}

// hasKeysToRecover says whether the owner has an inactive user key (one a
// password reset locked) that the access holds a copy of: only then is
// there anything a contact could help with.
func hasKeysToRecover(q querier, owner, userKeys string) (bool, error) {
	var copies []struct{ UserKeyID string }
	if err := json.Unmarshal([]byte(userKeys), &copies); err != nil {
		return false, err
	}
	for _, k := range copies {
		var n int
		if err := q.QueryRow(`SELECT COUNT(*) FROM user_keys WHERE id=? AND user_id=? AND active=0`, k.UserKeyID, owner).Scan(&n); err != nil {
			return false, err
		}
		if n > 0 {
			return true, nil
		}
	}
	return false, nil
}

// resetDelegatedAccessesTx is the password reset's part (resetKeys): the
// account's new address keys can't open the tokens encrypted to it as
// someone's contact, so those accesses are disabled until their owners
// renew them. Its own contacts stay: they are how it gets its old keys
// back. But any request for help it made is called off, and any token a
// contact sent for it dropped: a request is made again after each reset,
// so that an approval given before can't serve the copies after it.
func resetDelegatedAccessesTx(tx *sql.Tx, userID string) error {
	list, err := listAccesses(tx, accessContact, userID)
	if err != nil {
		return err
	}
	for _, a := range list {
		if a.state == accessStateDisabled {
			continue
		}
		if err := setAccessStateTx(tx, a, accessStateDisabled); err != nil {
			return err
		}
	}
	own, err := listAccesses(tx, accessOwner, userID)
	if err != nil {
		return err
	}
	for _, a := range own {
		if a.state != accessStateRecoverable && !a.recoveryToken.Valid {
			continue
		}
		state := a.state
		if state == accessStateRecoverable {
			state = accessStateEnabled
		}
		if err := setAccessStateTx(tx, a, state); err != nil {
			return err
		}
	}
	return nil
}

// setAccessStateTx sets an access's state, ends any request for help on
// it, and tells both sides.
func setAccessStateTx(tx *sql.Tx, a *delegatedAccess, state int) error {
	if _, err := tx.Exec(`UPDATE delegated_accesses SET state=?, recovery_token=NULL, recoverable_time=NULL, updated=?
		WHERE id=?`, state, store.Now(), a.id); err != nil {
		return err
	}
	return accessEventsTx(tx, a)
}

// resetDelegatedAccessesJSON lists the recovery contacts that can help
// after a reset, for GET core/v4/reset/{username}/{token}
// (DelegatedAccessSummary): the reset page offers them.
func resetDelegatedAccessesJSON(q querier, userID string) ([]J, error) {
	list, err := listAccesses(q, accessOwner, userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, a := range list {
		if a.types&accessTypeRecovery == 0 || a.state == accessStateDisabled {
			continue
		}
		out = append(out, J{"DelegatedAccessID": a.id, "State": a.state, "Types": a.types, "TargetEmail": a.targetEmail, "CreateTime": a.created})
	}
	return out, nil
}

// ---- Notices ----

// accountNoticeAddresses are where an account is told about its recovery
// contacts: its verified recovery email and its own addresses that receive
// mail (not those on this server's domain).
func (s *Server) accountNoticeAddresses(c *ctx, userID string) []string {
	if s.cfg.Mailer == nil {
		return nil
	}
	var to []string
	if r, err := s.verifiedRecoveryEmail(s.st.DB, userID); err == nil && r != "" {
		to = append(to, r)
	}
	rows, err := s.st.DB.QueryContext(c.bg(), `SELECT email FROM addresses WHERE user_id=? ORDER BY ord`, userID)
	if err != nil {
		return to
	}
	defer rows.Close()
	for rows.Next() {
		var e string
		if rows.Scan(&e) != nil {
			break
		}
		e = normEmail(publicEmail(e))
		if s.outsideAddress(e, c.serverBaseURL()) && !containsString(to, e) {
			to = append(to, e)
		}
	}
	if err := rows.Err(); err != nil {
		s.log.Error("recovery contact notice", "err", err)
	}
	return to
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// noticeAccount mails subject and body to the account's notice addresses.
func (s *Server) noticeAccount(c *ctx, userID, subject, body string) {
	for _, to := range s.accountNoticeAddresses(c, userID) {
		s.queueMail(mailRecoveryContact, to, subject, body)
	}
}

// accessOwnerEmail is the owner's address the access was made from.
func (s *Server) accessOwnerEmail(c *ctx, a *delegatedAccess) string {
	var e string
	if err := s.st.DB.QueryRowContext(c.bg(), `SELECT email FROM addresses WHERE id=?`, a.sourceAddress).Scan(&e); err != nil {
		return "someone"
	}
	return publicEmail(e)
}

const recoveryContactsWhere = "Settings, under Recovery > Data recovery contacts"

func (s *Server) recoveryContactAddedMails(c *ctx, a *delegatedAccess) {
	brand, owner := s.brand(), s.accessOwnerEmail(c, a)
	s.noticeAccount(c, a.source, fmt.Sprintf("%s is now your %s recovery contact", a.targetEmail, brand), fmt.Sprintf(
		"%s was added as a recovery contact of your %s account %s, at %s (UTC).\n\n"+
			"If you ever reset your password, they can help you unlock your files, calendars and contacts from before.\n\n"+
			"If you did not do this, sign in, remove them in %s, and change your password.\n",
		a.targetEmail, brand, owner, accessTime(), recoveryContactsWhere))
	s.noticeAccount(c, a.target, fmt.Sprintf("%s made you their %s recovery contact", owner, brand), fmt.Sprintf(
		"%s added you as a recovery contact of their %s account.\n\n"+
			"If they ever reset their password and ask you for help, you will get an email, and you can approve "+
			"the request in %s. Only approve once you have confirmed with them, in person or by phone, that it is them.\n\n"+
			"You can stop being their recovery contact there at any time.\n",
		owner, brand, recoveryContactsWhere))
}

func (s *Server) recoveryContactRemovedMail(c *ctx, a *delegatedAccess, byOwner bool) {
	who := "You removed"
	if !byOwner {
		who = "They removed themselves as"
	}
	brand := s.brand()
	s.noticeAccount(c, a.source, fmt.Sprintf("%s is no longer your %s recovery contact", a.targetEmail, brand), fmt.Sprintf(
		"%s is no longer a recovery contact of your %s account, since %s (UTC). %s your recovery contact.\n\n"+
			"If you did not expect this, sign in and check your recovery contacts in %s.\n",
		a.targetEmail, brand, accessTime(), who, recoveryContactsWhere))
}

func (s *Server) recoveryAskedMails(c *ctx, a *delegatedAccess) {
	brand, owner := s.brand(), s.accessOwnerEmail(c, a)
	s.noticeAccount(c, a.target, fmt.Sprintf("%s asks for your help to unlock their %s data", owner, brand), fmt.Sprintf(
		"%s reset the password of their %s account and asks you, as their recovery contact, to help unlock "+
			"their files, calendars and contacts from before.\n\n"+
			"Before you approve, confirm with them, in person or by phone, that they asked: someone else may have "+
			"taken over their account. Then sign in and approve the request in %s.\n\n"+
			"If they did not ask, do not approve, and tell them.\n",
		owner, brand, recoveryContactsWhere))
	s.noticeAccount(c, a.source, fmt.Sprintf("You asked %s to help unlock your %s data", a.targetEmail, brand), fmt.Sprintf(
		"Your %s account asked its recovery contact %s to help unlock your data from before your password reset, at %s (UTC).\n\n"+
			"If you did not do this, someone else may have reset your password: tell %s not to approve, and tell your administrator.\n",
		brand, a.targetEmail, accessTime(), a.targetEmail))
}

func (s *Server) recoveryContactUpdatedMail(c *ctx, a *delegatedAccess) {
	brand := s.brand()
	s.noticeAccount(c, a.source, fmt.Sprintf("Your %s recovery contact %s was renewed", brand, a.targetEmail), fmt.Sprintf(
		"Your %s account renewed what its recovery contact %s holds for you, at %s (UTC). Your apps do this on their own "+
			"after your keys change, or once you unlocked your data with their help; any request for help is over.\n\n"+
			"If you did not change your password or keys, or unlock your data, sign in, change your password, and check "+
			"your recovery contacts in %s.\n",
		brand, a.targetEmail, accessTime(), recoveryContactsWhere))
}

func (s *Server) recoveryApprovedMail(c *ctx, a *delegatedAccess) {
	brand := s.brand()
	s.noticeAccount(c, a.source, fmt.Sprintf("%s approved unlocking your %s data", a.targetEmail, brand), fmt.Sprintf(
		"Your recovery contact %s approved your request, at %s (UTC). Sign in to your %s account to unlock your files, "+
			"calendars and contacts from before your password reset (%s).\n\n"+
			"If you did not ask for this, someone else may have reset your password: tell your administrator.\n",
		a.targetEmail, accessTime(), brand, recoveryContactsWhere))
}
