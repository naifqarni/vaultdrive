# Multi-user support with the Account web app

Run 2026-12-10T00:17:49.773Z by `e2e/tests/multi-user.spec.ts`. Sub-user: `bob-mxgt4x9e@vaultdrive.localhost`.

| Step | Result | Notes |
| --- | --- | --- |
| a. admin signs in | pass |  |
| b. set up the organization | pass |  |
| c. add a user | pass |  |
| d. edit the user (name, storage, admin and back) | pass |  |
| e. the user signs in to Drive | pass |  |
| f. remove the user; they can no longer sign in | pass |  |

## a. admin signs in: pass

| Call | Status | Count |
| --- | --- | --- |
| `POST /auth/v4/sessions` | 200 | 1 |
| `POST /auth/v4/cookies` | 200 | 1 |
| `GET /domains/available` | 200 | 1 |
| `GET /feature/v2/frontend` | 200 | 1 |
| `POST /auth/v4/info` | 200 | 1 |
| `POST /core/v4/auth` | 200 | 1 |
| `GET /core/v4/users` | 200 | 1 |
| `GET /core/v4/keys/salts` | 200 | 1 |
| `GET /core/v4/addresses` | 200 | 1 |
| `GET /core/v4/settings` | 200 | 1 |
| `PUT /auth/v4/sessions/local/key` | 200 | 1 |
| `GET /core/v4/users/apps` | 200 | 1 |
| `GET /core/v4/organizations` | 200 | 1 |
| `GET /core/v4/domains/available` | 200 | 1 |

## b. set up the organization: pass

| Call | Status | Count |
| --- | --- | --- |
| `GET /auth/v4/sessions/local/key` | 200 | 1 |
| `GET /feature/v2/frontend` | 200 | 2 |
| `GET /core/v4/users` | 200 | 2 |
| `GET /core/v4/settings` | 200 | 2 |
| `GET /core/v4/features` | 200 | 5 |
| `GET /mail/v6/events/latest` | 404 | 2 |
| `GET /core/v6/events/latest` | 200 | 2 |
| `GET /calendar/v6/events/latest` | 404 | 2 |
| `GET /contacts/v6/events/latest` | 404 | 2 |
| `GET /core/v5/entitlements` | 200 | 2 |
| `GET /core/v4/addresses` | 200 | 2 |
| `GET /auth/v4/sessions/local` | 200 | 2 |
| `GET /core/v4/users/apps` | 200 | 2 |
| `GET /core/v4/organizations/settings` | 200 | 3 |
| `GET /core/v4/organizations` | 200 | 3 |
| `GET /core/v4/users/invitations` | 200 | 2 |
| `GET /contacts/v4/contacts/emails` | 200 | 2 |
| `GET /account/v1/access/incoming` | 200 | 2 |
| `GET /account/v1/access/outgoing` | 200 | 2 |
| `GET /domains` | 200 | 2 |
| `GET /core/v4/members/me` | 200 | 2 |
| `GET /core/v4/members` | 200 | 2 |
| `GET /payments/v6/plans/entitlements` | 200 | 2 |
| `GET /core/v4/referrals/info` | 200 | 4 |
| `GET /core/v4/groups/members/internal` | 200 | 2 |
| `GET /payments/v5/init` | 200 | 2 |
| `GET /payments/v4/subscription` | 200 | 2 |
| `GET /core/v4/groups` | 200 | 3 |
| `POST /auth/v4/info` | 200 | 1 |
| `PUT /core/v4/users/password` | 200 | 1 |
| `PUT /core/v4/organizations/name` | 200 | 1 |
| `POST /core/v4/organizations/keys` | 200 | 1 |
| `GET /core/v4/organizations/keys` | 200 | 3 |
| `PUT /core/v4/organizations/keys/signature` | 200 | 1 |
| `PUT /core/v4/members/{id}/quota` | 200 | 1 |
| `GET /core/v4/members/{id}` | 200 | 1 |
| `GET /domains/premium` | 200 | 1 |
| `GET /domains/available` | 200 | 1 |
| `GET /core/v4/saml/configs` | 200 | 1 |
| `GET /core/v4/saml/sp/info` | 200 | 1 |

