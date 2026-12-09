# Real client flows

10 of 11 flows passed (2026-12-09T22:31:19.852Z).

| Flow | Result | Note |
| --- | --- | --- |
| sign up | skipped | Needs the Account app; not part of the standalone Drive build yet. |
| log in | pass |  |
| create folder | pass |  |
| upload | pass |  |
| download | pass |  |
| rename | pass |  |
| move | pass |  |
| trash | pass |  |
| restore | pass |  |
| share | pass |  |
| open public link | pass |  |

## API calls per flow

Only calls from a flow that passed count as verified with a real client.

### log in (pass)

- `GET /challenge/v4/html` returned 404
- `POST /auth/v4/sessions` returned 200
- `POST /auth/v4/cookies` returned 200
- `GET /feature/v2/frontend` returned 200 (2 times)
- `POST /auth/v4/info` returned 200
- `POST /core/v4/auth` returned 200
- `GET /core/v4/users` returned 200 (2 times)
- `GET /core/v4/keys/salts` returned 200
- `PUT /auth/v4/sessions/local/key` returned 200
- `GET /core/v4/settings` returned 200
- `GET /core/v4/features` returned 200 (4 times)
- `GET /drive/me/settings` returned 200
- `GET /core/v4/events/latest` returned 200
- `GET /core/v4/addresses` returned 200
- `GET /core/v4/users/apps` returned 200
- `GET /drive/v2/shares/my-files` returned 200
- `POST /drive/v2/volumes/{id}/links` returned 200 (2 times)
- `GET /drive/v2/shares/photos` returned 200
- `POST /drive/photos/volumes/{id}/links` returned 200
- `GET /drive/volumes` returned 200
- `GET /drive/me/active` returned 200
- `GET /drive/devices` returned 200
- `GET /drive/migrations/{id}/unmigrated` returned 200
- `GET /drive/shares` returned 200
- `GET /drive/v2/checklist/get-started` returned 200 (2 times)
- `GET /drive/v2/shares/invitations` returned 200 (2 times)
- `GET /importer/v1/importers` returned 200
- `GET /drive/shares/{id}` returned 200 (3 times)
- `GET /drive/v2/volumes/{id}/folders/{id}/children` returned 200 (2 times)
- `GET /payments/v6/plans/entitlements` returned 200
- `GET /core/v5/entitlements` returned 200
- `GET /core/v4/users/invitations` returned 200
- `GET /core/v4/system/config` returned 200
- `GET /payments/v6/subscription/latest` returned 200
- `GET /drive/shares/{id}/links/{id}` returned 200
- `GET /drive/volumes/{id}/events/latest` returned 200
- `GET /drive/volumes/{id}` returned 200
- `GET /drive/v2/shares/{id}` returned 200

### create folder (pass)

- `GET /drive/shares/{id}` returned 200 (2 times)
- `POST /drive/v2/volumes/{id}/folders` returned 200
- `POST /drive/v2/volumes/{id}/links` returned 200

### upload (pass)

- `GET /drive/v2/volumes/{id}/folders/{id}/children` returned 200
- `POST /drive/v2/volumes/{id}/files` returned 200
- `GET /drive/v2/volumes/{id}/links/{id}/revisions/{id}/verification` returned 200
- `POST /drive/blocks` returned 200
- `PUT /drive/v2/volumes/{id}/files/{id}/revisions/{id}` returned 200
- `POST /drive/v2/volumes/{id}/links` returned 200

### download (pass)

- `GET /drive/v2/volumes/{id}/files/{id}/revisions/{id}` returned 200 (2 times)

### rename (pass)

- `PUT /drive/v2/volumes/{id}/links/{id}/rename` returned 200
- `GET /core/v4/settings` returned 200
- `GET /core/v4/users` returned 200
- `GET /core/v4/features` returned 200 (4 times)
- `GET /drive/me/settings` returned 200
- `GET /feature/v2/frontend` returned 200
- `GET /core/v4/events/latest` returned 200
- `GET /core/v4/addresses` returned 200
- `GET /core/v4/users/apps` returned 200
- `GET /drive/v2/shares/my-files` returned 200
- `POST /drive/v2/volumes/{id}/links` returned 200 (4 times)
- `GET /drive/v2/shares/photos` returned 200
- `POST /drive/photos/volumes/{id}/links` returned 200
- `GET /drive/volumes` returned 200
- `GET /drive/devices` returned 200
- `GET /drive/migrations/{id}/unmigrated` returned 200
- `GET /drive/v2/checklist/get-started` returned 200 (2 times)
- `GET /drive/v2/shares/invitations` returned 200 (2 times)
- `GET /importer/v1/importers` returned 200
- `GET /drive/shares/{id}` returned 200 (4 times)
- `GET /drive/v2/volumes/{id}/folders/{id}/children` returned 200 (2 times)
- `GET /drive/shares` returned 200
- `GET /drive/shares/{id}/links/{id}` returned 200 (2 times)
- `GET /drive/v2/shares/{id}` returned 200
- `GET /drive/volumes/{id}` returned 200
- `GET /payments/v6/plans/entitlements` returned 200
- `GET /core/v5/entitlements` returned 200
- `GET /core/v4/users/invitations` returned 200
- `GET /core/v4/system/config` returned 200
- `GET /payments/v6/subscription/latest` returned 200
- `GET /drive/volumes/{id}/events/latest` returned 200

