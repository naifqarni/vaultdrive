# vaultdrive Chat

People see it as **Conversations** (Arabic: المحادثات): the page title and Element's brand.
The code and hosts keep the name chat.

End-to-end encrypted team chat as an app of its own, at its own address (`chat.<domain>`):
Matrix (Synapse) and Element Web, skinned as vaultdrive, signed in with the person's account
(the one Drive, Calendar and Docs use, with the organization's company sign-in where it has
one). The stack, its install and its tests are in [deploy/chat](../deploy/chat/README.md).

| Slack idea | vaultdrive Chat |
| --- | --- |
| Workspace | Each organization's own Matrix space, made by Drive with all its members in it |
| Channels | Rooms in the space, encrypted; each organization's `#general` is made with it |
| DMs, threads, reactions, files | Element's own, all encrypted |

## Its own app

Conversations is not part of Drive. It runs at its own address, in its own tab, and Drive keeps
no chat page, frame, badge or composer button. Drive's app bar (and its Dashboard) only has a
**Conversations** link that opens the chat app in a new tab, shown when the server has a chat
address (`VAULTDRIVE_CHAT_URL`, `-chat-url`, served by `GET /chat/v1/config`). Drive's old
`/chat` page sends people on to the chat app (`/chat#/room/<id>` opens that room). The
Contacts "Message in Conversations" button and "Share from Drive" in the composer are gone
with it; people paste Drive links, which open in Drive as usual.

What chat still needs from the account, it asks through one narrow connector: Drive's
`/chat-connect` page (`web/chat/ChatConnect.tsx`), which chat loads in a hidden frame
(`deploy/chat/element/vaultdrive/vaultdrive-bridge.js`). It renders nothing and answers only
three things: a sign-in token, the person's chat recovery key, and keeping a new one (below).
The connector answers only a parent page from the configured chat origin (it checks both the
message's origin and its source window, and posts only to that origin); Drive never works the
chat host out from its own host name, so a custom domain or a look-alike host is never answered.
Chat listens only to that frame from the Drive origin. Nobody may frame chat itself
(`frame-ancestors 'none'`).

Element's own notifications, theme (following the device's light or dark setting) and room
list apply. The room list is styled like Drive's sidebar, and Element's room directory
(Explore) is hidden, since it takes no rooms.

## Organizations

The Drive server keeps each organization on the chat server through Synapse's admin API, as
the chat server's admin bot (`internal/server/chat_org.go`, contract test
`TestChatOrganizationSync`). When a member signs in to chat (at most once a minute per
organization, in the background; one sync per organization at a time, and after a failed
sync none for a minute, so a burst of sign-ins while the chat server is down costs it one
request, `TestChatOrganizationSyncFailureBackoff`) it makes the organization's space and encrypted
`#general`, a chat account for every enabled, unsuspended member (named after them, before
they ever open chat), joins them to both, and removes anyone who left. Chat's user directory
lists only people who share a room (`search_all_users: false`), so each organization finds
its own people and no one else's. Drive needs `VAULTDRIVE_CHAT_ADMIN_URL` (Synapse from the
Drive server, e.g. `http://vaultdrive-synapse:8008`), `VAULTDRIVE_CHAT_ADMIN_TOKEN` (the bot's
token, `data/bot-token` on the chat server) and `VAULTDRIVE_CHAT_SERVER_NAME`.

People have the same name in chat as in Contacts: the Drive server sets each chat account's
display name from the person's primary address display name, falling back to their account
name, and corrects it on every sync.

## Leaving

Element keeps its own access token, so ending someone's Drive sessions does not end their
chat. Every minute the Drive server brings the chat server in step through the admin API
(`internal/server/chat_reconcile.go`, contract test `TestChatLeavers`):

| In Drive | On the chat server |
| --- | --- |
| The account is suspended (by the operator, SCIM, or the sign-in realm), or its organization disabled the member | The chat account is locked: every chat session stops working at once. Nothing is lost; it is unlocked when they are back. A disabled member gets no chat token either (403) |
| The account is deleted | The chat account is deactivated: signed out everywhere, out of every room, never signed in to again. Its name stays held, so a new account with the same login name does not get it |
| A member leaves or is disabled | The organization's rooms are synced again within the minute, not at a colleague's next sign-in |
| The organization is deleted | Its space and `#general` are removed (everyone taken out, history purged, the room blocked) |

When the server starts, every Drive account is given its chat name (`chat_names`), oldest
account first, so people who had a chat account before this existed are covered too.

A chat account that is nobody's on Drive, because its Drive account was deleted before chat
names were kept or because it only ever signed in through company SSO, is locked too: each
round lists the chat server's accounts and locks those with no chat name on record, admins
left alone. Nothing is lost: once a Drive account holds the name, the next round unlocks it.
Where company SSO is on, such accounts are meant to exist: set
`VAULTDRIVE_CHAT_COMPANY_SSO=1` on Drive and they are left alone
(contract test `TestChatAccountsWithoutDriveAccount`).

A chat server that does not answer changes nothing; the next run does it. What a browser
already decrypted and shows on screen cannot be taken back from here: once the account is
locked or deactivated, Element can load nothing more and signs the person out.

## Who reaches whom

All organizations share one chat server, and a chat ID follows from an email address. The
chat server therefore asks Drive before an invitation, a new direct message or an uninvited
join goes through (a Synapse module, `deploy/chat/synapse/modules/vaultdrive_reach.py`):

| Route | What |
| --- | --- |
| `POST /chat/v1/reach` | `{"From", "To"}` (chat IDs) → `{"Allowed": true or false}` |

