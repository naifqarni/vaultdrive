# Security and compliance pack

The documents government and enterprise buyers ask for, written from the code
of branch `sec/w2-docs` (December 2026: `main` at `954bf14` plus the security
fixes merged on that branch), not from plans. Where the code and
an older document disagree, these pages follow the code.

| Document | What it answers |
|---|---|
| [threat-model.md](threat-model.md) | What the server and the operator can and cannot see, including metadata; adversaries and residual risks |
| [cryptography.md](cryptography.md) | Key hierarchy, algorithms, post-quantum status and its gaps, the server's own secrets |
| [data-flow.md](data-flow.md) | What is stored where, data residency, retention, deletion, backups |
| [control-mapping.md](control-mapping.md) | NCA ECC-2:2024, CCC-2:2024, DCC-1:2022, ISO/IEC 27001:2022 Annex A, SOC 2 CC: met, partial or gap, with code references |
| [vendor-questionnaire.md](vendor-questionnaire.md) | A filled-in CAIQ-style questionnaire, draft |
| [web-headers.md](web-headers.md) | The web apps' Content-Security-Policy and other security headers, and how the tests keep them true |

The protocol-level crypto contract stays in [../crypto.md](../crypto.md) and
the earlier findings in [../security-review.md](../security-review.md).

## Gaps that block a beta sale

Each gap is referenced by its ID from the other pages. Severity is from a
buyer's point of view: **High** means a typical government or enterprise
security review would fail on it. "Covered by" names work already under way
elsewhere, so the list can be read as the beta backlog.

