package server

// Locked volumes.
//
// A password reset by email (account_reset_email.go) replaces the account's
// keys and locks the owner's personal volumes (volumes.locked): their share
// passphrases are encrypted to address keys the account no longer uses, so
// Drive makes a new volume. Once the old keys are back (reactivateUserKey),
// the web client's locked volume flow takes over:
//
//  1. GET drive/shares?ShowAll=1 lists the main, device and photo shares of
//     the locked volumes too, after the others, with Locked true (only for
//     their owner: members of a share keep their own key packets).
//  2. GET drive/shares/{id} of such a share carries PossibleKeyPackets, the
//     key packets of the share passphrase (which an old address key opens),
//     and RootLinkRecoveryPassphrase, the root folder's node passphrase,
//     which is encrypted to the share key. Both are stored already, so every
//     locked volume can be restored, also those from before this file.
//  3. PUT drive/volumes/{id}/restore moves the volume's content into the new
//     one, or PUT drive/volumes/{id}/delete_locked deletes it.
//
// Restoring a regular volume: its main share's root folder becomes a folder
// ("Restored files <date>") in the root of the new main volume, with the
// name, hash and node passphrase the client encrypted for it, and the main
// share goes. Its device shares (and legacy photo shares) stay shares, with
// their passphrase's key packet replaced by one for the new address key.
// Everything else in the volume (files, revisions, blocks, standard shares
// and their public links, activity, favorites) moves to the new volume
// unchanged: links keep their IDs and keys, so members and public links keep
// working. Restoring a photos volume moves it into the new photos volume the
// same way: its re-keyed share becomes a second photo share there, listed
// with State 3 (restored), from which the web client moves the photos into
// the timeline (recover-multiple) and then deletes it.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/ProtonMail/gopenpgp/v3/crypto"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const (
	shareTypeMain   = 1
	shareTypeDevice = 3

	shareStateActive   = 1
	shareStateRestored = 3

	volumeStateLocked = 3 // as reported to clients; stored as state 1 with locked=1

	maxRestoreShares = 100
)

// volumeOwned lists, for one volume, the ids of each kind it holds, as
// userOwned does for an account.
var volumeOwned = []ownedIDs{
	{"volume", `SELECT id FROM volumes WHERE id=?`},
	{"share", `SELECT id FROM shares WHERE volume_id=?`},
	{"shareurl", `SELECT id FROM share_urls WHERE share_id IN (SELECT id FROM shares WHERE volume_id=?)`},
	{"revision", `SELECT id FROM revisions WHERE volume_id=?`},
	{"link", `SELECT id FROM links WHERE volume_id=?`},
	{"docthread", `SELECT id FROM doc_threads WHERE volume_id=?`},
}

// volumeRowsDropped are the volume columns of userColumns whose rows belong
// to the volume itself and are not moved on a restore: they are deleted
// with the locked volume. Every other volume column is moved.
var volumeRowsDropped = map[string]bool{
	"volumes.id":                     true,
	"volume_usage.volume_id":         true, // the blocks' triggers move the bytes
	"events.volume_id":               true, // the new volume gets its own events
	"photo_volumes.volume_id":        true,
	"photo_tag_migrations.volume_id": true,
}

// shareKeyPackets is the base64 key packets of an armored share passphrase,
// or "" when it has none.
func shareKeyPackets(armored string) string {
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil || len(msg.BinaryKeyPacket()) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(msg.BinaryKeyPacket())
}

// lockedVolume checks, inside tx, that volumeID is a locked personal volume
// of userID, and says whether it is a photos volume.
func lockedVolume(tx *sql.Tx, userID, volumeID string) (photos bool, err error) {
	if err := lockVolume(context.TODO(), tx, volumeID); err != nil {
		return false, err
	}
	var owner, orgID string
	var locked int
	err = tx.QueryRow(`SELECT user_id, org_id, locked FROM volumes WHERE id=? AND state=1`, volumeID).Scan(&owner, &orgID, &locked)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != userID) {
		return false, errNotFound
	}
	if err != nil {
		return false, err
	}
	if locked != 1 || orgID != "" {
		return false, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The volume is not locked")
	}
	return isPhotoVolume(context.TODO(), tx, volumeID)
}

