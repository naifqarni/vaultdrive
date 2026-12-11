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
shows chat in a frame from the chat address the server is configured with
(`VAULTDRIVE_CHAT_URL`, `-chat-url`, served to the page by `GET /drive/v2/chat/config`). Drive
never works the chat host out from its own host name, so a custom domain or a look-alike host is
never framed or handed the key; with no chat address the page says chat is not set up. The two
apps never share an origin: chat's server lets only Drive frame it (`frame-ancestors`), and they
talk only through `postMessage` with exact origin checks. `/chat#/room/<id>` opens a room.

## One set of keys

Chat's encryption (Matrix cross-signing and message backup) sits behind one Matrix recovery
key. The browser encrypts that key to the user's primary user key and keeps it on the server,
so unlocking Drive also unlocks chat and nobody keeps a second recovery phrase:

| Route | What |
| --- | --- |
| `GET /drive/v2/chat/config` | `{ChatURL}`: the configured chat origin, or `null` |
| `GET /drive/v2/chat/recovery` | `{Recovery: {KeyID, Blob, UpdateTime}}`, or `{Recovery: null}` |
| `PUT /drive/v2/chat/recovery` | `{KeyID, Blob, ReplaceKeyID?}`: `Blob` is an armored OpenPGP message (at most 16 KiB), `KeyID` the Matrix secret-storage key ID. Another `KeyID` than the kept one is refused (409) unless `ReplaceKeyID` names the kept one |
| `DELETE /drive/v2/chat/recovery` | Forget it |

The server stores the message as is and cannot read it (`internal/server/chat.go`,
contract tests `TestChatRecovery*`, `TestChatConfig`).

**Admins can't reach it.** An organization admin who signs in as a member whose keys the
organization manages ("access account") can unlock that member's keys. So the three recovery
routes refuse (403) that session and every session forked from it: the server marks such
sessions (`session_info.by_admin`) for good, and forks carry the mark. Otherwise the admin
could read the member's encrypted chats.

**Errors never replace keys.** Drive tells chat one of three things: the key, "no key kept"
(`{none: true}`), or "couldn't tell" (`{error: true}`). Chat makes a new key, which replaces
the account's secret storage, only on "no key kept"; an error, no answer, or a key for other
secret storage leaves the keys as they are, and Element's own prompts take over. Drive stores a
new key only after it answered "no key kept" on that page, and the server won't overwrite a kept
key with a different one (tests in `web/chat/test`).