| ID | Gap | Severity | Evidence | Covered by |
|---|---|---|---|---|
| G1 | **Tenant isolation is partly at the data layer.** `tenant_id` exists on `users` and `volumes` only. The database driver refuses any statement on a Drive, Calendar or contacts table that carries no organization scope (`store.ScopedTables`); on Postgres the Drive tables also have row-level security, but Calendar and contacts tables have the scope check only (no RLS). Accounts, keys, sessions, organization, audit and mail tables are outside the guard and rely on per-handler checks. No per-tenant block prefix or bucket. | Medium | `internal/store/scope.go`, `guard.go`, `rls.go`; `docs/architecture.md` §3a; `docs/isolation.md` | Owner's choice to stop at Drive, Calendar and contacts for now |
| G2 | **Key transparency is built but off by default and not yet independently monitored.** Signed key lists, epochs with Merkle proofs and epoch certificates in public CT logs exist (`signed_key_lists.go`, `kt_epochs.go`, `kt_certs.go`); the web apps verify only when a KT domain is configured, and by default only log failures (`VAULTDRIVE_KT_CLIENTS=log`) without warning the user. No independent monitor follows the epochs yet. A web client served by the same server can be served without KT (G3). | Medium | `docs/key-transparency.md` | Next phase: `kt-monitor` |
| G3 | **Web-app code integrity depends on the operator.** The JavaScript that holds the keys is served by the same host that stores the ciphertext. Release images (server and web apps) are signed with cosign and carry SLSA provenance and an SBOM, so a deployer can check the image they run; nothing in the browser checks the page itself, and the web build is not yet byte-for-byte reproducible. | High (inherent to web E2EE; needs a documented mitigation) | `deploy/Caddyfile`, `web/build.sh`, `.github/workflows/release.yml`, `docs/releasing.md` | Nobody yet (browser side) |
| G4 | ~~"Require two-factor" is not enforced.~~ **Closed.** After a grace period (14 days by default, at most 90) a covered member without a second factor gets an enroll-only session, or with `TwoFactorLockout` is locked out; worked out on every request. Remaining limit: members who sign in through the organization's identity provider are not covered (the IdP must require MFA). | Closed | `internal/server/org_2fa_enforce.go` | |
| G5 | ~~**Server-side secrets in clear, in the database, never rotated.**~~ Sealed since this change: TOTP secrets (users' and operators'), IdP client secrets and the server's HMAC keys (`meta`) are encrypted with AES-256-GCM under a key-encryption key outside the database and its backups (`secrets.key` or `VAULTDRIVE_SECRETS_KEY`), with `vaultdrive secrets rotate` ([cryptography.md](cryptography.md), "Server secrets at rest"). Left: the server's own HMAC keys are sealed, not replaced, so an older backup still holds them in clear | Low | `internal/store/secrets.go`, `secrets_at_rest.go` | Done, except changing the HMAC keys |
| G6 | **Audit log: tamper-evident, but still written outside the change's transaction.** Each organization's log is a SHA-256 hash chain whose head the server signs with an Ed25519 key kept outside the database, with an external witness file; `vaultdrive audit verify` and the integrity routes check it; admins export it as CSV or signed-chain JSONL. Remaining: most rows are written after the change, outside its transaction (a crash can lose a row); no SIEM streaming (export is a download); ordinary downloads are not audited (only watermarked ones). | Low | `internal/server/audit.go`, `audit_chain.go`, `audit_sign.go`, `audit_verify.go`, `org_events.go`; `docs/audit-integrity.md` | |
| G7 | **Deleting an organization member leaves their files** in the store until removed by hand. Share management is handed over (owner succession), not the leaver's personal files. | Medium | `org_members.go` (`deleteMember`), `org_share_succession.go`, `docs/share-succession.md` | |
| G8 | **Retention gaps.** No automatic trash purge; revisions kept forever (`MaxRevisionCount: 0`); pre-upgrade database copies never cleaned up. (Sync event logs now keep 90 days, expired sessions are ended, and audit retention can be set per organization, `retention.go`.) | Low | `retention.go`, `extras.go`, `gc.go`, `docs/retention.md` | |
| G9 | ~~**The main web apps have no script-src CSP and no Cross-Origin-Opener-Policy.**~~ Closed: every Caddyfile sends the apps a policy with `script-src 'self' 'wasm-unsafe-eval'` and one inline script by hash (the API's challenge frame) (no `'unsafe-inline'`, no `'unsafe-eval'`), `connect-src 'self'`, `object-src blob:`, `base-uri`, `form-action`, `frame-ancestors`, plus COOP `same-origin`, CORP `same-site`, `nosniff`, a referrer policy and a Permissions-Policy; the browser tests run every spec under it and fail on any violation ([web-headers.md](web-headers.md)). Remaining: no Trusted Types, no violation reports in production. | Low | `web/Caddyfile`, `deploy/Caddyfile`, `deploy/proxy/Caddyfile` (`app_headers`), `e2e/scripts/csp-check.ts` | |
| G10 | **No self-service export of a user's metadata** (sharing, sessions, their audit rows) for data-subject requests. Organization admins can export their audit log, and the operator can export a whole organization (rows and encrypted blocks, `operator_org_offboard.go`). | Low | | Nobody yet |
| G11 | **Cryptography assurance.** The web apps make post-quantum keys for accounts and for share, folder and file keys (profile `standard` by default, `cnsa` optional), but Proton's native apps still make classical (v4) node keys and the `standard` profile accepts them; data made before an account's upgrade stays under classical keys. No FIPS 140-validated module; not checked against the NCA National Cryptographic Standards. | Medium | `docs/crypto.md` §10, `docs/crypto-cnsa.md`, `crypto_profile.go` | |
| G12 | **Operator access: personal accounts, but no roles.** Each operator has a named account with password and TOTP (or a personal API token), and every action goes to a hash-chained, append-only operator log under that name; the old shared token only bootstraps the first account. Remaining: every operator has full rights (no roles or least privilege). | Medium | `internal/server/operator_accounts.go`, `operator_signin.go`, `operator_audit.go` | |
| G13 | HTTP server has no body read or write timeout (`ReadHeaderTimeout` and `IdleTimeout` only); a proxy must provide them. | Low | `cmd/vaultdrive/main.go` | Nobody yet |
| G14 | **Supply chain and testing.** `govulncheck`, Grype source and image scans, npm audit and SHA-pinned actions run on every PR and daily (`security.yml`); Dependabot (`dependabot.yml`); release binaries and server image are built twice and compared, then cosign-signed with SLSA provenance and SBOMs; the web apps image is signed too but not yet reproducible (`release.yml`). Remaining: no third-party penetration test; no SAST beyond `golangci-lint` (staticcheck and others). | Medium | `.github/workflows/security.yml`, `release.yml`, `.github/dependabot.yml`, `docs/releasing.md` | Second security audit (pentest part only) |
| G15 | **Vendor paperwork.** No licence file, no `SECURITY.md` or disclosure policy, no incident response plan, no ISMS policies. | High for procurement | repository root | Nobody yet |
| G16 | Backups are not encrypted by vaultdrive. `vaultdrive backup` covers the database and every block store (disk or S3) and restores across them, and its manifest is signed with the server's secrets key; the audit signing key is kept out of backups on purpose. | Low | `internal/backup`, `docs/backup-restore.md` | |
| G17 | **Some state is memory-only** (SRP challenges, failure counters, Docs and office relay rooms), so high availability across nodes is partial. | Medium | `docs/system-map.md`, `docs/office-relay.md` | Nobody yet |
| G18 | No data classification labels on files or folders. | Low | | Nobody yet |

PR 163 (SSO redirect host, SSO-required bypasses, private-address guard) and
PR 165 (organization suspension via SSO and SCIM, reshare policy, office relay
limits) are merged (in #237) and counted above. Chat and the Nextcloud
migration were taken out of the product in December 2026 (`f6b36b2`), so
nothing in this pack covers them.

### Suggested order for the beta

1. G15: small, and alone fails a review (G9 is closed).
2. G3 and G2: a published web-build hash or a browser extension check; turn
   key transparency on and add the monitor.
3. G7, G8: leavers' data, trash and revisions (G5, secrets at rest, is done).
4. G12 and G1: operator roles; RLS for Calendar and contacts if wanted.
5. G14 and G11: a third-party pentest and a crypto standards review.

## Keeping this pack accurate

- Each page names the commit it was written from. When a gap is closed, update
  its row here and the rows that cite it in the other pages.
- Control numbers in [control-mapping.md](control-mapping.md) are at subdomain
  level and must be checked against the NCA's Arabic text before a buyer sees
  them.
