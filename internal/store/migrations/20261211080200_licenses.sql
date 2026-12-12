-- Signed licenses (internal/license, internal/server/license.go).
--
-- scope is what a license covers: '' for the whole server (an on-premises
-- customer), or an organization's ID (an organization on a hosted server).
-- token is the license as signed; the server verifies it again whenever it
-- reads it, so a row edited by hand is ignored rather than believed.
CREATE TABLE IF NOT EXISTS licenses(
  scope TEXT PRIMARY KEY,
  token TEXT NOT NULL,
  installed INTEGER NOT NULL
);
