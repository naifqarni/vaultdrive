# vaultdrive Chat

End-to-end encrypted team chat beside Drive: Matrix (Synapse) and Element Web, skinned as
vaultdrive, signed in through the organization's Keycloak. The stack, its install and its
tests are in [deploy/chat](../deploy/chat/README.md).

| Slack idea | vaultdrive Chat |
| --- | --- |
| Workspace | The `#vaultdrive` Matrix space; everyone who signs in joins it |
| Channels | Rooms in the space, encrypted; `#general` is made at install |
| DMs, threads, reactions, files | Element's own, all encrypted |

## Inside Drive

Drive's sidebar has a **Chat** entry (`web/scripts/chat.mjs`, `web/chat`). Its `/chat` page
shows chat in a frame from `chat.<domain>`, the host beside `drive.<domain>`. The two apps
never share an origin: chat's server lets only Drive frame it (`frame-ancestors`), and they
talk only through `postMessage` with exact origin checks. `/chat#/room/<id>` opens a room.

## One set of keys

Chat's encryption (Matrix cross-signing and message backup) sits behind one Matrix recovery
key. The browser encrypts that key to the user's primary user key and keeps it on the server,
so unlocking Drive also unlocks chat and nobody keeps a second recovery phrase:

| Route | What |
| --- | --- |
| `GET /drive/v2/chat/recovery` | `{Recovery: {KeyID, Blob, UpdateTime}}`, or `{Recovery: null}` |
| `PUT /drive/v2/chat/recovery` | `{KeyID, Blob}`: `Blob` is an armored OpenPGP message (at most 16 KiB), `KeyID` the Matrix secret-storage key ID |
| `DELETE /drive/v2/chat/recovery` | Forget it |

The server stores the message as is and cannot read it (`internal/server/chat.go`,
contract test `TestChatRecovery`).
