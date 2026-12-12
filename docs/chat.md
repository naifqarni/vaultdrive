# vaultdrive Chat

People see it as **Conversations** (Arabic: المحادثات): the app bar button, page title and
Element's brand. The code and hosts keep the name chat.

End-to-end encrypted team chat beside Drive: Matrix (Synapse) and Element Web, skinned as
vaultdrive, signed in with the person's Drive account. The stack, its install and its
tests are in [deploy/chat](../deploy/chat/README.md).

| Slack idea | vaultdrive Chat |
| --- | --- |
| Workspace | Each organization's own Matrix space, made by Drive with all its members in it |
| Channels | Rooms in the space, encrypted; each organization's `#general` is made with it |
| DMs, threads, reactions, files | Element's own, all encrypted |

## Inside Drive

Drive's app bar across the top has a **Chat** button (on phones, beside the search field;
`web/files-look/components/VdAppBar.tsx`). The `/chat` route is `web/scripts/chat.mjs`, `web/chat`. Its `/chat` page
shows chat in a frame from the chat address the server is configured with
(`VAULTDRIVE_CHAT_URL`, `-chat-url`, served to the page by `GET /drive/v2/chat/config`). Drive
never works the chat host out from its own host name, so a custom domain or a look-alike host is
never framed or handed the key; with no chat address the page says chat is not set up. The two
apps never share an origin: chat's server lets only Drive frame it (`frame-ancestors`), and they
talk only through `postMessage` with exact origin checks. `/chat#/room/<id>` opens a room.

## Looks and behaves like Drive

Inside Drive, chat takes Drive's theme (`vaultdrive-theme.js`): Drive sends its resolved
theme colours, font, language and direction, again whenever the person changes them, and
chat switches Element to its light or dark theme and paints Element's colour tokens with
Drive's. Element's space bar is hidden; Drive's own bars are the navigation.

The chat frame lives once for the whole app (`ChatHost` in `web/chat/ChatContainer.tsx`): on
`/chat` it covers the page, elsewhere it keeps running out of sight once the person has used
chat in that browser. Browsers do not let a framed page from another site ask for
notification permission, so Drive asks (a "Turn on notifications" bar on the Chat page) and
shows them: `vaultdrive-notify.js` gives Element a stand-in `Notification` that hands each one
to Drive, and reports the unread count for the badge on Chat in the app bar.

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
name, and corrects it on every sync. Contacts shows a **Message in Conversations** button on
each email that belongs to a Drive user the caller may reach (someone in their organization,
or a personal contact who has a Drive account their organization may share with: the same
reach as a Drive invitation). It calls `POST /drive/v2/chat/people`
(`{"Email": ...}` → `{"UserID", "Name"}`), which makes sure that person's chat account exists
and returns its Matrix ID, and then opens a direct conversation with them in Conversations.
Guests, suspended accounts, yourself, people of an organization the caller's may not share
with and unknown addresses get 422 "This person is not on
Drive yet". The chat page also hides Element's room directory (Explore), and has an **Open in
full window** button in the room list header that opens the same session in its own tab.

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

## Share from Drive

Inside Drive, the message composer has a Drive button (`vaultdrive-share.js`). It sends the
room and its people to Drive (`vd-chat-share`), which opens **Share from Drive**
(`web/chat/ChatShareModal.tsx`):

1. The person picks a file or folder of their own Drive.
2. Drive turns the room's chat accounts back into Drive people with
   `POST /drive/v2/chat/recipients` (`{"UserIDs": [...]}` → `{"Recipients": [{"UserID", "Email",
   "Name"}], "Unknown": [...]}`). Only people the caller may share with are listed: the same
   reach as a Drive invitation, so another organization's people, guests, suspended accounts and
   other chat servers are "Unknown" and left out.
3. A confirmation names everyone who gets access and how many, says how many are left out, and
   that they get view access they can lose any time from Share in Drive.
4. On **Share and post**, Drive invites them to the item as viewers with the Drive SDK: the same
   end-to-end encrypted invitation as Drive's own Share dialog. The server applies the
   organization's sharing policy to each invitation and audits it (`drive.share_invite`).
   People who already have access keep the access they have.
5. Drive records the post with `POST /drive/v2/chat/shares/{volumeID}/{linkID}`
   (`{"RoomID", "Recipients"}`, audited as `chat.file_share`; 422 for an item the caller cannot
   read) and hands Element a link back into Drive (`vd-chat-send`), posted in the room as an
   ordinary encrypted message: `/<volume>/<link>?invitation=chat`.

Nothing is copied into chat. Opening the link (in chat it opens in Drive itself, `vd-chat-go`)
accepts the person's pending invitation to that item, whatever its ID
(`web/scripts/chat.mjs` patches `useRedirectOrAcceptInvitation`), or opens it when they
already have access. Someone without access lands on Drive's no-access page.

## Who reaches whom

All organizations share one chat server, and a chat ID follows from an email address. The
chat server therefore asks Drive before an invitation, a new direct message or an uninvited
join goes through (a Synapse module, `deploy/chat/synapse/modules/vaultdrive_reach.py`):

| Route | What |
| --- | --- |
| `POST /drive/v2/chat/reach` | `{"From", "To"}` (chat IDs) → `{"Allowed": true or false}` |

`Allowed` is true when both are Drive people and `From`'s organization may share with `To`:
the reach of a Drive invitation (`internal/server/org_links.go`), so the same organization, a
linked one, or two people neither of whom is in a real organization. Unknown, suspended and
guest accounts, and IDs of another server, are not reachable. The caller is the chat server,
not a person: it sends `Authorization: Bearer <token>`, where the token is HMAC-SHA256 of
`vaultdrive-chat-reach` under `VAULTDRIVE_CHAT_SECRET`, in hex (`ChatReachToken`); anything
else gets 401, and 404 when chat is not set up. If the chat server gets no answer it refuses.
Contract test: `TestChatReach`; the module against a real Synapse:
`deploy/chat/e2e/reach-module-test.py`.

## Sign-in: the Drive account

Nobody signs in to chat separately. Inside Drive, chat's page (`vaultdrive-signin.js`, loaded
before Element) asks Drive for a sign-in token and trades it with Synapse:

| Step | What |
| --- | --- |
| `POST /drive/v2/chat/session` | `{Token, Localpart, DisplayName, ExpiresIn}`: a JWT (HS256, `VAULTDRIVE_CHAT_SECRET`, issuer `vaultdrive`, audience `vaultdrive-chat`, one minute), subject the Matrix localpart |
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
organization's rooms. When the chat
account in a browser is not the Drive account (someone else signed in to Drive), chat signs it
out first. Synapse gives each person one login token a minute, so a second browser signing in
within that minute waits for it. Opened on its own, signed out, `chat.<domain>` sends people
to Chat in Drive. Company SSO (Keycloak) as a second way in is optional and off by default,
because it signs people in without Drive's checks (`deploy/chat/README.md`, "Company SSO";
test `TestChatCompanySSOIsOffByDefault`). Element's "download the
mobile app" page is turned off: chat runs in phone browsers.

Contract test: `TestChatSession`.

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
contract test `TestChatRecovery`).

The browser signs the message with the user key when it keeps it, and checks that signature
when it reads it back (`web/chat/ChatContainer.tsx`). A message that is not signed by one of
the person's own user keys is not handed to chat: whoever can write to the server cannot plant
a recovery key they know.
