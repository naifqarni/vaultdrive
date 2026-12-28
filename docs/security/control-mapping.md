# Control mapping

How vaultdrive, as software deployed by a customer, meets the controls that
government and enterprise buyers check: the Saudi NCA Essential Cybersecurity
Controls (ECC-2:2024), Cloud Cybersecurity Controls (CCC-2:2024) and Data
Cybersecurity Controls (DCC-1:2022), ISO/IEC 27001:2022 Annex A, and the SOC 2
Common Criteria (2017 Trust Services Criteria, 2022 points of focus).

Written from branch `sec/w2-docs` (`main` at `954bf14` plus the security
fixes merged on that branch). Gap IDs (G1, G2, ...) refer to the list in
[README.md](README.md).

## How to read this

- **Scope is the product.** Each row says whether the vaultdrive software gives
  a deployer what the control needs. Most of these frameworks also ask for
  things only an organization can do (policies, staff screening, a risk
  register, physical security). Those rows are marked **Deployer** when the
  customer running vaultdrive does them, and **Vendor** when they fall on
  whoever sells and supports vaultdrive; both are listed so a buyer sees the
  whole picture.
- **Met**: the code does it, with the reference given. **Partial**: the code
  does part of it, the rest is stated. **Gap**: not there yet.
- **Control numbering.** ECC rows are at subdomain level (2-2, 2-8, ...), which
  is how the NCA groups its controls. CCC-2:2024 numbers its controls on the
  same subdomains with a `P` (cloud service provider) or `T` (cloud service
  tenant) track, such as `2-2-P-1`; the CCC column names the track that
  applies. DCC-1:2022 is mapped by topic. The NCA's site could not be reached
  from the environment this was written in, so control-level numbers must be
  checked against the NCA's Arabic text (the binding version) before this is
  sent to a buyer.
- In a self-hosted deployment the customer is both the CSP and the CST in CCC
  terms. When a vendor hosts vaultdrive for a customer, the vendor is the CSP.

## 1. NCA Essential Cybersecurity Controls (ECC-2:2024)

