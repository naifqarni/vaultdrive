-- Watermark policies (docs/watermark.md). The server cannot watermark the
-- encrypted bytes it stores, so it only keeps the policy and serves it to
-- the clients, which draw the watermark after decrypting.
--
-- scope is 'org' (scope_id: the organization, which is the tenant ID) or
-- 'share' (scope_id: the share). data is the policy as JSON. A share row with
-- mode 'off' turns an organization's watermark off below that share, unless
-- the organization locked it; 'custom' uses the share's own policy.
CREATE TABLE IF NOT EXISTS watermark_policies(
  scope TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  mode TEXT NOT NULL DEFAULT 'custom',
  data TEXT NOT NULL,
  updated INTEGER NOT NULL,
  updated_by TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(scope, scope_id)
);
