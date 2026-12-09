# Architecture

## What the clients expect

The open-source Drive clients talk to one JSON API over HTTPS. Every response is a JSON object with a numeric `Code` (1000 for success, 1001 for a batch of per-item results). Errors use HTTP 422 with a `Code`, an `Error` text and sometimes `Details`. A session is identified by two headers: `x-pm-uid` and `Authorization: Bearer <access token>`.

The API has two parts:

- **Account** (`/core/v4/...`, `/auth/v4/...`): SRP login, token refresh, the user's keys, addresses and key salts, and public keys of other users.
- **Drive** (`/drive/...`): volumes, shares, links (files and folders), revisions, blocks, trash, sharing and events.

File data does not go through the JSON API. The server hands out a URL and a one-time token per block, and the client sends or fetches the encrypted block there with a `pm-storage-token` header.

## The encryption model, from the server's side

All of this is done by the client. The server stores the results as opaque text.

| Thing | Encrypted with | Stored by the server |
|---|---|---|
| Login password | never sent (SRP) | SRP salt and verifier |
| User key | passphrase derived from the password with bcrypt and a key salt | locked private key, key salt |
| Address key | random token, itself encrypted to the user key | locked private key, encrypted token, token signature |
| Share key | passphrase encrypted to the address key | locked key, encrypted passphrase, signature |
| Node key (each file and folder) | passphrase encrypted to the parent node key (the share key for the root) | locked key, encrypted passphrase, signature |
| Name | parent node key | ciphertext, plus an HMAC of the name ("hash") used to detect duplicates |
| Folder hash key | the folder's node key | ciphertext |
| File content key | the file's node key | the content key packet |
| File blocks | content key | ciphertext blocks, SHA-256 of each |
| Extended attributes (size, times) | node key | ciphertext |

The one check the server makes on file data is the block verifier: the client XORs the last 32 bytes of the content key packet with the first 32 bytes of each encrypted block and sends the result. A match shows the block was produced for this file. The server learns nothing from it.

Unmodified clients verify the SRP modulus against a signature key that is compiled into them, so the server serves the same publicly known signed modulus that the upstream service does.

## How the server is built

- One Go binary, standard library HTTP router, no framework.
- **SQLite** (pure Go driver) for all metadata, in `data/drive.db`, or optionally **Postgres** (see [storage](storage.md)).
- **Files on disk** for blocks, in `data/blocks/`, one file per block, or optionally any **S3-compatible** bucket (`internal/blobstore`).
- Storage tokens are an expiry time plus an HMAC, so no token table is needed.
- Sessions store only hashes of the access and refresh tokens.
- Each volume has an append-only event log. Clients poll it to learn what changed.

### Data model

`users`, `user_keys`, `addresses`, `address_keys`, `sessions` hold accounts. `volumes` and `shares` hold the entry points into a tree. `links` holds every file and folder with its encrypted metadata and a state (draft, active, trashed). `revisions` holds the versions of a file, `blocks` holds the content blocks and thumbnails of a revision, and `events` is the change log.

### Upload, step by step

1. `POST /drive/v2/volumes/{v}/files` creates a draft link and a draft revision.
2. `GET .../verification` returns the verification code.
3. `POST /drive/blocks` registers block indexes and returns an upload URL and token for each.
4. The client posts each encrypted block to its URL.
5. `PUT .../revisions/{r}` commits: the revision becomes active and the file appears in its folder.

Small files can do all of this in one multipart request (`.../files/small`).

## Access control

Today only the owner of a volume can reach anything in it. Sharing between users and public links will add memberships and public sessions; see the roadmap.
