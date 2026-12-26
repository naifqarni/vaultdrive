# Vendor security questionnaire (draft)

A filled-in questionnaire in the style of a short CAIQ (Cloud Controls Matrix
v4 domains), answered for the vaultdrive software from branch `sec/w2-docs` (`main` at
`954bf14` plus the security fixes merged on that branch).
Answers are **Yes**, **Partial**, **No** or **N/A**, then the facts. Where an
answer depends on who runs the service, it says "self-hosted" (the customer
runs it) or "hosted" (a vendor runs it for the customer).

**Draft.** Items marked *[vendor to complete]* need facts about the company
selling vaultdrive, not the software. Do not send this to a buyer before those
are filled and the gaps in [README.md](README.md) are reviewed.

## A. Company and product

| # | Question | Answer |
|---|---|---|
| A1 | Product name and version | vaultdrive, alpha. Version string set at build (`internal/server.Version`). |
| A2 | What does it do? | Self-hosted, end-to-end encrypted file storage, sharing, documents, office editing and calendar, compatible with Proton's open-source clients. File metadata (sizes, times, folder structure, sharing) is visible to the server; see E1. |
| A3 | Deployment models | Self-hosted (Docker Compose, `deploy/`) on the customer's servers or cloud. Hosted by a vendor is possible with the same software. |
| A4 | Company legal entity, address, security contact | *[vendor to complete]* |
| A5 | Certifications (ISO 27001, SOC 2, NCA, CST) | **No** certification held. *[vendor to complete]* |
| A6 | Software licence | **No licence file in the repository** (G15). The web apps built from Proton's source are GPLv3; Proton libraries used by the server are MIT (`NOTICE`). *[vendor to complete]* |

## B. Application and interface security (AIS)