`Allowed` is true when both are Drive people and `From`'s organization may share with `To`:
the reach of a Drive invitation (`internal/server/org_links.go`), so the same organization, a
linked one, or two people neither of whom is in a real organization, and neither
organization's external sharing policy keeps them apart ("internal only" on either side, or
"linked only" between organizations that are not linked). Unknown, suspended, disabled and
guest accounts, and IDs of another server, are not reachable. The module asks before an
invitation (a new direct message is one), an uninvited join and a knock (creator of the room
→ the person), and remembers each answer for 30 seconds. Reach is checked pair by pair, as
for Drive sharing: someone linked to two organizations can bring a person of each into one
room. It stops new contact only: rooms that already cross organizations stay as they are. The caller is the chat server,
not a person: it sends `Authorization: Bearer <token>`, where the token is HMAC-SHA256 of
`vaultdrive-chat-reach` under `VAULTDRIVE_CHAT_SECRET`, in hex (`ChatReachToken`); anything
else gets 401, and 404 when chat is not set up. If the chat server gets no answer it refuses.
Contract test: `TestChatReach`; the module against a real Synapse:
`deploy/chat/e2e/reach-module-test.py`.

## Sign-in: the account

Nobody has a chat password. When a browser is not signed in to chat, chat's page
(`vaultdrive-signin.js`, loaded before Element) asks the connector for a sign-in token and trades
it with Synapse:

| Step | What |
| --- | --- |
| `POST /chat/v1/session` | `{Token, Localpart, DisplayName, ExpiresIn}`: a JWT (HS256, `VAULTDRIVE_CHAT_SECRET`, issuer `vaultdrive`, audience `vaultdrive-chat`, one minute), subject the Matrix localpart |
| Synapse `org.matrix.login.jwt` | `jwt_config` with the same secret (`CHAT_JWT_SECRET`) signs the person in, and makes the account the first time, named after `DisplayName` |
| Synapse `login/get_token` | a login token Element finishes the sign-in with (`?loginToken=`), as after SSO |

The localpart is the Drive user name with ASCII letters in lower case and any other byte as
`=xx` (Synapse's own SSO mapping): `naif` is `@naif`, `ann@acme.com` is `@ann=40acme.com`.
Letters outside ASCII are never case-folded, so a look-alike name (the Kelvin sign for `k`)
is a different chat account.

The token is the chat account it names, so Drive gives one only for the account that is the
person's own (`chatClaim` in `internal/server/chat.go`, table `chat_names`):

- never the chat server's admin bot, which owns every organization's rooms: `vaultdrive`, and
  whoever the chat server says its bot is when `VAULTDRIVE_CHAT_ADMIN_URL` is set (set it if
  the bot has another name). A Drive account with that user name gets HTTP 409;
- never a chat name another Drive account came under first. The first account to sign in to
  chat under a name keeps it, also after that account is renamed or deleted, because its chat
  account still holds its rooms. Someone who later gets the same login name gets HTTP 409; to
  give them the name, deactivate the old chat account on the chat server and delete its row
  from `chat_names`.

The same check runs before Drive makes someone's chat account or joins it to their
organization's rooms. When the person is not signed in to their account in this browser either,
the connector does not answer, and chat shows a **Sign in** button: it goes to the account's own
sign-in (through Drive's `/chat-connect`, so the organization's company sign-in applies) and,
signed in, comes back to chat. Sign in shows after a few seconds without an answer, and chat
goes on by itself if the connector answers later. The connector is the one at chat's `DRIVE_URL`:
someone signed in only at their organization's own web address signs in there once more. When the chat account in a browser is not the account signed in
there (someone else signed in), chat signs it out first. Signing out of the account does not
sign chat out: it is its own app, with its own **Sign out**; suspending, disabling or deleting
the account does (below, "Leaving"). Synapse gives each person one login token a minute, so a
second browser signing in within that minute waits for it. Company SSO (Keycloak) as a second way in is optional and off by default,
because it signs people in without Drive's checks (`deploy/chat/README.md`, "Company SSO";
test `TestChatCompanySSOIsOffByDefault`). Element's "download the
mobile app" page is turned off: chat runs in phone browsers.

Contract test: `TestChatSession`.

## One set of keys

Chat's encryption (Matrix cross-signing and message backup) sits behind one Matrix recovery
key. The browser encrypts that key to the user's primary user key and keeps it on the server,
so unlocking the account also unlocks chat and nobody keeps a second recovery phrase. Chat asks
for it through the connector (`vaultdrive-keys.js`):

| Route | What |
| --- | --- |
| `GET /chat/v1/config` | `{ChatURL}`: the configured chat origin, or `null` |
| `GET /chat/v1/recovery` | `{Recovery: {KeyID, Blob, UpdateTime}}`, or `{Recovery: null}` |
| `PUT /chat/v1/recovery` | `{KeyID, Blob, ReplaceKeyID?}`: `Blob` is an armored OpenPGP message (at most 16 KiB), `KeyID` the Matrix secret-storage key ID. Another `KeyID` than the kept one is refused (409) unless `ReplaceKeyID` names the kept one |
| `DELETE /chat/v1/recovery` | Forget it |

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
contract test `TestChatRecovery`).

The browser signs the message with the user key when it keeps it, and checks that signature
when it reads it back (`web/chat/ChatContainer.tsx`). A message that is not signed by one of
the person's own user keys is not handed to chat: whoever can write to the server cannot plant
a recovery key they know.
