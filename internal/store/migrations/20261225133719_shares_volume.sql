-- Shares by volume. Every volume event poll lists the volume's invitations
-- of people without an account (convertibleExternal in
-- internal/server/drive.go), and the folder listings, the share counts and
-- the public-link pages look shares up by volume too: without this index
-- each of them read every share on the server, so a poll cost grew with
-- the number of shares of everyone (docs/performance.md).
CREATE INDEX IF NOT EXISTS shares_volume ON shares(volume_id, link_id);
