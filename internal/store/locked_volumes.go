package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Restoring and deleting the locked volumes left behind by a password
// reset (internal/server/locked_volumes.go).

// LiveVolumeLock returns a live volume's owner, organization ("" for a
// personal one) and whether it is locked, or ErrNotFound.
func LiveVolumeLock(ctx context.Context, q Querier, volumeID string) (owner, orgID string, locked bool, err error) {
	var l int
	err = q.QueryRowContext(ctx, `SELECT user_id, org_id, locked FROM volumes WHERE id=? AND state=1`, volumeID).Scan(&owner, &orgID, &l)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return owner, orgID, l == 1, err
}

// ActiveAddressKey returns the address and email of an active key of one of
// userID's addresses, with its public key, or ErrNotFound.
func ActiveAddressKey(ctx context.Context, q Querier, userID, keyID string) (addressID, email, publicKey string, err error) {
	err = q.QueryRowContext(ctx, `SELECT a.id, a.email, k.public_key FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE k.id=? AND a.user_id=? AND k.id NOT IN (SELECT key_id FROM inactive_address_keys)`, keyID, userID).Scan(&addressID, &email, &publicKey)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return addressID, email, publicKey, err
}

// RootShareTypes maps each main, device and photo share of a volume to its
// type.
func RootShareTypes(ctx context.Context, q Querier, volumeID string) (map[string]int, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, type FROM shares WHERE volume_id=? AND type IN (1,3,4)`, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var typ int
		if err := rows.Scan(&id, &typ); err != nil {
			return nil, err
		}
		out[id] = typ
	}
	return out, rows.Err()
}

// ShareInVolume returns a share's link and passphrase when it is in
// volumeID, or ErrNotFound.
func ShareInVolume(ctx context.Context, q Querier, shareID, volumeID string) (linkID, passphrase string, err error) {
	err = q.QueryRowContext(ctx, `SELECT link_id, passphrase FROM shares WHERE id=? AND volume_id=?`, shareID, volumeID).Scan(&linkID, &passphrase)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return linkID, passphrase, err
}

// ShareSigner is who a share's passphrase is signed by.
type ShareSigner struct {
	AddressID, KeyID, Email string
}

// RekeyShare stores a share's passphrase, encrypted and signed again by s.
func RekeyShare(ctx context.Context, q Querier, shareID, passphrase, signature string, s ShareSigner) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE shares SET passphrase=?, passphrase_sig=?, address_id=?, address_key_id=?, creator=? WHERE id=?`,
		passphrase, signature, s.AddressID, s.KeyID, s.Email, shareID)
	return err
}

// MovedRoot is how a locked volume's root folder lands in the new volume.
type MovedRoot struct {
	ParentID, Name, Hash, NodePassphrase, NodePassphraseSig, SignatureEmail string
	NodeHashKey                                                             sql.NullString // kept when not Valid
}

// MoveRootLink makes a locked volume's root link a folder under ParentID.
func MoveRootLink(ctx context.Context, q Querier, volumeID, linkID string, m MovedRoot, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET parent_id=?, name=?, name_hash=?, node_passphrase=?, node_passphrase_sig=?,
		signature_email=?, name_signature_email=?, node_hash_key=COALESCE(?, node_hash_key), modified=? WHERE id=? AND volume_id=?`,
		m.ParentID, m.Name, m.Hash, m.NodePassphrase, m.NodePassphraseSig, m.SignatureEmail, m.SignatureEmail, m.NodeHashKey,
		now, linkID, volumeID)
	return err
}

// DeleteShareRow deletes a share and its watermark policy (not its
// members or links).
func DeleteShareRow(ctx context.Context, q Querier, shareID string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM watermark_policies WHERE scope='share' AND scope_id=?`, shareID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM shares WHERE id=?`, shareID)
	return err
}

// VolumeLeftovers names the first kind of row (links, blocks, revisions or
// shares) still in a volume, or "" when there is none.
func VolumeLeftovers(ctx context.Context, q Querier, volumeID string) (string, error) {
	for _, table := range []string{"links", "blocks", "revisions", "shares"} {
		var left int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE volume_id=?`, volumeID).Scan(&left); err != nil {
			return "", err
		}
		if left > 0 {
			return table, nil
		}
	}
	return "", nil
}

// MoveColumnValue points the rows of table whose column holds from at to.
// table and column come from the caller's fixed list, never from input.
func MoveColumnValue(ctx context.Context, q Querier, table, column, from, to string) error {
	_, err := q.ExecContext(ctxWrite(ctx), fmt.Sprintf(`UPDATE %s SET %s=? WHERE %s=?`, table, column, column), to, from)
	return err
}

// DeleteVolumeShareWatermarks deletes the watermark policies of a volume's
// shares.
func DeleteVolumeShareWatermarks(ctx context.Context, q Querier, volumeID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM watermark_policies WHERE scope='share' AND scope_id IN (SELECT id FROM shares WHERE volume_id=?)`, volumeID)
	return err
}

// DetachVolumeBlocks detaches a volume's blocks from their revisions, so
// that the orphan sweep removes their data.
func DetachVolumeBlocks(ctx context.Context, q Querier, volumeID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), DetachBlocksSQL+`volume_id=?`, volumeID)
	return err
}
