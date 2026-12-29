package store

import (
	"context"
	"database/sql"
	"errors"
)

// Office co-editing rooms: one row per open file in office_rooms, its
// members in office_members and its unsaved edits in office_log. The
// server changes a room only inside a transaction that holds the room's
// lock; the functions here that take a *sql.Tx expect that.

// dbNow is the database's clock, in unix seconds: every server's member
// times and the sweep's cutoff come from one clock.
const dbNow = `CAST(EXTRACT(EPOCH FROM now()) AS bigint)`

// OfficeRoom is a room's row.
type OfficeRoom struct {
	Room       string
	Seq        int64 // the last edit's number
	CPRev      string
	CPSeq      int64 // the last edit the saved revision CPRev holds
	LastMember int64 // the last member number given out
	LogEntries int64
	LogBytes   int64
	EmptySince int64 // 0 while it has members
}

// OfficeMember is one connection in a room.
type OfficeMember struct {
	ID    int
	User  string
	Name  string
	Write bool
}

// OfficeLogEntry is one unsaved edit.
type OfficeLogEntry struct {
	Seq  int64
	From int
	D    string
}

// OfficeMemberKey names a member of a room.
type OfficeMemberKey struct {
	VolumeID, LinkID string
	ID               int
}

// OfficeRoomKey names a room.
type OfficeRoomKey struct {
	VolumeID, LinkID string
}

// DBNow is the database's clock, in unix seconds.
func DBNow(ctx context.Context, q Querier) (int64, error) {
	var now int64
	err := q.QueryRowContext(ctx, `SELECT `+dbNow).Scan(&now)
	return now, err
}

// OpenOfficeRoom makes the file's room, with the id room, unless it is
// there already, and locks it.
func OpenOfficeRoom(ctx context.Context, tx *sql.Tx, volumeID, linkID, room string) (OfficeRoom, error) {
	if _, err := tx.ExecContext(ctxWrite(ctx), `INSERT INTO office_rooms(volume_id, link_id, room_id) VALUES(?,?,?)
		ON CONFLICT (volume_id, link_id) DO NOTHING`, volumeID, linkID, room); err != nil {
		return OfficeRoom{}, err
	}
	return LockOfficeRoom(ctx, tx, volumeID, linkID)
}

// LockOfficeRoom reads a room and locks its row until the transaction
// ends. A room that is not there is ErrNotFound.
func LockOfficeRoom(ctx context.Context, tx *sql.Tx, volumeID, linkID string) (OfficeRoom, error) {
	var r OfficeRoom
	err := tx.QueryRowContext(ctx, `SELECT room_id, seq, cp_rev, cp_seq, last_member, log_entries, log_bytes, empty_since
		FROM office_rooms WHERE volume_id=? AND link_id=? FOR UPDATE`, volumeID, linkID).
		Scan(&r.Room, &r.Seq, &r.CPRev, &r.CPSeq, &r.LastMember, &r.LogEntries, &r.LogBytes, &r.EmptySince)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

// OfficeMemberCount is how many members a room has.
func OfficeMemberCount(ctx context.Context, q Querier, volumeID, linkID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM office_members WHERE volume_id=? AND link_id=?`, volumeID, linkID).Scan(&n)
	return n, err
}

// IsOfficeMember reports whether member id is still in the room.
func IsOfficeMember(ctx context.Context, q Querier, volumeID, linkID string, id int) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM office_members WHERE volume_id=? AND link_id=? AND id=?`,
		volumeID, linkID, id).Scan(&n)
	return n > 0, err
}

// AddOfficeMember puts m in the locked room, as one of server's
// connections, and makes it the room's last member number.
func AddOfficeMember(ctx context.Context, tx *sql.Tx, volumeID, linkID string, m OfficeMember, server string) error {
	write := 0
	if m.Write {
		write = 1
	}
	ctx = ctxWrite(ctx)
	if _, err := tx.ExecContext(ctx, `INSERT INTO office_members(volume_id, link_id, id, user_id, name, write, server, seen)
		VALUES(?,?,?,?,?,?,?,`+dbNow+`)`, volumeID, linkID, m.ID, m.User, m.Name, write, server); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE office_rooms SET last_member=?, empty_since=0 WHERE volume_id=? AND link_id=?`,
		m.ID, volumeID, linkID)
	return err
}

// OfficeMembers lists a room's members by number.
func OfficeMembers(ctx context.Context, q Querier, volumeID, linkID string) ([]OfficeMember, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, user_id, name, write FROM office_members WHERE volume_id=? AND link_id=? ORDER BY id`,
		volumeID, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OfficeMember{}
	for rows.Next() {
		var m OfficeMember
		var w int
		if err := rows.Scan(&m.ID, &m.User, &m.Name, &w); err != nil {
			return nil, err
		}
		m.Write = w != 0
		out = append(out, m)
	}
	return out, rows.Err()
}

