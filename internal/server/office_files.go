package server

import (
	"database/sql"
	"errors"
	"strings"
)

// The Docs page's list: the office files (documents, spreadsheets and
// presentations) a person has, for the web app's Docs home
// (web/office/drive/VdDocsApp.tsx). A vaultdrive extension, no Proton client
// calls it.
//
//	GET /drive/v2/office/files   the caller's office files, newest first
//
// The server only lists ids, as GET /drive/v2/recent does. It already holds
// each file's MIME type in the clear (Proton's API sends it so), so filtering
// on it here tells the server nothing new; names are decrypted in the
// browser.
//
// Listed: office files in the caller's own files (their first personal
// volume), and office files elsewhere that they opened lately and can still
// read (shared with them, or in an organization's shared drive). Trashed
// files, and files in a trashed folder, are left out.

// officeFilesMax bounds the list, and with it the work of one request: each
// query yields at most this many candidates, and each candidate costs an
// access check and a trash check.
const officeFilesMax = 200 // items GET /drive/v2/office/files lists

// officeMIMETypes are the types the office editor opens (web/office/drive/officeFiles.ts).
// Proton Docs' own documents (application/vnd.proton.doc) are not among them.
var officeMIMETypes = []string{
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"application/msword",
	"application/vnd.ms-excel",
	"application/vnd.ms-powerpoint",
	"application/vnd.oasis.opendocument.text",
	"application/vnd.oasis.opendocument.spreadsheet",
	"application/vnd.oasis.opendocument.presentation",
	"application/rtf",
}

func (s *Server) officeFileRoutes() {
	s.handle("GET /drive/v2/office/files", true, s.listOfficeFiles)
}

func (s *Server) listOfficeFiles(c *ctx) (J, error) {
	type item struct {
		volumeID, linkID string
		time             int64
	}
	var items []item
	seen := map[[2]string]int{}
	marks := "?" + strings.Repeat(",?", len(officeMIMETypes)-1)
	add := func(query string, args ...any) error {
		for _, m := range officeMIMETypes {
			args = append(args, m)
		}
		args = append(args, officeFilesMax)
		rows, err := c.db().Query(query+` AND l.mime IN (`+marks+`) ORDER BY t DESC, l.id LIMIT ?`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.volumeID, &it.linkID, &it.time); err != nil {
				return err
			}
			key := [2]string{it.volumeID, it.linkID}
			if i, dup := seen[key]; dup {
				items[i].time = max(items[i].time, it.time)
				continue
			}
			seen[key] = len(items)
			items = append(items, it)
		}
		return rows.Err()
	}
	var volumeID string
	err := c.db().QueryRow(`SELECT id FROM volumes WHERE user_id=? AND state=1 AND locked=0 AND org_id='' AND id NOT IN (SELECT volume_id FROM photo_volumes) ORDER BY created LIMIT 1`, c.userID).Scan(&volumeID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if volumeID != "" {
		if err := add(`SELECT l.volume_id, l.id, l.modified AS t FROM links l
			WHERE l.volume_id=? AND l.state=? AND l.type=?`, volumeID, stateActive, linkFile); err != nil {
			return nil, err
		}
	}
	if err := add(`SELECT r.volume_id, r.link_id, r.access_time AS t FROM recently_accessed r
		JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=? AND l.type=?
		WHERE r.user_id=?`, stateActive, linkFile, c.userID); err != nil {
		return nil, err
	}
	sortRecent(items, func(it item) (int64, string) { return it.time, it.linkID })
	out := []J{}
	rights := readRights{}
	for _, it := range items {
		if len(out) == officeFilesMax {
			break
		}
		ok, err := s.canRead(rights, c.db(), c.userID, it.volumeID, it.linkID)
		if err == nil && ok {
			var trashed bool
			trashed, err = inTrash(c.db(), it.volumeID, it.linkID)
			ok = !trashed
		}
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, J{"VolumeID": it.volumeID, "LinkID": it.linkID, "Time": it.time})
		}
	}
	return J{"Items": out}, nil
}
