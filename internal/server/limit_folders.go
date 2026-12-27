package server

import (
	"context"
	"net/http"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Folder limits (docs/server-behavior.md 10.3). No client hard-codes the
// values, so they are server policy; Config can lower or raise them.
const (
	codeTooManyChildren = 200300
	codeNestingTooDeep  = 200301
	defaultMaxChildren  = 100000
	defaultMaxDepth     = 100
)

func (s *Server) maxChildren() int {
	if s.cfg.MaxFolderChildren > 0 {
		return s.cfg.MaxFolderChildren
	}
	return defaultMaxChildren
}

func (s *Server) maxDepth() int {
	if s.cfg.MaxFolderDepth > 0 {
		return s.cfg.MaxFolderDepth
	}
	return defaultMaxDepth
}

// checkFolderLimits reports whether a node can be placed in parentID. The node
// itself, when it already exists in that folder, is not counted as a child
// (exceptID), and height is how many levels sit below it (0 for a file or a
// new folder). A link's depth is its number of ancestors; no link may end up
// deeper than the depth limit. The reads run inside the caller's write
// transaction, so a cancelled request rolls the whole write back.
func (s *Server) checkFolderLimits(ctx context.Context, q store.Querier, volumeID, parentID, exceptID string, height int) error {
	n, err := store.FolderChildren(ctx, q, volumeID, parentID, exceptID)
	if err != nil {
		return err
	}
	if n >= s.maxChildren() {
		return errf(http.StatusUnprocessableEntity, codeTooManyChildren, "The folder has too many items")
	}
	parentDepth, err := store.LinkDepth(ctx, q, volumeID, parentID)
	if err != nil {
		return err
	}
	if parentDepth+1+height > s.maxDepth() {
		return errf(http.StatusUnprocessableEntity, codeNestingTooDeep, "Folders are nested too deep")
	}
	return nil
}