Failing responses:

- `GET /mail/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`
- `GET /calendar/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`
- `GET /contacts/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`
- `GET /mail/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`
- `GET /calendar/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`
- `GET /contacts/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`

## c. add a user: pass

| Call | Status | Count |
| --- | --- | --- |
| `GET /core/v4/features` | 200 | 1 |
| `GET /auth/v4/{id}` | 200 | 1 |
| `POST /core/v4/members/addresses/available` | 200 | 1 |
| `GET /core/v4/auth/modulus` | 200 | 2 |
| `POST /core/v4/members` | 200 | 1 |
| `POST /core/v4/members/{id}/addresses` | 200 | 1 |
| `POST /members/{id}/keys/setup` | 200 | 1 |
| `GET /core/v4/members/{id}` | 200 | 1 |
| `GET /core/v4/organizations` | 200 | 1 |
| `GET /core/v4/organizations/settings` | 200 | 1 |
| `GET /core/v4/members/{id}/addresses` | 200 | 1 |

## d. edit the user (name, storage, admin and back): pass

| Call | Status | Count |
| --- | --- | --- |
| `GET /importer/v1/sync` | 200 | 2 |
| `GET /permissions/v1/roles` | 200 | 1 |
| `GET /core/v4/addresses/{id}` | 200 | 1 |
| `GET /core/v4/system/config` | 200 | 1 |
| `PUT /permissions/v1/members/{id}/roles` | 200 | 2 |
| `PUT /core/v4/members/{id}/role` | 200 | 1 |
| `GET /core/v4/members/{id}` | 200 | 5 |
| `GET /core/v4/organizations` | 200 | 3 |
| `GET /core/v4/organizations/settings` | 200 | 3 |
| `PUT /core/v4/members/{id}/name` | 200 | 1 |
| `PUT /core/v4/members/{id}/quota` | 200 | 1 |

## e. the user signs in to Drive: pass

| Call | Status | Count |
| --- | --- | --- |
| `POST /auth/v4/sessions` | 200 | 1 |
| `POST /auth/v4/cookies` | 200 | 2 |
| `GET /feature/v2/frontend` | 200 | 2 |
| `GET /domains/available` | 200 | 1 |
| `POST /auth/v4/info` | 200 | 1 |
| `POST /core/v4/auth` | 200 | 1 |
| `GET /core/v4/keys/salts` | 200 | 1 |
| `GET /core/v4/users` | 200 | 2 |
| `GET /core/v4/addresses` | 200 | 2 |
| `PUT /auth/v4/sessions/local/key` | 200 | 2 |
| `POST /auth/v4/sessions/forks` | 200 | 1 |
| `GET /auth/v4/sessions/forks/{id}` | 200 | 1 |
| `GET /core/v4/settings` | 200 | 1 |
| `GET /core/v4/features` | 200 | 4 |
| `GET /drive/me/settings` | 200 | 1 |
| `GET /core/v4/events/latest` | 200 | 1 |
| `GET /core/v5/entitlements` | 200 | 1 |
| `GET /auth/v4/sessions/local` | 200 | 1 |
| `GET /core/v4/users/apps` | 200 | 1 |
| `GET /core/v4/organizations` | 200 | 1 |
| `GET /core/v4/organizations/settings` | 200 | 1 |
| `GET /core/v4/users/invitations` | 200 | 1 |
| `GET /drive/v2/shares/my-files` | 422 | 1 |
| `POST /drive/volumes` | 200 | 1 |
| `GET /drive/v2/shares/my-files` | 200 | 2 |
| `POST /drive/v2/volumes/{id}/links` | 200 | 2 |
| `GET /drive/v2/shares/photos` | 422 | 1 |
| `POST /drive/photos/volumes` | 200 | 1 |
| `GET /drive/v2/shares/photos` | 200 | 1 |
| `POST /drive/photos/volumes/{id}/links` | 200 | 1 |
| `GET /drive/volumes` | 200 | 1 |
| `GET /drive/me/active` | 200 | 1 |
| `GET /drive/devices` | 200 | 1 |
| `GET /drive/migrations/{id}/unmigrated` | 200 | 1 |
| `GET /drive/shares` | 200 | 1 |
| `GET /drive/v2/shares/invitations` | 200 | 2 |
| `GET /importer/v1/importers` | 200 | 1 |
| `GET /drive/shares/{id}` | 200 | 4 |
| `GET /drive/v2/volumes/{id}/folders/{id}/children` | 200 | 2 |
| `GET /drive/shares/{id}/links/{id}` | 200 | 1 |
| `GET /payments/v6/plans/entitlements` | 200 | 1 |
| `GET /core/v4/system/config` | 200 | 1 |
| `GET /drive/volumes/{id}/events/latest` | 200 | 1 |
| `GET /drive/volumes/{id}` | 200 | 1 |
| `GET /drive/v2/shares/{id}` | 200 | 1 |
| `PUT /core/v4/settings/flags` | 200 | 1 |
| `PUT /core/v4/settings/welcome` | 200 | 1 |
| `POST /drive/v2/volumes/{id}/folders` | 200 | 1 |