// signingKey is the address key a restore re-encrypts and signs with.
type signingKey struct {
	addressID, keyID, email string
	ids                     map[uint64]bool // the key's own key ID and its subkeys'
}

// restoreSigningKey resolves AddressKeyID and SignatureAddress: an active key
// of one of the caller's own addresses, whose email is SignatureAddress.
func restoreSigningKey(tx *sql.Tx, userID, keyID, email string) (*signingKey, error) {
	var addressID, stored, pub string
	err := tx.QueryRow(`SELECT a.id, a.email, k.public_key FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE k.id=? AND a.user_id=? AND k.id NOT IN (SELECT key_id FROM inactive_address_keys)`, keyID, userID).Scan(&addressID, &stored, &pub)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown address key")
	}
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(publicEmail(stored), strings.TrimSpace(email)) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The address key is not a key of the signature address")
	}
	k, err := crypto.NewKeyFromArmored(pub)
	if err != nil {
		return nil, err
	}
	// v6 keys (and their PKESKs and signatures) have a key ID too: the
	// first eight bytes of the fingerprint.
	ids := map[uint64]bool{}
	if e := k.GetEntity(); e != nil {
		ids[e.PrimaryKey.KeyId] = true
		for _, sub := range e.Subkeys {
			ids[sub.PublicKey.KeyId] = true
		}
	}
	return &signingKey{addressID: addressID, keyID: keyID, email: publicEmail(stored), ids: ids}, nil
}

// signedBy reports whether an armored detached signature names one of ids
// as its issuer. The signed passphrase is secret, so the signature itself
// can only be checked by the clients.
func signedBy(sig string, ids map[uint64]bool) bool {
	if cryptocompat.ValidateArmoredSignature(sig) != nil {
		return false
	}
	data, err := cryptocompat.Dearmor(sig, cryptocompat.ArmorSignature)
	if err != nil {
		return false
	}
	r := packet.NewReader(bytes.NewReader(data))
	for {
		p, err := r.Next()
		if err != nil {
			return false
		}
		if s, ok := p.(*packet.Signature); ok && s.IssuerKeyId != nil && ids[*s.IssuerKeyId] {
			return true
		}
	}
}

func armoredMessage(s string) bool {
	_, err := cryptocompat.ValidateArmoredMessage(s)
	return err == nil
}

// rekeyedPassphrase is the share passphrase with its key packets replaced by
// keyPacketB64, which must be key packets (PKESK) for the signing key only.
// The encrypted data packet stays as it is, so the passphrase does too.
func rekeyedPassphrase(armored, keyPacketB64 string, k *signingKey) (string, error) {
	if len(keyPacketB64) > 32<<10 {
		return "", errBadInput
	}
	if _, err := cryptocompat.ValidateKeyPacket(keyPacketB64); err != nil {
		return "", errBadInput
	}
	kp, _ := base64.StdEncoding.DecodeString(keyPacketB64)
	r := packet.NewReader(bytes.NewReader(kp))
	for {
		p, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", errBadInput
		}
		if ek, ok := p.(*packet.EncryptedKey); !ok || !k.ids[ek.KeyId] {
			return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "The key packet is not for the address key")
		}
	}
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		return "", err
	}
	return crypto.NewPGPSplitMessage(kp, msg.BinaryDataPacket()).Armor()
}

type restoreMainShare struct {
	LockedShareID, Name, Hash, NodePassphrase, NodePassphraseSignature string
	NodeHashKey                                                        *string
}

type restoreKeyShare struct {
	LockedShareID, ShareKeyPacket, PassphraseSignature string
}

// restoreRequest is the body of PUT drive/volumes/{volumeID}/restore.
type restoreRequest struct {
	SignatureAddress, AddressKeyID string
	MainShares                     []restoreMainShare
	Devices, PhotoShares           []restoreKeyShare
}

// keyShares are the device and photo shares, which only get a new key.
func (r *restoreRequest) keyShares() []restoreKeyShare {
	return append(append([]restoreKeyShare{}, r.Devices...), r.PhotoShares...)
}

