-- revisions.public_uid: the public-link session that started a draft
-- revision (a new version uploaded through an editable link), empty for a
-- signed-in user's. A visitor may delete a draft revision only if their own
-- link session started it, or the file itself (public_created), as
-- delete_multiple allows only their own drafts (files.go, deleteRevision).
ALTER TABLE revisions ADD COLUMN public_uid TEXT NOT NULL DEFAULT '';
