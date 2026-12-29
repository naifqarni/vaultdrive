package server

import (
	"cmp"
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
	// The caller's own stars are read across organizations, so that a star
	// in a share they have since lost (whose organization their scope no
	// longer reaches) is found and forgotten. What is listed is still only
	// what canRead allows under the request's scope.
	own := s.st.SystemQ("favorites: the caller's own stars, to forget the unreadable ones")
	all, err := store.Favorites(c.Context(), own, c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	rights := readRights{}
	for _, f := range all {
		if f.LinkState.Valid && f.LinkState.Int64 == stateTrashed {
			continue // kept: restoring the item brings the star back
		}
		ok := f.LinkState.Valid && f.LinkState.Int64 == stateActive
		if ok {
			// Inside a trashed folder: hidden like a trashed item, and kept
			// for when the folder is restored.
			trashed, err := store.InTrash(c.Context(), c.db(), f.VolumeID, f.LinkID)
			if err != nil {
				return nil, err
			}
			if trashed {
				continue
			}
		}
		if ok {
			if ok, err = s.canRead(rights, c.db(), c.userID, f.VolumeID, f.LinkID); err != nil {
				return nil, err
			}
		}
		if !ok {
			if err := store.RemoveFavorite(c.Context(), own, c.userID, f.VolumeID, f.LinkID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			continue
		}
		out = append(out, J{"VolumeID": f.VolumeID, "LinkID": f.LinkID, "Time": f.Created})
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
		if state, err = store.LinkStateOf(c.Context(), c.db(), volumeID, linkID); err != nil {
			return nil, err
		}
	}
	if !ok || state != stateActive {
		return nil, errNotFound
	}
	err = store.AddFavorite(c.Context(), c.db(), c.userID, volumeID, linkID, store.Now(), favoritesMax)
	if errors.Is(err, store.ErrLimit) {
		return nil, unprocessable(codeInvalidRequirements, "Too many favorites")
	}
	return J{}, err
}

// removeFavorite unstars an item. Only the caller's own stars are touched, so
// another person's ids answer as missing ones do.
func (s *Server) removeFavorite(c *ctx) (J, error) {
	return J{}, store.RemoveFavorite(c.Context(), c.db(), c.userID, c.r.PathValue("volumeID"), c.r.PathValue("linkID"))
}

// listRecent lists the files the caller opened lately (as the web app
// reports them, POST /drive/recently-accessed-items) and the files that
// changed lately in their own files, newest first. Time is the later of the
// two. Trashed files, files in a trashed folder, and files the caller can no
// longer read, are left out.
func (s *Server) listRecent(c *ctx) (J, error) {
	opened, err := store.RecentlyOpened(c.Context(), c.db(), c.userID, nil, recentMax)
	if err != nil {
		return nil, err
	}
	var changed []store.RecentFile
	volumeID, err := store.MainVolume(c.Context(), c.db(), c.userID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err == nil {
		if changed, err = store.RecentlyChanged(c.Context(), c.db(), volumeID, nil, recentMax); err != nil {
			return nil, err
		}
	}
	items := mergeRecent(opened, changed)
	sortRecent(items, func(it store.RecentFile) (int64, string) { return it.Time, it.LinkID })
	out := []J{}
	rights := readRights{}
	for _, it := range items {
		if len(out) == recentMax {
			break
		}
		ok, err := s.canRead(rights, c.db(), c.userID, it.VolumeID, it.LinkID)
		if err == nil && ok {
			// A file in a trashed folder is in the trash too.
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

// mergeRecent joins lists of recent files, keeping each file once, in the
// order first seen, with the later of its times.
func mergeRecent(lists ...[]store.RecentFile) []store.RecentFile {
	var out []store.RecentFile
	seen := map[[2]string]int{}
	for _, l := range lists {
		for _, f := range l {
			key := [2]string{f.VolumeID, f.LinkID}
			if i, dup := seen[key]; dup {
				out[i].Time = max(out[i].Time, f.Time)
				continue
			}
			seen[key] = len(out)
			out = append(out, f)
		}
	}
	return out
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
