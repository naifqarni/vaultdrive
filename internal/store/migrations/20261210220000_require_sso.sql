-- "Require single sign-on" as an organization's policy.
--
-- sso_providers.required: everyone in the organization with an address on
-- the provider's domain signs in through the provider, including accounts
-- that had a password before. The organization's owner keeps theirs, so a
-- broken provider cannot lock the organization out of its own settings.
--
-- users.sso_converted: this account had a password and was moved to the
-- provider by that policy. The web client shows a welcome that explains it
-- on the next sign-in, until one of the account's devices is active. The
-- old password goes on opening the account's keys, as its backup password.
ALTER TABLE sso_providers ADD COLUMN required INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN sso_converted INTEGER NOT NULL DEFAULT 0;
