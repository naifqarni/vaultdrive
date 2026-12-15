-- sso_providers.org_set: the provider's issuer was set by an administrator
-- of the organization, not by the operator. The server then reaches that
-- provider at public addresses only, so that an organization's
-- administrator cannot point its requests at the server's own network
-- (VAULTDRIVE_OIDC_ALLOW_PRIVATE lifts this). Issuers set before this
-- column existed count as the operator's.
ALTER TABLE sso_providers ADD COLUMN org_set INTEGER NOT NULL DEFAULT 0;
