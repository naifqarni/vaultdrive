# Vendor security questionnaire (draft)

A filled-in questionnaire in the style of a short CAIQ (Cloud Controls Matrix
v4 domains), answered for the vaultdrive software from `main` at `74b21e9`.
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
| A2 | What does it do? | Self-hosted, end-to-end encrypted file storage, sharing, documents and office editing, compatible with Proton Drive's open-source clients. |
| A3 | Deployment models | Self-hosted (Docker Compose, `deploy/`) on the customer's servers or cloud. Hosted by a vendor is possible with the same software. |
| A4 | Company legal entity, address, security contact | *[vendor to complete]* |
| A5 | Certifications (ISO 27001, SOC 2, NCA, CST) | **No** certification held. *[vendor to complete]* |
| A6 | Software licence | **No licence file in the repository** (G15). The web apps built from Proton's source are GPLv3; Proton libraries used by the server are MIT (`NOTICE`). *[vendor to complete]* |

## B. Application and interface security (AIS)

| # | Question | Answer |
|---|---|---|
| B1 | Is there a secure development process? | **Partial.** Every change goes through a pull request; CI runs `go vet`, `golangci-lint`, race detector, contract and behaviour tests, fuzz seeds and a coverage floor (`docs/quality.md`). Nightly longer fuzzing and race runs. |
| B2 | Static and dependency analysis? | **Partial.** Lint only. No SAST tool, no `govulncheck`, no dependency or container scanning, no SBOM (G14). |
| B3 | Third-party penetration test? | **No.** Two internal reviews (`docs/security-review.md`, and a second in progress). (G14) |
| B4 | OWASP Top 10 protections? | **Yes**, for the API: parameterized SQL everywhere; anti-CSRF header requirement and SameSite cookies; no CORS; per-field size limits; rate limits; SSRF guard on the Nextcloud relay. **Partial** for the web app: HSTS, `nosniff` and `frame-ancestors` (the apps' own hosts only) on every app host, but no script-src policy (G9). |
| B5 | Are APIs authenticated? | **Yes.** Session tokens for users, HMAC-signed URLs for block transfer, SRP sessions for public links, bearer tokens for SCIM, a separate token for the operator panel. |

## C. Business continuity and resilience (BCR)

| # | Question | Answer |
|---|---|---|
| C1 | Backups supported? | **Yes.** `vaultdrive backup` (SQLite and local blocks, online, incremental for blocks); `pg_dump` and bucket replication for Postgres and S3; an automatic database copy before each schema upgrade. |
| C2 | Are backups encrypted? | **Partial.** File content in backups is ciphertext. The database copy is not encrypted by vaultdrive (G16). |
| C3 | Restore tested? | *Being added (separate work item).* |
| C4 | High availability? | **Partial.** Postgres and S3 allow stateless API nodes for most routes; Docs and office co-editing relays and some counters are in memory, so those features need one node (G17). |
| C5 | RPO / RTO | Depends on the deployer's backup schedule. *[vendor to complete for hosted]* |

## D. Change control and configuration (CCC)

| # | Question | Answer |
|---|---|---|
| D1 | Are upgrades controlled? | **Yes.** Database schema migrations run once in a transaction, with a backup copy on SQLite, and a newer schema is never opened by an older binary (`docs/storage.md`). |
| D2 | Configuration documented? | **Yes.** Every setting is a flag, environment variable or config-file key (`docs/self-hosting.md`). |
| D3 | Signed releases? | **No.** Container images are built from the Dockerfile; no signing or provenance yet (G14). |

## E. Data security and privacy (DSP)

| # | Question | Answer |
|---|---|---|
| E1 | Is customer data encrypted at rest? | **Yes for content.** File contents, names, thumbnails, attributes and keys are encrypted on the user's device before upload; the server stores ciphertext only. Metadata (sizes, MIME types, timestamps, folder structure, sharing graph, email addresses) is stored in clear; see [threat-model.md §3](threat-model.md#3-what-the-server-and-operator-can-see). Disk or database encryption for the rest is the deployer's. |
| E2 | Encrypted in transit? | **Yes.** TLS (Caddy) plus end-to-end encryption of content. |
| E3 | Can the vendor or operator read customer files? | **No.** Neither holds a key that decrypts content. Limits: an operator who serves modified web-app JavaScript, or substitutes public keys during sharing, could capture data going forward (threat model O1, O2; G2, G3). |
| E4 | Where is data stored? | Wherever the deployer puts the database and block storage; nothing is sent to the vendor or to Proton. The only default outbound flows are email (deployer's SMTP) and certificate issuance (ACME). See [data-flow.md §3](data-flow.md#3-data-residency). |
| E5 | Can data be kept in Saudi Arabia? | **Yes**, with in-Kingdom hosting, database and S3, and an in-Kingdom SMTP relay or mail turned off. |
| E6 | Data retention configurable? | **Partial.** Audit log and activity feed retention (default 365 days). Trash, old revisions and sync event logs are kept indefinitely (G8). |
| E7 | Secure deletion? | **Partial.** Deleted files and accounts are removed from the database and block store; remaining ciphertext without keys is unreadable (crypto-shredding). Files of members deleted by an organization admin stay until removed by hand (G7). Backups are not touched. |
| E8 | Data export / portability? | **Partial.** Users download their files through the apps. No export of metadata or of a whole organization (G10). |
| E9 | Data classification and DLP? | **Partial.** Watermarking with view, download and print reports; organization sharing policy; email-restricted public links. No classification labels (G18). |
| E10 | Is customer data used for analytics or AI? | **No.** No telemetry; Sentry reporting is removed from the web apps at build time. |

## F. Identity and access management (IAM)

| # | Question | Answer |
|---|---|---|
| F1 | Password storage | **Not stored.** SRP-6a: the server keeps a verifier derived through bcrypt; the password never leaves the device. |
| F2 | MFA supported? | **Yes.** TOTP and FIDO2/WebAuthn security keys. |
| F3 | Can MFA be enforced for an organization? | **Partial.** Admins can set "require 2FA" for admins or everyone, and the apps prompt for it, but the server does not refuse sign-ins without it (G4). |
| F4 | SSO? | **Yes**, OpenID Connect (authorization code with PKCE, RS256 tokens) per organization, with a "require SSO" policy. SAML is **not** supported. |
| F5 | Automated provisioning? | **Partial.** SCIM 2.0 users (create, deactivate, delete). No SCIM groups. |
| F6 | Session management | Access tokens 24 h; refresh rotation with reuse detection; 90-day idle and 180-day absolute limits (configurable); users list and revoke sessions; password change ends other sessions; admins can end a member's sessions. |
| F7 | Brute-force protection | **Yes.** Per-account, per-address and global failure counters; per-address token bucket on unauthenticated routes; fake answers for unknown accounts. |
| F8 | Role-based access | **Yes** for users (share roles; organization admin and member roles, `org_roles.go`). **No** for the operator: a single shared admin token without MFA (G12). |
| F9 | Privileged access to customer data | Organization admins can access members whose keys the organization manages ("managed" members); they cannot access private members. Each use is audited (`member.admin_sign_in`). The operator has no access to content. |
| F10 | Password policy | Enforced by the client apps; the server cannot see passwords to check them. With SSO, the IdP's policy applies. |

## G. Logging and monitoring (LOG)

| # | Question | Answer |
|---|---|---|
| G1q | Security events logged? | **Yes.** Sign-in (successful and failed), 2FA, session, password, key and recovery changes, member and role changes, organization policy, sharing and public links, permanent deletion, watermarked views, operator actions. Each row: organization, time, user, session, action, target IDs, client IP, request ID. |
| G2q | Can customers see their logs? | **Yes.** Organization admins read their organization's audit log in the Account app; users see their own security events. |
| G3q | Log integrity | **No.** Ordinary database rows; no hash chain or write-once storage (G6). |
| G4q | SIEM integration | **Partial.** JSON logs on stdout and an optional access log can be shipped by the deployer; audit rows are not streamed or exportable (G6). |
| G5q | Monitoring and alerting | **Yes.** Prometheus metrics, Grafana dashboards and Alertmanager rules in `deploy/monitoring` (service down, errors, password guessing, disk, certificate expiry). |

## H. Cryptography and key management (CEK)

| # | Question | Answer |
|---|---|---|
| H1 | Algorithms | AES-256 (GCM for new files), X25519 and Ed25519, SHA-256, HMAC-SHA256, bcrypt, SRP-6a over a 2048-bit group; optional ML-KEM-768 and ML-DSA-65 for account keys. See [cryptography.md](cryptography.md). |
| H2 | Who holds the keys? | The users' devices. Private keys are stored on the server only locked with passphrases the server never sees. |
| H3 | Customer-managed keys / BYOK / HSM | Keys are customer-held by design (stronger than BYOK). Server-side secrets (token HMAC keys, TOTP secrets, IdP client secrets) are in the database, without KMS or HSM support (G5). |
| H4 | Post-quantum | **Partial.** Account keys can be post-quantum (off by default on `main`); folder and file keys are classical (G11). |
| H5 | FIPS 140 validated? | **No** (G11). |

## I. Infrastructure and virtualization (IVS)

| # | Question | Answer |
|---|---|---|
| I1 | Container hardening | Distroless static image, non-root user (65532), health check, no shell. |
| I2 | Network exposure | One public port behind the TLS proxy; operator panel and metrics on separate listeners bound to localhost in the provided Compose files. |
| I3 | Multi-tenant isolation | **Partial.** Each organization's content is encrypted under its own users' keys. Access checks are per route; there is no row-level security or per-tenant storage prefix yet (G1). Single-organization deployments avoid the question. |

## J. Security incident management (SEF)

| # | Question | Answer |
|---|---|---|
| J1 | Incident response plan | **No** (G15). *[vendor to complete]* |
| J2 | Breach notification commitment | *[vendor to complete]* |
| J3 | Vulnerability disclosure policy | **No** `SECURITY.md` (G15). |

## K. Supply chain (STA)

| # | Question | Answer |
|---|---|---|
| K1 | Third-party components | Go modules in `go.mod` (notably ProtonMail go-srp, gopenpgp, go-crypto); Proton's web apps built from pinned source (`web/`); ONLYOFFICE editors run in the browser (`web/office`); optional Matrix Synapse and Element (`deploy/chat`); Caddy. |
| K2 | Sub-processors | None in the software. The deployer chooses SMTP, S3 and IdP providers. |
| K3 | SBOM available? | **No** (G14). |