| ECC subdomain | What it asks (summary) | Status | How vaultdrive meets it, or the gap |
|---|---|---|---|
| 1-1 to 1-10 Governance (strategy, management, policies, roles, risk, projects, compliance, review, HR, awareness) | Organizational governance | Deployer / Vendor | Nothing in the product. Vendor side: no security policy set, no risk register, no `SECURITY.md` or disclosure policy (G15). |
| 1-6 Cybersecurity in IT projects | Secure development, testing before release | Partial | CI on every PR: `go vet`, `golangci-lint`, race detector, contract tests, fuzz corpus, coverage floor (`docs/quality.md`, `.github/workflows/ci.yml`); security regression tests (`internal/server/security_test.go`); internal reviews (`docs/security-review.md`, `docs/threat-model.md`); vulnerability scans on every PR and daily (`security.yml`); signed, reproducible server releases with SBOMs (`release.yml`). Missing: SAST beyond lint, third-party pentest (G14). |
| 2-1 Asset management | Inventory of assets | Partial | Data inventory in [data-flow.md](data-flow.md); API inventory in `docs/inventory`. Asset register of the deployment is the deployer's. |
| 2-2 Identity and access management | Unique IDs, MFA, least privilege, periodic review of access | Partial | Unique accounts; SRP passwords; TOTP and FIDO2 (`account_2fa.go`, `account_2fa_fido2.go`); OIDC single sign-on and SCIM de-provisioning (`idp_oidc_signin.go`, `idp_scim.go`); organization roles (`org_roles.go`); session revocation; organization "require 2FA" enforced after a grace period (`org_2fa_enforce.go`; not for members signing in through the IdP); administrator roles (Owner, User Admin, Security Admin and others, `docs/org-roles.md`); members report with roles, sessions and second factors for access reviews (`org_reports.go`); operators have personal accounts with password and TOTP. Gaps: no roles for operators (G12). |
| 2-3 Information system and processing facilities protection | Hardening, malware protection | Partial | Distroless, non-root container image (`Dockerfile`); field size and link-count limits (`limit_fields.go`); server stores only ciphertext so malware scanning of content is impossible by design. Host hardening is the deployer's. |
| 2-4 Email protection | | N/A | vaultdrive sends mail through the deployer's SMTP; it is not a mail system. |
| 2-5 Network security management | Segmentation, secure protocols | Partial | Admin panel and metrics on separate private listeners (`-admin-addr`, `-metrics-addr`; `deploy/compose.admin.yaml` publishes it on 127.0.0.1 only and, inside Docker, on a network of its own that no other container joins); TLS by Caddy; outbound fetches (calendar feeds, identity providers) refuse private addresses (`outbound.go`); HSTS, `nosniff`, COOP, CORP, `frame-ancestors` and a script Content-Security-Policy on the apps ([web-headers.md](web-headers.md)). |
| 2-6 Mobile device security | | Deployer | Uses Proton's mobile apps; device management is the deployer's. |
| 2-7 Data and information protection | Classification, protection by class | Partial | All content and names end-to-end encrypted ([cryptography.md](cryptography.md)); sharing policy per organization (`org_links.go`); watermarking (`watermark.go`); email-restricted public links (`public_email.go`). No classification labels (G18). |
| 2-8 Cryptography | Approved algorithms, key management | Partial | AES-256, X25519/Ed25519, optional ML-KEM-768/ML-DSA-65, SHA-256, SRP-6a; keys generated and held by clients. Gaps: node keys classical and PQ off by default (G11); server secrets sealed in the database with a key kept outside it, rotatable (G5, done); no FIPS-validated module (G11). Check against the NCA National Cryptographic Standards (NCS) before a government sale. |
| 2-9 Backup and recovery management | Backups, restore tests | Partial | `vaultdrive backup` for the database and every block store, with a signed manifest (`internal/backup`); `pg_dump` and bucket replication as further copies (`docs/storage.md`). Backups not encrypted by vaultdrive; restore tests tracked elsewhere (G16). |
| 2-10 Vulnerabilities management | Scanning, patching | Met (product side) | `govulncheck`, Grype source and image scans and npm audit on every PR, on `main` and daily, failing on fixable high or critical findings (`security.yml`); Dependabot updates (`.github/dependabot.yml`). Upgrades are an image swap with automatic migrations; applying them is the deployer's. |
| 2-11 Penetration testing | Periodic tests | Gap | Internal reviews only. No third-party penetration test yet (G14). |
| 2-12 Event logs and monitoring | Log security events, protect and retain logs, monitor | Partial | Audit log of over 80 kinds of security action with actor, session, IP, request ID (`audit.go`); readable by org admins (`org_events.go`) and the operator (`operator_panel.go`); 365-day retention (`audit_retention.go`); JSON logs and Prometheus metrics with alerts (`deploy/monitoring`). Failed sign-ins and second factors are recorded too (`core.go`, `auditFailure`). Per-organization signed hash chain (`docs/audit-integrity.md`), CSV and JSONL export (`org_events.go`), per-organization retention and legal holds; operator actions in a separate append-only log. Gaps: most rows written after, not inside, the change's transaction; no SIEM streaming; ordinary downloads not audited (G6). |
| 2-13 Incident and threat management | Detection, response | Partial | Alert rules (`deploy/monitoring/prometheus/alerts.yml`), session revocation, account and organization suspension. No incident response runbook (G15). |
| 2-14 Physical security | | Deployer | |
| 2-15 Web application security | Secure web apps, OWASP | Partial | Parameterized SQL throughout; CSRF defences (`x-pm-uid` header, admin header, SameSite cookies); no CORS; rate limits (`limit_client.go`); office editor on its own origin (`office.<domain>`, in every Caddyfile; never served on Drive's origin unless an operator sets `VAULTDRIVE_OFFICE_SAME_ORIGIN=on` for a host with no office host) with a strict CSP; HSTS, `nosniff`, COOP, CORP, `frame-ancestors` and a Content-Security-Policy allowing only the apps' own scripts on the apps (`app_headers`, [web-headers.md](web-headers.md)), enforced in every browser test. Gap: web app code integrity relies on the operator (G3). |
| 3-1 Resilience / business continuity | Continuity of critical systems | Partial | Postgres and S3 backends allow redundant storage; health checks and readiness. Several pieces of state are memory-only, so only one node can serve some features (G17). |
| 4-1 Third-party cybersecurity | Supplier risk | Vendor | No external services needed at runtime besides the deployer's SMTP, IdP and S3. Upstream components: Proton client code (GPLv3 web apps, MIT libraries), ONLYOFFICE editors, Matrix (optional). |
| 4-2 Cloud computing and hosting | Hosting in the Kingdom, cloud provider security | Met (by deployment choice) | Self-hosted; every data store is chosen by the deployer ([data-flow.md §3](data-flow.md#3-data-residency)). |

## 2. NCA Cloud Cybersecurity Controls (CCC-2:2024)

CCC adds cloud-specific controls on top of ECC. Rows below are the ones the
product itself affects.

| CCC topic (subdomain) | Track | Status | Notes |
|---|---|---|---|
| Tenant separation (data, processing, network) | P | Partial | Per-handler access checks pinned by contract tests and a cross-organization route sweep (`isolation_sweep_test.go`); cross-organization lookups answer as "no account" (`org_links.go`, `org_guests.go`); a driver-level scope guard on the Drive, Calendar and contacts tables, with Postgres row-level security on the Drive tables (`internal/store/scope.go`, `rls.go`); all content is ciphertext under tenant-held keys. Missing: tenant ID on every table, the guard and RLS for the remaining tables, RLS for Calendar and contacts, per-tenant block prefixes or buckets (G1; `docs/architecture.md §3a`). |
| Identity and access management for cloud services; privileged access of CSP staff | P | Partial | Strong user authentication as in ECC 2-2. CSP staff (operator) access: personal accounts with password and TOTP, each action in a hash-chained, append-only operator log under the operator's name; no roles (G12). Operator cannot read content (threat model §3). |
| Customer control of its own users (SSO, provisioning, MFA) | T | Partial | OIDC SSO, SCIM users (no groups), require-SSO policy, require-2FA enforced (`org_2fa_enforce.go`; IdP sign-ins rely on the IdP's MFA). |
| Cryptography and key management; customer-held keys | P / T | Met for content | Keys are created and held by the customer's users; the CSP never holds them. Server-side secrets are sealed with a key outside the database (G5). |
| Data location in the Kingdom | P | Met (by deployment choice) | See [data-flow.md §3](data-flow.md#3-data-residency). Outbound mail and ACME are the two default outbound flows. |
| Data deletion and return at end of service; secure disposal | P | Partial | Account and organization deletion remove rows and blocks (`userdelete.go`, `gc.go`); crypto-shredding argument holds. Operator export of a whole organization (rows and encrypted blocks) and scheduled deletion with a grace period (`operator_org_offboard.go`). Gaps: deleted members' files stay until removed by hand (G7); no automatic purge of trash and old revisions (G8). |
| Event logs available to the tenant | P / T | Partial | Organization admins read, verify and export (CSV, JSONL) their organization's audit log (`org_events.go`, `audit_verify.go`). No streaming (G6). |
| Backup of customer data | P | Partial | As ECC 2-9 (G16). |
| Vulnerability management and penetration testing of the cloud service | P | Partial | Scanning as ECC 2-10; no third-party penetration test (ECC 2-11, G14). |
| Availability and capacity | P | Partial | Metrics, alerts, load tests (`tools/loadtest`, `docs/performance.md`); per-tenant rate limits (`limit_client.go`). Single-node relays (G17). |

## 3. NCA Data Cybersecurity Controls (DCC-1:2022)

| DCC topic | Status | Notes |
|---|---|---|
| Data classification and labelling | Gap | No labels on files or folders; the server cannot read content to classify it (G18). |
| Protection of data at rest | Met for content, Partial overall | Content, names and keys are client-encrypted. Metadata in clear; TOTP secrets, IdP secrets and the server's keys sealed with a key outside the database and its backups (G5); disk encryption is the deployer's. |
| Protection of data in transit | Met | TLS to the server; content is also encrypted end to end. |
| Cryptography for data | Partial | As ECC 2-8 (G11). |
| Data sharing and transfer | Met | Share permissions (viewer, editor, admin), expiring and password-protected public links (≤ 90 days), email-restricted links, organization sharing policy, guests with forced view-only (`org_guests.go`). |
| Data leakage prevention | Partial | Watermarks with view, download and print reports (`watermark.go`, `docs/watermark.md`); sharing policy. No content-aware DLP is possible on ciphertext by design. |
| Printing and copying | Partial | Watermarked printing is reported; the server cannot stop a client from printing. |
| Data disposal | Partial | As CCC deletion row (G7, G8). |
| Data in test environments | Deployer | No production data is needed to test; test runs use throwaway accounts (`vaultdrive user prune`). |
| Monitoring of data access | Partial | Audit log of sharing, public links, permanent deletion and watermarked views and downloads; sharing report of everything reaching outside the organization (`org_reports.go`); no audit of ordinary downloads (only watermarked ones) (G6). |

## 4. ISO/IEC 27001:2022 Annex A

Only the controls the product touches are listed. Organizational (5.1–5.14,
5.19–5.22, 5.24–5.27, 5.31–5.37), people (6.x) and physical (7.x) controls are
Deployer or Vendor; vendor-side they are all Gap today (G15).

| Control | Status | Evidence / gap |
|---|---|---|
| 5.12 Classification, 5.13 Labelling | Gap | G18 |
| 5.14 Information transfer | Met | Sharing model, public link controls |
| 5.15 Access control | Met | Per-route permission checks, share roles, org roles |
| 5.16 Identity management | Partial | Accounts, SSO, SCIM users; no SCIM groups |
| 5.17 Authentication information | Met | SRP: no password ever reaches the server; tokens stored hashed |
| 5.18 Access rights | Partial | Admins change roles and remove members; members and sharing reports support a review (`org_reports.go`); no scheduled review workflow |
| 5.23 Information security for use of cloud services | Partial | This pack; residency by deployment |
| 5.28 Collection of evidence | Partial | Audit log with request IDs, signed hash chain, verifiable export; legal holds (`docs/org-holds.md`); rows can be lost in a crash (G6) |
| 5.33 Protection of records | Partial | Retention per organization; edits detectable through the signed chain, not prevented (G6) |
| 5.34 Privacy and protection of PII | Partial | Content E2EE; metadata in [data-flow.md](data-flow.md); no metadata export (G10) |
| 8.2 Privileged access rights | Partial | Org admin roles, actions audited; personal operator accounts with TOTP but no operator roles (G12) |
| 8.3 Information access restriction | Met | As 5.15 |
| 8.4 Access to source code | Vendor | GitHub repository access |
| 8.5 Secure authentication | Met | SRP, TOTP, FIDO2, lockout counters, organization 2FA requirement enforced (IdP sign-ins rely on the IdP) |
| 8.6 Capacity management | Partial | Quotas, org storage pools, link limits, metrics |
| 8.7 Protection against malware | N/A for content | Ciphertext only; host-level is the deployer's |
| 8.8 Management of technical vulnerabilities | Partial | Scanning and Dependabot (`security.yml`); no external pentest (G14) |
| 8.9 Configuration management | Partial | All settings via flags, env or a config file (`docs/self-hosting.md`); Compose files; no hardening baseline document |
| 8.10 Information deletion | Partial | G7, G8 |
| 8.12 Data leakage prevention | Partial | Watermarks, sharing policy |
| 8.13 Information backup | Partial | G16 |
| 8.14 Redundancy | Partial | Postgres and S3 support; G17 |
| 8.15 Logging | Partial | Signed audit log, operator log, JSON logs; G6 |
| 8.16 Monitoring activities | Partial | Prometheus, Grafana, Alertmanager in `deploy/monitoring` |
| 8.17 Clock synchronization | Deployer | Uses host time |
| 8.20 Networks security, 8.21 Security of network services | Partial | Private admin and metrics listeners; web apps' security headers ([web-headers.md](web-headers.md)) |
| 8.22 Segregation of networks | Deployer | |
| 8.24 Use of cryptography | Partial | [cryptography.md](cryptography.md); G5, G11 |
| 8.25 Secure development life cycle | Partial | CI gates, vulnerability scans, signed releases; G14 |
| 8.26 Application security requirements | Partial | Contract tests derived from client source |
| 8.28 Secure coding | Partial | Lint, race detector, fuzzing, placeholders in SQL |
| 8.29 Security testing in development and acceptance | Partial | Security regression tests, headless browser e2e; no external pentest (G14) |
| 8.31 Separation of environments | Deployer | |
| 8.32 Change management | Partial | PRs with CI; schema migrations with backups and downgrade refusal (`docs/storage.md`) |
| 8.33 Test information | Met | Throwaway accounts, generated vectors |

## 5. SOC 2 Common Criteria

SOC 2 is an attestation of an organization's controls over a service. It
applies when vaultdrive is offered as a hosted service; a self-hosting
customer reports these controls themselves. Rows CC1–CC5 and CC9 are almost
entirely organizational.

| Criterion | Status | Evidence / gap |
|---|---|---|
| CC1 Control environment | Vendor gap | G15 |
| CC2 Communication and information | Partial | This pack, `docs/`; no customer-facing security page or status page |
| CC3 Risk assessment | Partial | [threat-model.md](threat-model.md); no risk register (G15) |
| CC4 Monitoring of controls | Gap | No control testing program |
| CC5 Control activities | Vendor gap | G15 |
| CC6.1 Logical access security, encryption | Met for content | E2EE, SRP, hashed tokens |
| CC6.2 User registration and de-registration | Partial | Sign-up modes, invitations, SCIM deactivate; G7 |
| CC6.3 Role-based access, least privilege | Partial | Org admin roles; operators are named but each has full rights (G12) |
| CC6.6 Protection against outside threats | Partial | Rate limits, TLS; web apps' Content-Security-Policy ([web-headers.md](web-headers.md)) |
| CC6.7 Restrict data transmission and movement | Met | TLS, E2EE, sharing policy |
| CC6.8 Prevent unauthorized software | Partial | Distroless image; signed images with provenance (`release.yml`); web app integrity in the browser G3 |
| CC7.1 Detect configuration changes and vulnerabilities | Partial | Vulnerability scans (`security.yml`); no detection of configuration drift |
| CC7.2 Monitor for anomalies | Partial | Alert rules for password guessing, sign-out spikes, errors and certificate expiry (`deploy/monitoring/prometheus/alerts.yml`); no alerting on audit events such as admin sign-in as a member |
| CC7.3–7.5 Incident evaluation, response, recovery | Gap | G15 |
| CC8.1 Change management | Partial | PR review and CI gates |
| CC9.1 Business disruption risk | Partial | Backups (G16), single-node state (G17) |
| CC9.2 Vendor and partner risk | Vendor | Upstream components listed in ECC 4-1 row |
| A1 Availability | Partial | Health checks, metrics, load tests; G17 |
| C1 Confidentiality | Met for content | E2EE; disposal G7, G8 |
| P Privacy | Partial | G10 |
