# Office co-editing relay

Several people can edit one spreadsheet, document or presentation (.xlsx, .docx, .pptx) at once in the web app's office editor ([web/office/README.md](../web/office/README.md)). The browsers send each other their edits through a relay on the server. Every message is end-to-end encrypted: the server orders and forwards opaque blobs it cannot read.

Proton's apps have no such feature and no such route, so this is a vaultdrive addition: two routes on the server. The other clients are unaffected.

## Security model

- The browser derives the message key from the file's content session key, which it gets by decrypting the file's content key packet with the node key, as for downloading. The server never has that key, so it cannot read or forge messages.
- Anyone who can open the file can derive the key, so anyone the file is shared with can read the messages, viewers included. Write permission is enforced by the server, which refuses edits from a read-only connection; a viewer could still encrypt a message, but the relay never forwards it.
- A token and a connection grant only what their user may do now. The server reads the user's rights again when a connection opens, every 30 seconds while it is open, and before taking an edit or a checkpoint when the last reading is more than 5 seconds old: that the session the token was issued to still exists (the user has not signed out, been disabled or deleted) and what the user may do with the file. A connection whose user may no longer read the file, or whose right to change it is no longer what it connected with (an editor made a viewer, a file moved to the trash), is closed with the reason "Access to the file changed"; the editor says so and the file is reopened with the new rights. So someone who only listens can follow the edits for up to 30 seconds after losing access. If the rights cannot be read (the database does not answer) five times in a row, the connection is closed too. The content key does not change when someone is removed from a share (as for any Drive file), so this check is what keeps a removed person from following the edits.
- A checkpoint names the revision the other editors download and start from, and the server or any editor could write one. The server accepts only a stored revision of the room's own file, and the web app downloads only revisions of the file it has open, so a checkpoint cannot make an editor load, and then save into this file, another file the person can read.
- What the server sees: the file's volume and link IDs, who is connected (user ID and display name, else email or user name), whether each connection may write, message sizes, sequence numbers, checkpoint revision IDs, and timing.
- The log of messages since the last saved revision is kept in the database (`office_rooms`, `office_log`, `office_members`), encrypted as the browsers sent it, so that editors of one file can be connected to different servers and a room outlives a server restart. Edits up to a checkpoint are deleted two minutes after it, and a room with its log 24 hours after its last connection closes. The saved file is the lasting copy: an editor who finds no room starts from it. Database backups taken meanwhile hold the log too, still encrypted. Who is connected (user ID, name as shown to the others, at most 200 characters) is kept in the database while they are.
- With several servers, each keeps its own connections, and the room's order comes from the database: every change locks the room's row and is announced to every server (Postgres `NOTIFY`) once committed. A connection whose server stops is dropped from the room, for the others, about 45 seconds later.

## API

`POST /drive/v2/volumes/{volumeID}/links/{linkID}/office/token`

Needs a signed-in session and read access to the file. The link must be a file, not a folder or a draft; otherwise the answer is the usual not-found or permission error. Public-link visitors cannot co-edit.

```json
{"Code": 1000, "Token": "eyJ...", "Write": true, "Path": "/drive/v2/office/ws"}
```

`Write` is whether the caller may edit the file, by the same rule as Docs: write permission on the link, and the file not in the trash. The token is an HS256 JWT signed with a key of the server's own, with the claims `VolumeID`, `LinkID`, `UserID`, `UID` (the session it was issued to), `Write`, `Name` and `exp`. It opens connections for 5 minutes, as long as that session exists and its user can still read the file; whether a connection may write is decided when it opens, not by the token's `Write`.

`GET /drive/v2/office/ws?token=...`

A websocket, authenticated by the token alone, from any origin. The web app uses `/api/drive/v2/office/ws`. A bad or expired token, or one whose session has ended or whose user can no longer read the file, gets HTTP 401 `{"Code":401,"Error":"Invalid token"}` before the upgrade. A room takes 64 connections and one user may have 32 open in all on one server; a connection over either limit is closed right after the upgrade (close code 1008, "Too many connections").

## Protocol

One JSON object per text frame. The `d` fields are base64 text (standard or URL alphabet); the server checks only the alphabet and never decodes it.

A room is one file. Each connection gets an ID, a number unique in the room for the room's lifetime, starting at 1. Each edit gets a sequence number, room-wide, starting at 1.

From the client:

