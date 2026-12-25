-- sso_logins.browser_hash: the hash of a random value kept in a cookie of
-- the browser that started the sign-in (idp_oidc_signin.go, ssoBrowserCookie).
-- The provider's answer and the response token are taken only from that
-- browser, so that nobody can sign someone else's browser in to their own
-- account by sending them a link (OpenID Connect Core 15.5.2, RFC 9700
-- 4.7). Empty for a sign-in started before it existed, which then fails.
ALTER TABLE sso_logins ADD COLUMN browser_hash TEXT NOT NULL DEFAULT '';