### move (pass)

- `GET /drive/shares/{id}` returned 200 (2 times)
- `POST /drive/v2/volumes/{id}/folders` returned 200
- `POST /drive/v2/volumes/{id}/links` returned 200 (6 times)
- `GET /drive/v2/volumes/{id}/folders/{id}/children` returned 200 (3 times)
- `PUT /drive/v2/volumes/{id}/links/{id}/move` returned 200
- `GET /drive/shares/{id}/links/{id}` returned 200

### trash (pass)

- `POST /drive/v2/volumes/{id}/trash_multiple` returned 200
- `GET /drive/volumes/{id}/trash` returned 200 (3 times)
- `GET /drive/volumes/{id}/events/latest` returned 200
- `POST /drive/v2/volumes/{id}/links` returned 200

### restore (pass)

- `PUT /drive/v2/volumes/{id}/trash/{id}` returned 200
- `GET /core/v4/settings` returned 200
- `GET /core/v4/features` returned 200 (4 times)
- `GET /core/v4/users` returned 200
- `GET /drive/me/settings` returned 200
- `GET /feature/v2/frontend` returned 200
- `GET /core/v4/events/latest` returned 200
- `GET /core/v4/addresses` returned 200
- `GET /core/v4/users/apps` returned 200
- `GET /drive/v2/shares/my-files` returned 200
- `POST /drive/v2/volumes/{id}/links` returned 200 (6 times)
- `GET /drive/v2/shares/photos` returned 200
- `POST /drive/photos/volumes/{id}/links` returned 200
- `GET /drive/volumes` returned 200
- `GET /drive/devices` returned 200
- `GET /drive/migrations/{id}/unmigrated` returned 200
- `GET /drive/shares` returned 200
- `GET /drive/v2/checklist/get-started` returned 200 (2 times)
- `GET /drive/v2/shares/invitations` returned 200 (2 times)
- `GET /importer/v1/importers` returned 200
- `GET /drive/shares/{id}` returned 200 (3 times)
- `GET /drive/v2/volumes/{id}/folders/{id}/children` returned 200 (2 times)
- `GET /drive/shares/{id}/links/{id}` returned 200 (3 times)
- `GET /drive/v2/shares/{id}` returned 200
- `GET /drive/volumes/{id}` returned 200
- `GET /payments/v6/plans/entitlements` returned 200
- `GET /core/v5/entitlements` returned 200
- `GET /core/v4/users/invitations` returned 200
- `GET /core/v4/system/config` returned 200
- `GET /payments/v6/subscription/latest` returned 200
- `GET /drive/volumes/{id}/events/latest` returned 200

### share (pass)

- `GET /core/v4/labels` returned 200 (4 times)
- `GET /contacts/v4/contacts/emails` returned 200
- `GET /drive/shares/{id}` returned 200
- `POST /drive/volumes/{id}/shares` returned 200
- `GET /core/v4/auth/modulus` returned 200
- `POST /drive/shares/{id}/urls` returned 200
- `POST /drive/v2/volumes/{id}/links` returned 200

### open public link (pass)

- `GET /feature/v2/frontend` returned 200
- `GET /drive/urls/7B7DW6ZPRY/info` returned 200
- `POST /drive/urls/7B7DW6ZPRY/auth` returned 200
- `POST /drive/unauth/v2/volumes/{id}/links` returned 200
- `POST /payments/v5/subscription/check` returned 401 (2 times)
- `GET /drive/unauth/v2/volumes/{id}/files/{id}/revisions/{id}` returned 200 (2 times)
- `GET /payments/v4/plans` returned 200 (2 times)
- `GET /payments/v4/plans/default` returned 200
- `GET /payments/v5/status` returned 200
