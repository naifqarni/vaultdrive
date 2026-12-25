# Security and compliance pack

The documents government and enterprise buyers ask for, written from the code
on `main` at `74b21e9` (December 2026), not from plans. Where the code and
an older document disagree, these pages follow the code.

| Document | What it answers |
|---|---|
| [threat-model.md](threat-model.md) | What the server and the operator can and cannot see, including metadata; adversaries and residual risks |
| [cryptography.md](cryptography.md) | Key hierarchy, algorithms, post-quantum status and its gaps, the server's own secrets |
| [data-flow.md](data-flow.md) | What is stored where, data residency, retention, deletion, backups |
| [control-mapping.md](control-mapping.md) | NCA ECC-2:2024, CCC-2:2024, DCC-1:2022, ISO/IEC 27001:2022 Annex A, SOC 2 CC: met, partial or gap, with code references |
| [vendor-questionnaire.md](vendor-questionnaire.md) | A filled-in CAIQ-style questionnaire, draft |

The protocol-level crypto contract stays in [../crypto.md](../crypto.md) and
the earlier findings in [../security-review.md](../security-review.md).

## Gaps that block a beta sale

Each gap is referenced by its ID from the other pages. Severity is from a
buyer's point of view: **High** means a typical government or enterprise
security review would fail on it. "Covered by" names work already under way
elsewhere, so the list can be read as the beta backlog.

| ID | Gap | Severity | Evidence | Covered by |
|---|---|---|---|---|
| G1 | **Tenant isolation is enforced only per handler.** `tenant_id` exists on `users` and `volumes` only; no data-layer scope, no Postgres row-level security, no per-tenant block prefix or bucket. | High | `docs/architecture.md` §3a; `internal/store/migrations/0008_tenants.sql` | Tenant isolation work |
| G2 | **No key transparency.** The server hands out the public keys users encrypt shares to and can substitute its own. `/kt/v1/*` is refused. | High | `internal/server/account_extras.go`, `docs/inventory/refused.txt` | Nobody yet |
| G3 | **Web-app code integrity depends on the operator.** The JavaScript that holds the keys is served by the same host that stores the ciphertext; no published hashes, pinning or signed builds to check against. | High (inherent to web E2EE; needs a documented mitigation) | `deploy/Caddyfile`, `web/build.sh` | Nobody yet |
| G4 | **"Require two-factor" is not enforced by the server.** It is stored and shown to the apps, which prompt; sign-in without 2FA still succeeds. | High | `internal/server/org_admin.go` (`setRequire2FA`), `org_members.go`, `docs/self-hosting.md` | Enterprise admin controls (check) |
| G5 | **Server-side secrets in clear, in the database, never rotated.** TOTP secrets, IdP client secrets, and the HMAC keys for storage URLs, sessions, relays and the admin cookie (`st.Secret`). No KMS or key-file option. | Medium | `account_2fa.go`, `idp_oidc_signin.go`, `server.go` | Nobody yet |
| G6 | **Audit log is not evidence-grade.** Written after the change outside its transaction (a crash can lose a row), not tamper-evident, no export or SIEM streaming, ordinary downloads not audited (only watermarked ones). | Medium | `internal/server/audit.go` | Log retention work (partly) |
| G7 | **Deleting an organization member leaves their files** in the store until removed by hand; no hand-over of a leaver's files to the organization. | Medium | `org_members.go` (`deleteMember`), `docs/self-hosting.md` | Enterprise admin controls (check) |
| G8 | **Retention gaps.** No automatic trash purge; revisions kept forever; sync event logs never trimmed; expired session rows and pre-upgrade database copies never cleaned up; audit retention is server-wide, not per organization. | Medium | `audit_retention.go`, `extras.go`, `gc.go` | Log retention work (partly) |
| G9 | **The main web apps have no script-src CSP and no Cross-Origin-Opener-Policy.** Every Caddyfile now sends HSTS (one year, the host only), `nosniff`, `strict-origin-when-cross-origin` and `frame-ancestors` limited to the apps' own hosts (`app_headers`); a script policy needs nonces or hashes for Proton's inline scripts. | Low | `web/Caddyfile`, `deploy/Caddyfile`, `deploy/proxy/Caddyfile` (`app_headers`) | Nobody yet |
| G10 | **No export of an organization's or a user's metadata** (audit rows, sharing, sessions) for data-subject requests or exit. | Low | | Nobody yet |
| G11 | **Cryptography assurance.** Folder and file keys are classical (X25519) even for post-quantum accounts; post-quantum is off by default (PR 151 on hold); no FIPS 140-validated module; not checked against the NCA National Cryptographic Standards. | Medium | `docs/crypto.md` §10, PR 151 | PR 151 (on hold) |
| G12 | **Operator access is one shared token** with no MFA, no personal identity (audit rows say `operator.*` but not who), no roles. | High | `internal/server/operator_panel.go` | Org admin console redesign / enterprise admin controls (check) |
| G13 | HTTP server has no body or write timeout; a proxy must provide them. | Low | `cmd/vaultdrive/main.go` | Nobody yet |
| G14 | **Supply chain and testing.** No `govulncheck`, dependency or image scanning, no SBOM, no signed images, no third-party penetration test. | Medium | `.github/workflows/` | Second security audit (pentest part only) |
| G15 | **Vendor paperwork.** No licence file, no `SECURITY.md` or disclosure policy, no incident response plan, no ISMS policies. | High for procurement | repository root | Nobody yet |
| G16 | Backups are not encrypted by vaultdrive; `backup` covers SQLite and local blocks only. | Low | `cmd/vaultdrive/backup.go` | Backups and restore test work |
| G17 | **Some state is memory-only** (SRP challenges, failure counters, Docs and office relay rooms), so high availability across nodes is partial. | Medium | `docs/system-map.md`, `docs/office-relay.md` | Nobody yet |
| G18 | No data classification labels on files or folders. | Low | | Nobody yet |

Security fixes already in review and not counted as done here: PR 163 (SSO
redirect host, SSO-required bypasses, Nextcloud email lookup, private-address
guard) and PR 165 (organization suspension via SSO and SCIM, reshare policy,
office relay limits).

### Suggested order for the beta

1. G4, G12, G9, G15: small, and each one alone fails a review.
2. G1 and G6: the tenant isolation and audit work already planned.
3. G5, G8, G7: secrets at rest, retention, leavers' data.
4. G2 and G3: need a design decision (key transparency or verified contacts;
   a published web-build hash or a browser extension check).
5. G14 and G11: scanning in CI, a pentest, and a crypto standards review.

## Keeping this pack accurate

- Each page names the commit it was written from. When a gap is closed, update
  its row here and the rows that cite it in the other pages.
- Control numbers in [control-mapping.md](control-mapping.md) are at subdomain
  level and must be checked against the NCA's Arabic text before a buyer sees
  them.
