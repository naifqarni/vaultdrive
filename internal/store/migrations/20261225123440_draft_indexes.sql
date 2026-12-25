-- Drafts for the collector (internal/server/gc.go). Every ten minutes it
-- deletes the draft revisions and draft links that saw no upload for the
-- draft TTL; without these it read every revision and every link to find
-- them, inside a write transaction. Drafts are few, so the indexes are small.
CREATE INDEX IF NOT EXISTS revisions_draft ON revisions(created) WHERE state=0;
CREATE INDEX IF NOT EXISTS links_draft ON links(created) WHERE state=0;
