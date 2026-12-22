# Code map of the server package

`internal/server` is one Go package. Go puts every file of a package in one
folder, so the folders cannot show the areas; the file names do. Each file
starts with the prefix of its area, and a new file goes under the prefix of
the area it belongs to. How the product's parts relate is in
[system-map.md](system-map.md); this page is only about where the code is.

The areas fall into two groups: what the Proton clients call (the API they
were written against) and what vaultdrive adds on top (organizations and the
operator's tools). Code in the first group should read like the API it
serves. Rules an organization sets belong in the second group, and the first
calls them through a named check rather than writing them inline.
`org_policy.go` lists every such point (sign-in, each signed-in request,
sharing, deleting for good) and the check it calls; a new organization rule
in a Proton handler goes there too.

## The Proton API

| Prefix or files | Area |
|---|---|
| `server`, `scope`, `observe`, `outbound`, `diskspace_*` | The server itself: routing, the request pipeline, the organization scope of a request, logging |
| `core*`, `session_*`, `challenge` | Sign-in, sessions and the events clients poll |
| `account_*`, `auth_devices`, `email_verify`, `userdelete`, `web_bootstrap` | The account: sign-up, password, two-factor, recovery, settings, deletion |
| `keys_pqc`, `signed_key_lists`, `crypto_profile` | Keys and the post-quantum key profile |
| `kt_*` | Key transparency |
| `drive`, `files`, `linkbatch`, `sharing`, `public*`, `photos`, `devices`, `documents`, `bookmarks`, `extras`, `misc`, `legacy`, `compat`, `web_shared`, `realtime_access`, `external`, `invitation_answered`, `notify`, `gc` | Drive: volumes, links, uploads, sharing, public links, Photos |
| `calendar*` | Calendar |
| `docs*`, `office` | The office suite |
| `contact_groups` | Contact groups and teams |
| `mail_*` | Sending email |
| `limit_*` | Limits: per client, per session, failed sign-ins, folders, metadata sizes |

## What vaultdrive adds

| Prefix or files | Area |
|---|---|
| `org_*` | Organizations: members, invitations, roles and permissions, the plan and quotas, shared drives, guests, links between organizations, storage tiers, policies (two-factor, sessions, networks, device approval, sharing), legal holds, reports, the audit log as administrators see it |
| `watermark` | Watermarks, an organization policy (still to move under `org_`) |
| `idp_*` | Identity providers: sign-in through an organization's own OpenID Connect provider (`idp_oidc_*`, `idp_org_settings`), our own realm (`idp_realm*`), and SCIM provisioning (`idp_scim`) |
| `operator_*` | The operator's admin panel: operators and their sign-in, creating and closing organizations, sign-up modes, the mail outbox, monitoring, the operator log |
| `audit*` | The audit log, its hash chain and signatures, verification and retention |
| `activity*` | The activity feed |
| `retention`, `mirror_sync` | Retention runs and the blob mirror |

## Checking an administrator

An organization route admits an administrator with
`requireOrgAdminFor(permission)` (in `org_organizations.go`), which checks the
roles in `org_roles.go`; `requireOrgAdmin` asks for the Owner role. Code that
needs to know whether someone is an administrator without refusing the
request reads `orgMembership.role`. See [org-roles.md](org-roles.md).
