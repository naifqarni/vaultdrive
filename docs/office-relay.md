# Office co-editing relay

Several people can edit one spreadsheet, document or presentation (.xlsx, .docx, .pptx) at once in the web app's office editor ([web/office/README.md](../web/office/README.md)). The browsers send each other their edits through a relay on the server. Every message is end-to-end encrypted: the server orders and forwards opaque blobs it cannot read.

Proton's apps have no such feature and no such route, so this is a vaultdrive addition: two routes on the server. The other clients are unaffected.

## Security model

- The browser derives the message key from the file's content session key, which it gets by decrypting the file's content key packet with the node key, as for downloading. The server never has that key, so it cannot read or forge messages.
- Anyone who can open the file can derive the key, so anyone the file is shared with can read the messages, viewers included. Write permission is enforced by the server, which refuses edits from a read-only connection; a viewer could still encrypt a message, but the relay never forwards it.
- What the server sees: the file's volume and link IDs, who is connected (user ID and display name, else email or user name), whether each connection may write, message sizes, sequence numbers, checkpoint revision IDs, and timing.
- The log of messages since the last saved revision is kept in memory only, never in the database or on disk. A room is dropped 24 hours after its last connection closes, and on a server restart. All rooms' logs together are capped at 512 MiB, so unsaved edits cannot take the server out of memory. The saved file is the lasting copy: an editor who finds no room starts from it.
- The relay works on one server instance: editors of one file must reach the same instance.

## API

`POST /drive/v2/volumes/{volumeID}/links/{linkID}/office/token`

Needs a signed-in session and read access to the file. The link must be a file, not a folder or a draft; otherwise the answer is the usual not-found or permission error. Public-link visitors cannot co-edit.

```json
{"Code": 1000, "Token": "eyJ...", "Write": true, "Path": "/drive/v2/office/ws"}
```

`Write` is whether the caller may edit the file, by the same rule as Docs: write permission on the link, and the file not in the trash. The token is an HS256 JWT signed with a key of the server's own, with the claims `VolumeID`, `LinkID`, `UserID`, `Write`, `Name` and `exp`. It opens a connection within 5 minutes; the connection itself lasts as long as it stays open.

`GET /drive/v2/office/ws?token=...`

A websocket, authenticated by the token alone, from any origin. The web app uses `/api/drive/v2/office/ws`. A bad or expired token gets HTTP 401 `{"Code":401,"Error":"Invalid token"}` before the upgrade.

## Protocol

One JSON object per text frame. The `d` fields are base64 text (standard or URL alphabet); the server checks only the alphabet and never decodes it.

A room is one file. Each connection gets an ID, a number unique in the room for the room's lifetime, starting at 1. Each edit gets a sequence number, room-wide, starting at 1.

From the client:

| Frame | Meaning |
|---|---|
| `{"t":"m","d":"..."}` | An edit, for everyone. Writers only. `d` is at most 4 MiB. The server numbers it, adds it to the room's log and sends it to every connection, the sender included: the echo is how the sender learns the order. |
| `{"t":"cp","rev":"...","seq":N}` | A checkpoint: a writer saved the file as revision `rev` (at most 256 characters), containing every edit up to and including `N`. Accepted from writers when `N` is after the current checkpoint and at most the last sequence number. The log then drops the edits up to `N`, and everyone, the sender included, gets the checkpoint. |
| `{"t":"p","d":"..."}` | Presence, such as cursor positions: up to 64 KiB, from anyone, sent to the other connections only. Not numbered or logged. |

From the server:

| Frame | Meaning |
|---|---|
| `{"t":"welcome","you":ID,"write":bool,"members":[...],"cp":{"rev":"...","seq":N},"log":[...],"seq":N}` | The first frame. `members` lists every connection, this one included, as `{"id":ID,"user":"<user ID>","name":"...","write":bool}`. `cp` is the last checkpoint (`""` and 0 when there is none), `log` the edits after it in order, as `{"seq":N,"from":ID,"d":"..."}`, and `seq` the last sequence number. |
| `{"t":"m","seq":N,"from":ID,"d":"..."}` | An edit. |
| `{"t":"cp","rev":"...","seq":N}` | A checkpoint. |
| `{"t":"p","from":ID,"d":"..."}` | Presence. |
| `{"t":"join","member":{...}}` | Someone connected. |
| `{"t":"leave","id":ID}` | Someone disconnected. |
| `{"t":"error","code":"..."}` | A frame was refused; the connection stays open. |

Error codes: `read-only` (an edit from a viewer), `too-large` (`d` over its limit), `log-full` (the log holds 64 MiB or 20000 edits, or the logs of all rooms on the server together hold 512 MiB: save a checkpoint), `bad-checkpoint` (a checkpoint from a viewer, out of range, or with an empty or too long revision), `bad-message` (anything else, such as invalid JSON, an unknown type, a missing field or a binary frame).

The server pings each connection to keep it alive. A connection that does not read fast enough is closed; it reconnects and catches up from the welcome.

A new editor starts from the revision the welcome's checkpoint names, or the file's latest revision when there is no checkpoint, applies the edits in `log`, then every edit after that in sequence order.

## Code

`internal/server/office.go` (routes, token) and `internal/officerelay` (the rooms and the token format). Tests: `internal/server/office_test.go` and `internal/officerelay/hub_test.go`.
