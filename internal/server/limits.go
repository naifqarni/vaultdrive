package server

import "net/http"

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
// deeper than the depth limit.
func (s *Server) checkFolderLimits(q querier, volumeID, parentID, exceptID string, height int) error {
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM links WHERE volume_id=? AND parent_id=? AND state IN (0,1) AND id<>?`,
		volumeID, parentID, exceptID).Scan(&n); err != nil {
		return err
	}
	if n >= s.maxChildren() {
		return errf(http.StatusUnprocessableEntity, codeTooManyChildren, "The folder has too many items")
	}
	var parentDepth int
	if err := q.QueryRow(`WITH RECURSIVE up(id, d) AS (SELECT ?2, 0 UNION ALL
		SELECT l.parent_id, up.d+1 FROM links l JOIN up ON l.id=up.id WHERE l.volume_id=?1 AND l.parent_id IS NOT NULL)
		SELECT MAX(d) FROM up`, volumeID, parentID).Scan(&parentDepth); err != nil {
		return err
	}
	if parentDepth+1+height > s.maxDepth() {
		return errf(http.StatusUnprocessableEntity, codeNestingTooDeep, "Folders are nested too deep")
	}
	return nil
}

// subtreeHeight returns how many levels of links sit below id.
func subtreeHeight(q querier, volumeID, id string) (int, error) {
	var h int
	err := q.QueryRow(`WITH RECURSIVE t(id, d) AS (SELECT ?2, 0 UNION ALL
		SELECT l.id, t.d+1 FROM links l JOIN t ON l.parent_id=t.id WHERE l.volume_id=?1 AND l.state IN (0,1))
		SELECT MAX(d) FROM t`, volumeID, id).Scan(&h)
	return h, err
}
