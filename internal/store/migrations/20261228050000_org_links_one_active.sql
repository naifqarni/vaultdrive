-- At most one active link (state 2) between any two organizations:
-- removing a link must cut them off (internal/server/org_links.go
-- removeOrgLink). acceptOrgLink also takes a lock on the pair; this makes
-- the database refuse a second one whichever writer forgets.
CREATE UNIQUE INDEX org_links_one_active ON org_links (LEAST(org_a, org_b), GREATEST(org_a, org_b)) WHERE state = 2;
