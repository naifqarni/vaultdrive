package server

import (
	"cmp"
	"database/sql"
	"errors"
	"slices"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Favorites and Recent of the Files page, vaultdrive extensions (no Proton
// client calls them): the web app's Favorites and Recent views
// (web/files-look) list what these routes return and decrypt the names with
// the Drive SDK, as every other view does. The server only sees ids.
//
//	GET    /drive/v2/favorites                       the caller's favorites, newest first
//	PUT    /drive/v2/favorites/{volumeID}/{linkID}   star an item the caller can read
//	DELETE /drive/v2/favorites/{volumeID}/{linkID}   unstar it (not found if it was not starred)
//	GET    /drive/v2/recent                          files the caller opened or that changed in their files
const (
	favoritesMax = 1000 // favorites one person can have
	recentMax    = 50   // items GET /drive/v2/recent lists
)

func (s *Server) favoriteRoutes() {
	s.handle("GET /drive/v2/favorites", true, s.listFavorites)
	s.handle("PUT /drive/v2/favorites/{volumeID}/{linkID}", true, s.addFavorite)
	s.handle("DELETE /drive/v2/favorites/{volumeID}/{linkID}", true, s.removeFavorite)
	s.handle("GET /drive/v2/recent", true, s.listRecent)
}

// listFavorites lists the caller's favorites that are still there and that
// they can still read. The others are forgotten.
func (s *Server) listFavorites(c *ctx) (J, error) {
	type fav struct {
		volumeID, linkID string
		created          int64
		state            sql.NullInt64
	}
	// The caller's own stars are read across organizations, so that a star
	// in a share they have since lost (whose organization their scope no
	// longer reaches) is found and forgotten. What is listed is still only
	// what canRead allows under the request's scope.
	own := s.st.SystemQ("favorites: the caller's own stars, to forget the unreadable ones")
	rows, err := own.Query(`SELECT f.volume_id, f.link_id, f.created, l.state FROM favorites f
		LEFT JOIN links l ON l.volume_id=f.volume_id AND l.id=f.link_id
		WHERE f.user_id=? ORDER BY f.created DESC, f.link_id`, c.userID)
	if err != nil {
		return nil, err
	}
	var all []fav
	for rows.Next() {
		var f fav
		if err := rows.Scan(&f.volumeID, &f.linkID, &f.created, &f.state); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	rights := readRights{}
	for _, f := range all {
		if f.state.Valid && f.state.Int64 == stateTrashed {
			continue // kept: restoring the item brings the star back
		}
		ok := f.state.Valid && f.state.Int64 == stateActive
		if ok {
			// Inside a trashed folder: hidden like a trashed item, and kept
			// for when the folder is restored.
			trashed, err := inTrash(c.db(), f.volumeID, f.linkID)
			if err != nil {
				return nil, err
			}
			if trashed {
				continue
			}
		}
		if ok {
			if ok, err = s.canRead(rights, c.db(), c.userID, f.volumeID, f.linkID); err != nil {
				return nil, err
			}
		}
		if !ok {
			if _, err := own.Exec(`DELETE FROM favorites WHERE user_id=? AND volume_id=? AND link_id=?`, c.userID, f.volumeID, f.linkID); err != nil {
				return nil, err
			}
			continue
		}
		out = append(out, J{"VolumeID": f.volumeID, "LinkID": f.linkID, "Time": f.created})
	}
	return J{"Favorites": out}, nil
}

func (s *Server) addFavorite(c *ctx) (J, error) {
	volumeID, linkID := c.r.PathValue("volumeID"), c.r.PathValue("linkID")
	ok, err := s.canRead(readRights{}, c.db(), c.userID, volumeID, linkID)
	if err != nil {
		return nil, err
	}
	var state int
	if ok {
		if err := c.db().QueryRow(`SELECT state FROM links WHERE volume_id=? AND id=?`, volumeID, linkID).Scan(&state); err != nil {
			return nil, err
		}
	}
	if !ok || state != stateActive {
		return nil, errNotFound
	}
	var n int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM favorites WHERE user_id=?`, c.userID).Scan(&n); err != nil {
		return nil, err
	}
	if n >= favoritesMax {
		var starred int
		if err := c.db().QueryRow(`SELECT COUNT(*) FROM favorites WHERE user_id=? AND volume_id=? AND link_id=?`, c.userID, volumeID, linkID).Scan(&starred); err != nil {
			return nil, err
		}
		if starred == 0 {
			return nil, unprocessable(codeInvalidRequirements, "Too many favorites")
		}
	}
	_, err = c.db().Exec(`INSERT INTO favorites(user_id,volume_id,link_id,created) VALUES(?,?,?,?)
		ON CONFLICT(user_id,volume_id,link_id) DO NOTHING`, c.userID, volumeID, linkID, store.Now())
	return J{}, err
}

// removeFavorite unstars an item. Only the caller's own stars are touched, so
// another person's ids answer as missing ones do.
func (s *Server) removeFavorite(c *ctx) (J, error) {
	res, err := c.db().Exec(`DELETE FROM favorites WHERE user_id=? AND volume_id=? AND link_id=?`,
		c.userID, c.r.PathValue("volumeID"), c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, errNotFound
	}
	return J{}, nil
}

// listRecent lists the files the caller opened lately (as the web app
// reports them, POST /drive/recently-accessed-items) and the files that
// changed lately in their own files, newest first. Time is the later of the
// two. Trashed files, files in a trashed folder, and files the caller can no
// longer read, are left out.
func (s *Server) listRecent(c *ctx) (J, error) {
	type item struct {
		volumeID, linkID string
		time             int64
	}
	var items []item
	seen := map[[2]string]int{}
	add := func(query string, args ...any) error {
		rows, err := c.db().Query(query, args...)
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
	if err := add(`SELECT r.volume_id, r.link_id, r.access_time FROM recently_accessed r
		JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=?2 AND l.type=?3
		WHERE r.user_id=?1 ORDER BY r.access_time DESC, r.link_id LIMIT ?4`, c.userID, stateActive, linkFile, recentMax); err != nil {
		return nil, err
	}
	var volumeID string
	err := c.db().QueryRow(`SELECT id FROM volumes WHERE user_id=? AND state=1 AND locked=0 AND org_id='' AND id NOT IN (SELECT volume_id FROM photo_volumes) ORDER BY created LIMIT 1`, c.userID).Scan(&volumeID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if volumeID != "" {
		if err := add(`SELECT volume_id, id, modified FROM links
			WHERE volume_id=? AND state=? AND type=? ORDER BY modified DESC, id LIMIT ?`, volumeID, stateActive, linkFile, recentMax); err != nil {
			return nil, err
		}
	}
	sortRecent(items, func(it item) (int64, string) { return it.time, it.linkID })
	out := []J{}
	rights := readRights{}
	for _, it := range items {
		if len(out) == recentMax {
			break
		}
		ok, err := s.canRead(rights, c.db(), c.userID, it.volumeID, it.linkID)
		if err == nil && ok {
			// A file in a trashed folder is in the trash too.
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

// inTrash reports whether a link or one of the folders above it is trashed:
// trashing a folder leaves what is inside it as it was, but all of it is
// in the trash with the folder.
func inTrash(q querier, volumeID, linkID string) (bool, error) {
	var n int
	err := q.QueryRow(`WITH RECURSIVE up(id, parent, state, d) AS (
		SELECT id, parent_id, state, 0 FROM links WHERE volume_id=?1 AND id=?2
		UNION ALL SELECT l.id, l.parent_id, l.state, up.d+1 FROM links l JOIN up ON l.id=up.parent
		WHERE l.volume_id=?1 AND up.d<1000)
		SELECT COUNT(*) FROM up WHERE state=?3`, volumeID, linkID, stateTrashed).Scan(&n)
	return n > 0, err
}

// sortRecent orders items newest first, then by id.
func sortRecent[T any](items []T, key func(T) (int64, string)) {
	slices.SortStableFunc(items, func(a, b T) int {
		ta, ia := key(a)
		tb, ib := key(b)
		if ta != tb {
			return cmp.Compare(tb, ta)
		}
		return cmp.Compare(ia, ib)
	})
}