func (r *restoreRequest) valid() bool {
	n := len(r.MainShares) + len(r.Devices) + len(r.PhotoShares)
	if r.SignatureAddress == "" || r.AddressKeyID == "" || n == 0 || n > maxRestoreShares {
		return false
	}
	for _, m := range r.MainShares {
		if m.LockedShareID == "" || m.Hash == "" || len(m.Hash) > 256 || !armoredMessage(m.Name) || !armoredMessage(m.NodePassphrase) ||
			(m.NodeHashKey != nil && *m.NodeHashKey != "" && !armoredMessage(*m.NodeHashKey)) {
			return false
		}
	}
	for _, d := range r.keyShares() {
		if d.LockedShareID == "" || d.ShareKeyPacket == "" || d.PassphraseSignature == "" {
			return false
		}
	}
	return true
}

// signedBy checks that every passphrase is signed with the address key.
func (r *restoreRequest) signedBy(ids map[uint64]bool) error {
	for _, m := range r.MainShares {
		if !signedBy(m.NodePassphraseSignature, ids) {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, "The node passphrase is not signed with the address key")
		}
	}
	for _, d := range r.keyShares() {
		if !signedBy(d.PassphraseSignature, ids) {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, "The share passphrase is not signed with the address key")
		}
	}
	return nil
}

// coversEveryShare checks that the request names every main, device and
// photo share of the volume, each once and with its own type.
func (r *restoreRequest) coversEveryShare(tx *sql.Tx, from string) error {
	rows, err := tx.Query(`SELECT id, type FROM shares WHERE volume_id=? AND type IN (1,3,4)`, from)
	if err != nil {
		return err
	}
	pending := map[string]int{}
	for rows.Next() {
		var id string
		var typ int
		if err := rows.Scan(&id, &typ); err != nil {
			rows.Close()
			return err
		}
		pending[id] = typ
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	type named struct {
		id  string
		typ int
	}
	var names []named
	for _, m := range r.MainShares {
		names = append(names, named{m.LockedShareID, shareTypeMain})
	}
	for _, d := range r.Devices {
		names = append(names, named{d.LockedShareID, shareTypeDevice})
	}
	for _, p := range r.PhotoShares {
		names = append(names, named{p.LockedShareID, shareTypePhotos})
	}
	for _, n := range names {
		if t, ok := pending[n.id]; !ok || t != n.typ {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "The share is not a locked share of this volume")
		}
		delete(pending, n.id)
	}
	if len(pending) > 0 {
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Every main, device and photo share of the volume must be restored at once")
	}
	return nil
}

// rekeyShare gives a device or photo share a passphrase the new address
// key opens.
func rekeyShare(tx *sql.Tx, from string, d restoreKeyShare, key *signingKey) error {
	var pass string
	if err := tx.QueryRow(`SELECT passphrase FROM shares WHERE id=? AND volume_id=?`, d.LockedShareID, from).Scan(&pass); err != nil {
		return err
	}
	rekeyed, err := rekeyedPassphrase(pass, d.ShareKeyPacket, key)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE shares SET passphrase=?, passphrase_sig=?, address_id=?, address_key_id=?, creator=? WHERE id=?`,
		rekeyed, d.PassphraseSignature, key.addressID, key.keyID, key.email, d.LockedShareID)
	return err
}

// moveMainShare moves a main share's root folder into the new volume's
// root, and deletes the share. It returns the folder's link ID.
func (s *Server) moveMainShare(ctx context.Context, tx *sql.Tx, from, into, intoRoot string, m restoreMainShare, key *signingKey) (string, error) {
	var rootID string
	if err := tx.QueryRow(`SELECT link_id FROM shares WHERE id=? AND volume_id=?`, m.LockedShareID, from).Scan(&rootID); err != nil {
		return "", err
	}
	root, err := getLink(ctx, tx, from, rootID)
	if err != nil {
		return "", err
	}
	if root.Type != linkFolder || root.State != stateActive || root.ParentID.Valid {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The share's root folder cannot be restored")
	}
	if err := nameConflict(ctx, tx, into, intoRoot, m.Hash, ""); err != nil {
		return "", err
	}
	height, err := store.SubtreeHeight(ctx, tx, from, root.ID)
	if err != nil {
		return "", err
	}
	if err := s.checkFolderLimits(ctx, tx, into, intoRoot, root.ID, height); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE links SET parent_id=?, name=?, name_hash=?, node_passphrase=?, node_passphrase_sig=?,
		signature_email=?, name_signature_email=?, node_hash_key=COALESCE(?, node_hash_key), modified=? WHERE id=? AND volume_id=?`,
		intoRoot, m.Name, m.Hash, m.NodePassphrase, m.NodePassphraseSignature, key.email, key.email, optStr(m.NodeHashKey),
		store.Now(), root.ID, from); err != nil {
		return "", err
	}
	sets := map[string][]any{"share": {m.LockedShareID}}
	if err := collectOwnedIDs(tx, []ownedIDs{{"shareurl", `SELECT id FROM share_urls WHERE share_id=?`}}, m.LockedShareID, sets); err != nil {
		return "", err
	}
	if err := deleteOwnedRows(tx, sets, nil); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM watermark_policies WHERE scope='share' AND scope_id=?`, m.LockedShareID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM shares WHERE id=?`, m.LockedShareID); err != nil {
		return "", err
	}
	return root.ID, nil
}

