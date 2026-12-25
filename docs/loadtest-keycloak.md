# Keycloak with many realms

Our single sign-on gives each customer organization its own realm in one Keycloak
(docs/admin.md, "Our single sign-on"). This is how that holds up as the number of
realms grows, measured with `tools/kcrealms`.

## How it was measured

- Keycloak 26.0.7 (the version in docs/history/backup-drill-2026-12-11-ranlab.md), Postgres 16, local cache, 2 GB
  heap, on one 4-vCPU, 16 GB machine shared with the load generator.
- Every realm is made the way Drive makes one, plus 20 people, an admin group with 2 of them,
  and a team group with 3 subgroups.
- After each step of 100 realms, the tool measures:
  - **Sync**: the calls Drive's per-minute sync makes for every realm (users, admin group,
    team group, subgroups, their members), one realm after another;
  - **Sign-in**: 50 password sign-ins in random realms;
  - **List realms**: `GET /admin/realms`, which the admin console's realm menu loads.

```
go run ./tools/kcrealms -url http://127.0.0.1:8180 -steps 100,200,300,400,500
go run ./tools/kcrealms -sync-only 500 -workers 4
go run ./tools/kcrealms -clean
```

## Results

| Realms | Make one realm (mean) | Sync all realms | Sync one realm (p50 / p95) | Sign-in (p50 / p95) | List realms |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 100 | 2390 ms | 4641 ms | 46 ms / 70 ms | 78 ms / 116 ms | 771 ms |
| 200 | 3814 ms | 14.8 s | 70 ms / 106 ms | 83 ms / 98 ms | 6305 ms |
| 300 | 4841 ms | 30.1 s | 95 ms / 139 ms | 87 ms / 107 ms | 18.6 s |
| 400 | 5777 ms | 51.2 s | 121 ms / 170 ms | 86 ms / 112 ms | 64.6 s |
| 500 | 7037 ms | 74.7 s | 142 ms / 203 ms | 91 ms / 135 ms | 138.8 s |

At 500 realms, syncing them 4 at a time (as Drive now does) took 31.5 s, against 93.5 s one
at a time.

## What it means

- **People signing in are not affected.** Sign-in stays about 90 ms from 100 to 500 realms.
- **The admin token limit, at about 135 realms.** The master service account's token lists
  every realm's management roles, and stops fitting in a request at about 135 realms:
  Keycloak then refuses every admin call with 431. Remove the `roles` client scope from the
  service account's client (docs/admin.md). The token then stays about 1 KB, and the account
  keeps its rights. The run above was made with that change.
- **Each admin call gets slower as realms are added**, from 46 ms to 142 ms per realm's sync.
  A service account of the master realm is checked against every realm. One realm after
  another, a full sync took longer than its one-minute interval past about 450 realms, so
  Drive now syncs 4 realms at a time: 31.5 s at 500.
- **The admin console becomes unusable** well before that. Its realm list took 19 s at 300
  realms and over 2 minutes at 500. This hurts whoever administers Keycloak by hand, not Drive.
- **Making a realm** gets slower (7 s at 500), which only matters when a customer is set up.

**Recommendation:** plan for at most about 300 customer realms on one Keycloak. Beyond that,
run a second Keycloak. Drive's single sign-on is set per organization, but today's realm
management (`VAULTDRIVE_KEYCLOAK_*`) talks to one Keycloak, so a second one needs a small
change there. Keycloak's Organizations feature (many organizations in one realm) would need
a bigger one: Drive maps one realm to one organization.
