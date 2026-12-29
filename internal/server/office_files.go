package server

import (
	"errors"

	"github.com/naifqarni/vaultdrive/internal/store"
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
	var changed []store.RecentFile
	volumeID, err := store.MainVolume(c.Context(), c.db(), c.userID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err == nil {
		if changed, err = store.RecentlyChanged(c.Context(), c.db(), volumeID, officeMIMETypes, officeFilesMax); err != nil {
			return nil, err
		}
	}
	opened, err := store.RecentlyOpened(c.Context(), c.db(), c.userID, officeMIMETypes, officeFilesMax)
	if err != nil {
		return nil, err
	}
	items := mergeRecent(changed, opened)
	sortRecent(items, func(it store.RecentFile) (int64, string) { return it.Time, it.LinkID })
	out := []J{}
	rights := readRights{}
	for _, it := range items {
		if len(out) == officeFilesMax {
			break
		}
		ok, err := s.canRead(rights, c.db(), c.userID, it.VolumeID, it.LinkID)
		if err == nil && ok {
			var trashed bool
			trashed, err = store.InTrash(c.Context(), c.db(), it.VolumeID, it.LinkID)
			ok = !trashed
		}
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, J{"VolumeID": it.VolumeID, "LinkID": it.LinkID, "Time": it.Time})
		}
	}
	return J{"Items": out}, nil
}