// volumeEmpty checks that nothing holding data is left in the locked
// volume: what isn't moved fails the restore rather than be dropped.
func volumeEmpty(tx *sql.Tx, from string) error {
	for _, q := range []string{`SELECT COUNT(*) FROM links WHERE volume_id=?`, `SELECT COUNT(*) FROM blocks WHERE volume_id=?`,
		`SELECT COUNT(*) FROM revisions WHERE volume_id=?`, `SELECT COUNT(*) FROM shares WHERE volume_id=?`} {
		var left int
		if err := tx.QueryRow(q, from).Scan(&left); err != nil {
			return err
		}
		if left > 0 {
			return fmt.Errorf("restore of volume %s left rows behind: %s", from, q)
		}
	}
	return nil
}

// restoreVolume restores a locked volume into the caller's new volume (see
// the top of this file), in one transaction. Only the owner may, only a
// locked volume, and only all of its main, device and photo shares at once:
// a share left out would have nowhere to stay once the volume is gone.
func (s *Server) restoreVolume(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	// It rewrites the old volume's keys for good: not from a session alone.
	if _, err := s.requirePassword(c, srpProof{}); err != nil {
		return nil, err
	}
	var req restoreRequest
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !req.valid() {
		return nil, errBadInput
	}
	from := a.volumeID
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		into, err := s.restoreInto(c.Context(), tx, c.userID, from, &req)
		if err != nil {
			return err
		}
		if err := addUserEvent(tx, c.userID, userEventShare); err != nil {
			return err
		}
		return appendAuditTx(tx, auditRecord{tenant: c.tenantID, user: c.userID, session: c.uid, action: "drive.locked_volume_restore",
			target: fmt.Sprintf("volumeID=%s,into=%s,main=%d,devices=%d,photos=%d", from, into, len(req.MainShares), len(req.Devices), len(req.PhotoShares)),
			ip:     s.clientIP(c.r), requestID: obs.RequestID(c.Context())})
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// restoreInto does restoreVolume's work in tx, and returns the volume the
// locked one went into.
func (s *Server) restoreInto(ctx context.Context, tx *sql.Tx, userID, from string, req *restoreRequest) (string, error) {
	photos, err := lockedVolume(tx, userID, from)
	if err != nil {
		return "", err
	}
	// A hold keeps the ciphertext and its keys as they are (org_holds.go),
	// and a restore replaces some of them.
	if err := refuseIfVolumeHeld(tx, from); err != nil {
		return "", err
	}
	key, err := restoreSigningKey(tx, userID, req.AddressKeyID, req.SignatureAddress)
	if err != nil {
		return "", err
	}
	if err := req.signedBy(key.ids); err != nil {
		return "", err
	}
	var into string
	if photos {
		into, err = s.userPhotoVolume(ctx, tx, userID)
	} else {
		into, err = s.mainVolume(tx, userID)
	}
	if err != nil {
		return "", err
	}
	if err := lockVolume(ctx, tx, into); err != nil {
		return "", err
	}
	intoRoot, err := volumeRoot(ctx, tx, into)
	if err != nil {
		return "", err
	}
	if err := req.coversEveryShare(tx, from); err != nil {
		return "", err
	}
	for _, d := range req.keyShares() {
		if err := rekeyShare(tx, from, d, key); err != nil {
			return "", err
		}
	}
	var moved []string
	for _, m := range req.MainShares {
		id, err := s.moveMainShare(ctx, tx, from, into, intoRoot, m, key)
		if err != nil {
			return "", err
		}
		moved = append(moved, id)
	}
	// Members of the volume's other shares see them move.
	if err := notifyShareMembers(tx, store.ShareSelect{VolumeID: from}); err != nil {
		return "", err
	}
	if err := notifyInvitees(tx, store.ShareSelect{VolumeID: from}); err != nil {
		return "", err
	}
	if err := moveVolumeRows(tx, from, into); err != nil {
		return "", err
	}
	for _, id := range moved {
		l, err := getLink(ctx, tx, into, id)
		if err != nil {
			return "", err
		}
		if err := addEvent(ctx, tx, into, evCreate, l); err != nil {
			return "", err
		}
	}
	if err := volumeEmpty(tx, from); err != nil {
		return "", err
	}
	return into, deleteOwnedRows(tx, map[string][]any{"volume": {from}}, nil)
}

// moveVolumeRows points every row of volume from at volume to, through the
// volume columns of userDelete's registry, so a new table is moved too.
func moveVolumeRows(tx *sql.Tx, from, to string) error {
	var cols []string
	for tc, set := range userColumns {
		if set == "volume" && !volumeRowsDropped[tc] {
			cols = append(cols, tc)
		}
	}
	sort.Strings(cols)
	for _, tc := range cols {
		table, col, _ := strings.Cut(tc, ".")
		if _, err := tx.Exec(fmt.Sprintf(`UPDATE %s SET %s=? WHERE %s=?`, table, col, col), to, from); err != nil {
			return fmt.Errorf("%s: %w", tc, err)
		}
	}
	return nil
}

// deleteLockedVolumes deletes a locked volume of the caller and everything
// in it: files, shares with their members, invitations and public links,
// devices and photos. Its blocks are removed from storage after the commit.
// A legal hold refuses it.
func (s *Server) deleteLockedVolumes(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	// Nothing can bring the data back: not from a session alone.
	if _, err := s.requirePassword(c, srpProof{}); err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := lockedVolume(tx, c.userID, volumeID); err != nil {
			return err
		}
		if err := refuseIfVolumeHeld(tx, volumeID); err != nil {
			return err
		}
		if err := notifyShareMembers(tx, store.ShareSelect{VolumeID: volumeID}); err != nil {
			return err
		}
		if err := notifyInvitees(tx, store.ShareSelect{VolumeID: volumeID}); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM watermark_policies WHERE scope='share' AND scope_id IN (SELECT id FROM shares WHERE volume_id=?)`, volumeID); err != nil {
			return err
		}
		// Blocks are detached rather than deleted, so removeOrphanBlocks
		// removes their data too.
		if _, err := tx.Exec(detachBlocks+`volume_id=?`, volumeID); err != nil {
			return err
		}
		sets := map[string][]any{}
		if err := collectOwnedIDs(tx, volumeOwned, volumeID, sets); err != nil {
			return err
		}
		if err := deleteOwnedRows(tx, sets, func(tc string) bool { return strings.HasPrefix(tc, "blocks.") }); err != nil {
			return err
		}
		if err := addUserEvent(tx, c.userID, userEventShare); err != nil {
			return err
		}
		if err := addUserEvent(tx, c.userID, userEventUser); err != nil {
			return err
		}
		return appendAuditTx(tx, auditRecord{tenant: c.tenantID, user: c.userID, session: c.uid, action: "drive.locked_volume_delete",
			target: "volumeID=" + volumeID, ip: s.clientIP(c.r), requestID: obs.RequestID(c.Context())})
	})
	if err != nil {
		return nil, err
	}
	s.removeOrphanBlocks()
	return J{}, nil
}