Failing responses:

- `GET /drive/v2/shares/my-files` 422: `{"Code":2501,"Error":"Volume does not exist"}`
- `GET /drive/v2/shares/photos` 422: `{"Code":2501,"Error":"Photo volume does not exist"}`

## f. remove the user; they can no longer sign in: pass

| Call | Status | Count |
| --- | --- | --- |
| `GET /feature/v2/frontend` | 200 | 2 |
| `GET /core/v4/users` | 200 | 1 |
| `GET /core/v4/settings` | 200 | 1 |
| `GET /core/v4/features` | 200 | 2 |
| `GET /core/v6/events/latest` | 200 | 1 |
| `GET /mail/v6/events/latest` | 404 | 1 |
| `GET /contacts/v6/events/latest` | 404 | 1 |
| `GET /calendar/v6/events/latest` | 404 | 1 |
| `GET /core/v5/entitlements` | 200 | 1 |
| `GET /core/v4/addresses` | 200 | 1 |
| `GET /auth/v4/sessions/local` | 200 | 1 |
| `GET /core/v4/users/apps` | 200 | 1 |
| `GET /core/v4/organizations` | 200 | 2 |
| `GET /core/v4/organizations/settings` | 200 | 2 |
| `GET /payments/v6/plans/entitlements` | 200 | 1 |
| `GET /core/v4/referrals/info` | 200 | 2 |
| `GET /core/v4/groups/members/internal` | 200 | 1 |
| `GET /core/v4/users/invitations` | 200 | 1 |
| `GET /payments/v5/init` | 200 | 1 |
| `GET /domains/premium` | 200 | 1 |
| `GET /domains/available` | 200 | 2 |
| `GET /payments/v4/subscription` | 200 | 1 |
| `GET /domains` | 200 | 1 |
| `GET /core/v4/members/me` | 200 | 1 |
| `GET /core/v4/organizations/keys` | 200 | 1 |
| `GET /core/v4/saml/configs` | 200 | 1 |
| `GET /core/v4/saml/sp/info` | 200 | 1 |
| `GET /core/v4/members` | 200 | 1 |
| `GET /contacts/v4/contacts/emails` | 200 | 1 |
| `GET /account/v1/access/incoming` | 200 | 1 |
| `GET /account/v1/access/outgoing` | 200 | 1 |
| `GET /core/v4/groups` | 200 | 1 |
| `DELETE /core/v4/members/{id}` | 200 | 1 |
| `POST /auth/v4/sessions` | 200 | 1 |
| `POST /auth/v4/cookies` | 200 | 1 |
| `POST /auth/v4/info` | 200 | 1 |
| `POST /core/v4/auth` | 422 | 1 |

Failing responses:

- `GET /mail/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`
- `GET /contacts/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`
- `GET /calendar/v6/events/latest` 404: `{"Code":2501,"Error":"Unknown endpoint"}`
- `POST /core/v4/auth` 422: `{"Code":8002,"Error":"Incorrect login credentials. Please try again"}` (request `{"ClientProof":"…","ClientEphemeral":"…","SRPSession":"…","Username":"bob-mxgt4x9e@vaultdrive.localhost","Payload":{"login":""},"PersistentCookies":1}`)