| # | Question | Answer |
|---|---|---|
| B1 | Is there a secure development process? | **Partial.** Every change goes through a pull request; CI runs `go vet`, `golangci-lint`, race detector, contract and behaviour tests, fuzz seeds and a coverage floor (`docs/quality.md`). Nightly longer fuzzing and race runs. |
| B2 | Static and dependency analysis? | **Partial.** `golangci-lint` (staticcheck and others); `govulncheck`, Grype on the source tree and the server image, and npm audit on the web apps, on every PR and daily (`security.yml`); Dependabot. No dedicated SAST tool (G14). |
| B3 | Third-party penetration test? | **No.** Internal reviews only (`docs/security-review.md`, `docs/threat-model.md`). (G14) |
| B4 | OWASP Top 10 protections? | **Yes**, for the API: parameterized SQL everywhere; anti-CSRF header requirement and SameSite cookies; no CORS; per-field size limits; rate limits; SSRF guard on outbound fetches (calendar feeds, identity providers). **Yes** for the web app: a Content-Security-Policy that runs only the apps' own scripts (`script-src 'self'`, one inline script by hash (the API's challenge frame), no `'unsafe-inline'` or `'unsafe-eval'`) and sends nothing to other hosts, HSTS, `nosniff`, COOP, CORP and `frame-ancestors` (the apps' own hosts only) on every app host ([web-headers.md](web-headers.md)). |
| B5 | Are APIs authenticated? | **Yes.** Session tokens for users, HMAC-signed URLs for block transfer, SRP sessions for public links, bearer tokens for SCIM, personal operator accounts (password and TOTP) or personal API tokens for the operator panel. |

## C. Business continuity and resilience (BCR)

| # | Question | Answer |
|---|---|---|
| C1 | Backups supported? | **Yes.** `vaultdrive backup` (SQLite or Postgres, disk or S3; online, incremental for blocks; restores across backends); an automatic database copy before each schema upgrade on SQLite. |
| C2 | Are backups encrypted? | **Partial.** File content in backups is ciphertext. The database copy is not encrypted by vaultdrive (G16). |
| C3 | Restore tested? | **Yes**, in the test suite and by drills recorded in `docs/backup-drill.md`. *[vendor to complete for hosted]* |
| C4 | High availability? | **Partial.** Postgres and S3 allow stateless API nodes for most routes; Docs and office co-editing relays and some counters are in memory, so those features need one node (G17). |
| C5 | RPO / RTO | Depends on the deployer's backup schedule. *[vendor to complete for hosted]* |

## D. Change control and configuration (CCC)

| # | Question | Answer |
|---|---|---|
| D1 | Are upgrades controlled? | **Yes.** Database schema migrations run once in a transaction, with a backup copy on SQLite, and a newer schema is never opened by an older binary (`docs/storage.md`). |
| D2 | Configuration documented? | **Yes.** Every setting is a flag, environment variable or config-file key (`docs/self-hosting.md`). |
| D3 | Signed releases? | **Yes.** Release binaries and images are signed with cosign (keyless), with SLSA build provenance and SBOMs; server binaries and image are built twice and must match (`release.yml`, `docs/releasing.md`). The web apps image is signed but not yet reproducible. |

## E. Data security and privacy (DSP)

| # | Question | Answer |
|---|---|---|
| E1 | Is customer data encrypted at rest? | **Yes for content.** File contents, names, thumbnails, attributes and keys are encrypted on the user's device before upload; the server stores ciphertext only. Metadata (sizes, MIME types, timestamps, folder structure, sharing graph, email addresses) is stored in clear; see [threat-model.md §3](threat-model.md#3-what-the-server-and-operator-can-see). Disk or database encryption for the rest is the deployer's. |
| E2 | Encrypted in transit? | **Yes.** TLS (Caddy) plus end-to-end encryption of content. |
| E3 | Can the vendor or operator read customer files? | **No**, not from what the server stores: neither holds a key that decrypts content. Limits: an operator who serves modified web-app JavaScript, or substitutes public keys during sharing (key transparency is off by default), could capture data going forward (threat model O1, O2; G2, G3). Organization admins can read managed members' files (F9). |
| E4 | Where is data stored? | Wherever the deployer puts the database and block storage; nothing is sent to the vendor or to Proton. The only default outbound flows are email (deployer's SMTP) and certificate issuance (ACME). See [data-flow.md §3](data-flow.md#3-data-residency). |
| E5 | Can data be kept in Saudi Arabia? | **Yes**, with in-Kingdom hosting, database and S3, and an in-Kingdom SMTP relay or mail turned off. |
| E6 | Data retention configurable? | **Partial.** Audit log (default 365 days, per organization 90 days to 100 years or forever, legal holds), activity feed (365 days), sync event logs (90 days). Trash and old revisions are kept until the user deletes them (G8). |
| E7 | Secure deletion? | **Partial.** Deleted files and accounts are removed from the database and block store; remaining ciphertext without keys is unreadable (crypto-shredding). Files of members deleted by an organization admin stay until removed by hand (G7). Backups are not touched. |
| E8 | Data export / portability? | **Partial.** Users download their files through the apps. The operator can export a whole organization (rows and encrypted blocks); admins export the audit log. No self-service export of a user's metadata (G10). |
| E9 | Data classification and DLP? | **Partial.** Watermarking with view, download and print reports; organization sharing policy; email-restricted public links. No classification labels (G18). |
| E10 | Is customer data used for analytics or AI? | **No.** No telemetry; Sentry reporting is removed from the web apps at build time. |

## F. Identity and access management (IAM)

| # | Question | Answer |
|---|---|---|
| F1 | Password storage | **Not stored.** SRP-6a: the server keeps a verifier derived through bcrypt; the password never leaves the device. |
| F2 | MFA supported? | **Yes.** TOTP and FIDO2/WebAuthn security keys. |
| F3 | Can MFA be enforced for an organization? | **Yes.** Admins set "require 2FA" for admins or everyone; after a grace period (14 days by default) a member without a second factor can only set one up, or is locked out if the organization chooses. Members who sign in through the organization's IdP are covered by the IdP's MFA instead (`org_2fa_enforce.go`). |
| F4 | SSO? | **Yes**, OpenID Connect (authorization code with PKCE, RS256 tokens) per organization, with a "require SSO" policy. SAML is **not** supported. |
| F5 | Automated provisioning? | **Partial.** SCIM 2.0 users (create, deactivate, delete). No SCIM groups. |
| F6 | Session management | Access tokens 24 h; refresh rotation with reuse detection; 90-day idle and 180-day absolute limits (configurable); users list and revoke sessions; password change ends other sessions; admins can end a member's sessions. |
| F7 | Brute-force protection | **Yes.** Per-account, per-address and global failure counters; per-address token bucket on unauthenticated routes; fake answers for unknown accounts. |
| F8 | Role-based access | **Yes** for users (share roles; organization administrator roles such as Owner, User Admin and Security Admin, `org_roles.go`). **No** for operators: each has a personal account with TOTP and a named log, but full rights (G12). |
| F9 | Privileged access to customer data | Organization admins can access members whose keys the organization manages ("managed" members), and an admin who approves an SSO member's new device gets that member's keys; they cannot access private members. Each use is audited (`member.admin_sign_in`, `member.device_admin_reset`) and the member is emailed. The operator has no access to content. |
| F10 | Password policy | Enforced by the client apps; the server cannot see passwords to check them. With SSO, the IdP's policy applies. |

## G. Logging and monitoring (LOG)

| # | Question | Answer |
|---|---|---|
| G1q | Security events logged? | **Yes.** Sign-in (successful and failed), 2FA, session, password, key and recovery changes, member and role changes, organization policy, sharing and public links, permanent deletion, watermarked views, operator actions. Each row: organization, time, user, session, action, target IDs, client IP, request ID. |
| G2q | Can customers see their logs? | **Yes.** Organization admins read their organization's audit log in the Account app; users see their own security events. |
| G3q | Log integrity | **Partial.** Each organization's log is a hash chain whose heads are signed with a key kept outside the database; `vaultdrive audit verify` and the Account app check it (`docs/audit-integrity.md`). Edits are detected, not prevented; most rows are written outside the change's transaction (G6). |
| G4q | SIEM integration | **Partial.** JSON logs on stdout and an optional access log can be shipped by the deployer; admins export the audit log as CSV or JSONL. No streaming (G6). |
| G5q | Monitoring and alerting | **Yes.** Prometheus metrics, Grafana dashboards and Alertmanager rules in `deploy/monitoring` (service down, errors, password guessing, disk, certificate expiry). |

## H. Cryptography and key management (CEK)

| # | Question | Answer |
|---|---|---|
| H1 | Algorithms | AES-256 (GCM for new files), ML-KEM-768 + X25519 and ML-DSA-65 + Ed25519 for keys the web apps make (or ML-KEM-1024 / ML-DSA-87 with P-521 under the `cnsa` profile), X25519 and Ed25519 for older and native-app keys, SHA-256, HMAC-SHA256, bcrypt, SRP-6a over a 2048-bit group. See [cryptography.md](cryptography.md). |
| H2 | Who holds the keys? | The users' devices. Private keys are stored on the server only locked with passphrases the server never sees. |
| H3 | Customer-managed keys / BYOK / HSM | Keys are customer-held by design (stronger than BYOK). Server-side secrets (token HMAC keys, TOTP secrets, IdP client secrets) are in the database, without KMS or HSM support (G5). |
| H4 | Post-quantum | **Partial.** The web apps make post-quantum account, folder and file keys by default; Proton's native apps still make classical folder and file keys, accepted under the default profile; data from before an account's upgrade is not re-encrypted (G11). |
| H5 | FIPS 140 validated? | **No** (G11). |

## I. Infrastructure and virtualization (IVS)

| # | Question | Answer |
|---|---|---|
| I1 | Container hardening | Distroless static image, non-root user (65532), health check, no shell. |
| I2 | Network exposure | One public port behind the TLS proxy; operator panel and metrics on separate listeners bound to localhost in the provided Compose files. |
| I3 | Multi-tenant isolation | **Partial.** Each organization's content is encrypted under its own users' keys. Access checks are per route, backed by a driver-level organization scope on the Drive, Calendar and contacts tables and Postgres row-level security on the Drive tables; other tables and the block store have no such guard (G1). Single-organization deployments avoid the question. |

## J. Security incident management (SEF)

| # | Question | Answer |
|---|---|---|
| J1 | Incident response plan | **No** (G15). *[vendor to complete]* |
| J2 | Breach notification commitment | *[vendor to complete]* |
| J3 | Vulnerability disclosure policy | **No** `SECURITY.md` (G15). |

## K. Supply chain (STA)

| # | Question | Answer |
|---|---|---|
| K1 | Third-party components | Go modules in `go.mod` (notably ProtonMail go-srp, gopenpgp, go-crypto); Proton's web apps built from pinned source (`web/`); ONLYOFFICE editors run in the browser (`web/office`); optional Keycloak for single sign-on (`deploy/keycloak`); Caddy. |
| K2 | Sub-processors | None in the software. The deployer chooses SMTP, S3 and IdP providers. |
| K3 | SBOM available? | **Yes.** SPDX and CycloneDX SBOMs for each release, attested to the images (`release.yml`). |