// OfficeLogAfter lists a room's edits after seq, in order.
func OfficeLogAfter(ctx context.Context, q Querier, volumeID, linkID string, seq int64) ([]OfficeLogEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT seq, member, d FROM office_log WHERE volume_id=? AND link_id=? AND seq>? ORDER BY seq`,
		volumeID, linkID, seq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OfficeLogEntry{}
	for rows.Next() {
		var e OfficeLogEntry
		if err := rows.Scan(&e.Seq, &e.From, &e.D); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// OfficeLogEntryAt reads one edit back. One that is gone is ErrNotFound.
func OfficeLogEntryAt(ctx context.Context, q Querier, volumeID, linkID string, seq int64) (string, error) {
	var d string
	err := q.QueryRowContext(ctx, `SELECT d FROM office_log WHERE volume_id=? AND link_id=? AND seq=?`, volumeID, linkID, seq).Scan(&d)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return d, err
}

// RemoveOfficeMember takes member id out of the locked room, marking the
// room empty from now if it was the last. It reports whether the member
// was there.
func RemoveOfficeMember(ctx context.Context, tx *sql.Tx, volumeID, linkID string, id int) (bool, error) {
	ctx = ctxWrite(ctx)
	res, err := tx.ExecContext(ctx, `DELETE FROM office_members WHERE volume_id=? AND link_id=? AND id=?`, volumeID, linkID, id)
	if ok, err := oneRow(res, err); err != nil || !ok {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE office_rooms SET empty_since=`+dbNow+` WHERE volume_id=? AND link_id=?
		AND NOT EXISTS (SELECT 1 FROM office_members WHERE volume_id=? AND link_id=?)`, volumeID, linkID, volumeID, linkID)
	return true, err
}

// OfficeVolumeLogBytes is the size of every unsaved edit in a volume's
// rooms, as the rooms count it.
func OfficeVolumeLogBytes(ctx context.Context, q Querier, volumeID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(log_bytes),0) FROM office_rooms WHERE volume_id=?`, volumeID).Scan(&n)
	return n, err
}

// AppendOfficeLog adds edit seq, the room's next, to the locked room.
func AppendOfficeLog(ctx context.Context, tx *sql.Tx, volumeID, linkID string, seq int64, from int, d string) error {
	ctx = ctxWrite(ctx)
	if _, err := tx.ExecContext(ctx, `INSERT INTO office_log(volume_id, link_id, seq, member, d, created) VALUES(?,?,?,?,?,`+dbNow+`)`,
		volumeID, linkID, seq, from, d); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE office_rooms SET seq=?, log_entries=log_entries+1, log_bytes=log_bytes+? WHERE volume_id=? AND link_id=?`,
		seq, int64(len(d)), volumeID, linkID)
	return err
}

// SetOfficeCheckpoint records that revision rev holds the locked room's
// edits up to seq, from the checkpoint at cp: those edits stop counting
// against the room's log limits.
func SetOfficeCheckpoint(ctx context.Context, tx *sql.Tx, volumeID, linkID, rev string, cp, seq int64) error {
	var entries, bytes int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(OCTET_LENGTH(d)),0) FROM office_log
		WHERE volume_id=? AND link_id=? AND seq>? AND seq<=?`, volumeID, linkID, cp, seq).Scan(&entries, &bytes); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctxWrite(ctx), `UPDATE office_rooms SET cp_rev=?, cp_seq=?, log_entries=log_entries-?, log_bytes=log_bytes-?
		WHERE volume_id=? AND link_id=?`, rev, seq, entries, bytes, volumeID, linkID)
	return err
}

// TouchOfficeMember marks one of server's members as seen now. It reports
// whether the member is still there as that server's.
func TouchOfficeMember(ctx context.Context, q Querier, volumeID, linkID string, id int, server string) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE office_members SET seen=`+dbNow+` WHERE volume_id=? AND link_id=? AND id=? AND server=?`,
		volumeID, linkID, id, server)
	return oneRow(res, err)
}

// StaleOfficeMembers lists the members last seen before before.
func StaleOfficeMembers(ctx context.Context, q Querier, before int64) ([]OfficeMemberKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT volume_id, link_id, id FROM office_members WHERE seen<?`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OfficeMemberKey{}
	for rows.Next() {
		var k OfficeMemberKey
		if err := rows.Scan(&k.VolumeID, &k.LinkID, &k.ID); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// OfficeMemberSeen is when a member was last seen. One that is gone is
// ErrNotFound.
func OfficeMemberSeen(ctx context.Context, q Querier, k OfficeMemberKey) (int64, error) {
	var seen int64
	err := q.QueryRowContext(ctx, `SELECT seen FROM office_members WHERE volume_id=? AND link_id=? AND id=?`,
		k.VolumeID, k.LinkID, k.ID).Scan(&seen)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return seen, err
}

// DropSavedOfficeLog deletes, in every room, the edits a saved revision
// holds that were made before before.
func DropSavedOfficeLog(ctx context.Context, q Querier, before int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM office_log l USING office_rooms r
		WHERE l.volume_id=r.volume_id AND l.link_id=r.link_id AND l.seq<=r.cp_seq AND l.created<?`, before)
	return err
}

// EmptyOfficeRooms lists the rooms empty since before before.
func EmptyOfficeRooms(ctx context.Context, q Querier, before int64) ([]OfficeRoomKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT volume_id, link_id FROM office_rooms WHERE empty_since>0 AND empty_since<?`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OfficeRoomKey{}
	for rows.Next() {
		var k OfficeRoomKey
		if err := rows.Scan(&k.VolumeID, &k.LinkID); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// DeleteOfficeRoom deletes a locked room and its log.
func DeleteOfficeRoom(ctx context.Context, tx *sql.Tx, volumeID, linkID string) error {
	ctx = ctxWrite(ctx)
	if _, err := tx.ExecContext(ctx, `DELETE FROM office_log WHERE volume_id=? AND link_id=?`, volumeID, linkID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM office_rooms WHERE volume_id=? AND link_id=?`, volumeID, linkID)
	return err
}
