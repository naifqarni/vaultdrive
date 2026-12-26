-- Someone other than the member (an organization administrator or the
-- server operator) removed the member's second factors because they lost
-- them (internal/server/twofactor_reset.go). Where the organization
-- requires two-factor sign-in of them, their sessions are then enroll-only
-- at once, with no grace period, and never locked out, until they set up a
-- new factor. Unix seconds; 0 means never.
ALTER TABLE org_members ADD COLUMN two_factor_reset INTEGER NOT NULL DEFAULT 0;