| Frame | Meaning |
|---|---|
| `{"t":"m","d":"..."}` | An edit, for everyone. Writers only. `d` is at most 4 MiB. The server numbers it, adds it to the room's log and sends it to every connection, the sender included: the echo is how the sender learns the order. |
| `{"t":"cp","rev":"...","seq":N}` | A checkpoint: a writer saved the file as revision `rev` (at most 256 characters), containing every edit up to and including `N`. `rev` is the revision's UID as the Drive SDK writes it, `<volume ID>~<link ID>~<revision ID>`, and must name a stored revision of the room's file. Accepted from writers when `N` is after the current checkpoint and at most the last sequence number. The log then drops the edits up to `N`, and everyone, the sender included, gets the checkpoint. |
| `{"t":"p","d":"..."}` | Presence, such as cursor positions: up to 64 KiB, from anyone, sent to the other connections only. Not numbered or logged. |

From the server:

| Frame | Meaning |
|---|---|
| `{"t":"welcome","room":"...","you":ID,"write":bool,"members":[...],"cp":{"rev":"...","seq":N},"log":[...],"seq":N}` | The first frame. `room` is a random name the room keeps for its lifetime: an editor that reconnects compares it with the one it had, to tell whether the room (with its log) is still there or was dropped and started again. `members` lists every connection, this one included, as `{"id":ID,"user":"<user ID>","name":"...","write":bool}`. `cp` is the last checkpoint (`""` and 0 when there is none), `log` the edits after it in order, as `{"seq":N,"from":ID,"d":"..."}`, and `seq` the last sequence number. |
| `{"t":"m","seq":N,"from":ID,"d":"..."}` | An edit. |
| `{"t":"cp","rev":"...","seq":N}` | A checkpoint. |
| `{"t":"p","from":ID,"d":"..."}` | Presence. |
| `{"t":"join","member":{...}}` | Someone connected. |
| `{"t":"leave","id":ID}` | Someone disconnected. |
| `{"t":"error","code":"..."}` | A frame was refused; the connection stays open. |

Error codes: `read-only` (an edit from a viewer), `too-large` (`d` over its limit), `log-full` (the log holds 64 MiB or 20000 edits, or the logs of all rooms of files in the same volume together hold 512 MiB: save a checkpoint; also sent when the database could not store the edit), `bad-checkpoint` (a checkpoint from a viewer, out of range, or whose revision is not a stored revision of this file), `too-fast` (presence over 256 KiB a second, with bursts of 512 KiB: dropped), `bad-message` (anything else, such as invalid JSON, an unknown type, a missing field or a binary frame).

The server pings each connection to keep it alive. A connection that does not read fast enough is closed; it reconnects and catches up from the welcome. So is one whose user's rights changed (see "Security model").

A new editor starts from the revision the welcome's checkpoint names, or the file's latest revision when there is no checkpoint, applies the edits in `log`, then every edit after that in sequence order.

### Reconnecting

When the connection drops (a server restart or deploy, a network change, a laptop waking up), the editor keeps working and connects again with a fresh token from the Drive page, waiting 1 s, then 2 s, 4 s and so on up to 30 s between tries. It stops for good when the relay closed with a reason other than "Client is not reading fast enough" (rights changed, too many connections) or the Drive page cannot get a token any more (signed out, no access). The welcome then decides:

- The same `room`, and its checkpoint is not past the last edit the editor applied: the editor applies the log entries it missed and sends again, oldest first, its messages that were not in the order yet.
- A different `room` with no edits and nobody else in it (the server restarted): the editor saves its document, which holds every edit including its own unsent ones, as a new revision and starts the room from it.
- Anything else (other editors already started a new room, or the edits it missed are only in a saved revision now): the Drive page opens the file again from its latest saved revision. Edits this editor had not got into the order are lost; the page says so.

### Edits in order: the save lock

The editors (ONLYOFFICE in fast co-editing mode) do not merge concurrent batches of edits. With ONLYOFFICE's own document server an editor asks for a save lock before it sends a batch, so every batch is made on top of all the batches before it. Here the relay's order plays that part, inside the encrypted messages (the relay sees none of it): an editor asks with an `slock` message, every editor queues the askers in the order in which their requests arrive, and the first in the queue may send; its batch's last part (or an `sunlock`, or leaving) gives the lock to the next. Each batch also names the editor that sent it and the last batch that editor had applied; a batch made without some other editor's batch ordered before it is dropped by every editor alike, and its sender opens the file again. So the documents cannot drift apart, even when a lock was missed (an editor joining while another held it, or a batch sent again after a reconnect).

## Code

`internal/server/office.go` (routes, token) and `internal/officerelay` (the rooms and the token format). Tests: `internal/server/office_test.go` and `internal/officerelay/hub_test.go`.
