# Moving from Nextcloud

An organization that runs Nextcloud today can move its people to vaultdrive one at a time. The Drive web app asks each person, the first time they open it, whether they want to bring their files over. They type in their Nextcloud address (the page remembers it on the device, and the operator can pre-fill it). If they say yes, the browser signs in to Nextcloud, copies every file and folder straight into My files, in the same folders as before (a folder already there of the same name is merged into), encrypting each file and name on the device as any upload is, and shares the copies again the way they were shared in Nextcloud.

Proton's apps have nothing like it, so this is a vaultdrive addition: a few routes on the server (`internal/server/nextcloud.go`) and one page in the Drive web app (`web/nextcloud`, added by `web/scripts/nextcloud-migration.mjs`). Other clients are unaffected.

## Settings

It works with no setting: each person types their Nextcloud address. Optional settings:

```sh
VAULTDRIVE_NEXTCLOUD_URL=https://cloud.example.com     # pre-fills the address
VAULTDRIVE_NEXTCLOUD_UPSTREAMS=cloud.example.com=http://nextcloud-app   # see below
VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE=1                   # allow typed addresses on a private network
VAULTDRIVE_NEXTCLOUD_DEMO_LOGIN=demo                   # a demo account shown on the welcome, see below
VAULTDRIVE_NEXTCLOUD_DEMO_PASSWORD=...
```

**A demo account.** To show the move off, set both `VAULTDRIVE_NEXTCLOUD_DEMO_LOGIN` and `VAULTDRIVE_NEXTCLOUD_DEMO_PASSWORD` to an account on the old Nextcloud. The welcome and the sign-in page then show them, with copy buttons, so anyone can try the move with it. They are handed to every signed-in person (in `GET /drive/v2/migration/nextcloud` as `Demo`), guests included, so use a throwaway account on a demo server, never a real one.

**A Nextcloud only reachable over a VPN.** People reach it, the vaultdrive server doesn't. `VAULTDRIVE_NEXTCLOUD_UPSTREAMS` maps the host name people type to where the server reaches Nextcloud instead, such as its app container on a shared Docker network (`docker network connect <nextcloud-network> vaultdrive`). Requests for that host go to the upstream with the public name as the `Host` header, so Nextcloud recognizes itself and its sign-in window opens at the address people know. Comma-separate several `host=URL` pairs.

Nothing changes in Nextcloud. Nextcloud's Login Flow v2 and WebDAV are on by default. If Nextcloud signs in through single sign-on (Keycloak, for example), people sign in to it the same way during the move.

## Addresses typed in

The relay never becomes a way into the server's own network:

- **https only**, a host and an optional path; no user names, queries or fragments. A page of Nextcloud's pasted in (`.../index.php/apps/files`) is cut back to the address.
- **Public addresses only**, checked on the address actually connected to, after DNS resolution: loopback, private, link-local (169.254.x, cloud metadata), carrier-grade NAT and unspecified addresses are refused, so a name that resolves to an inside address gets nowhere. `VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE` lifts this for a LAN deployment.
- **Redirects are never followed**, so a public server can't send the relay inside.
- **It has to be Nextcloud**: `status.php` must answer as an installed Nextcloud before any sign-in is sent there.
- **Plain paths only**: the address's path may hold letters, digits and `- . _ ~ /`, so an escaped `?` or `#` can't cut the relayed path off and reach another page of the host.
- **Checked again before credentials go**: every relayed request to a typed-in server needs it to have answered as Nextcloud in the last hour.
- **The sign-in page on the same host**: a typed-in server's Login Flow address must be on its own host, and the window opens with no link back to the Drive tab.
- **Guests are refused** by every route, not only kept off the page.
- **Private networks, when allowed**, still exclude this machine, link-local (cloud metadata, including the AWS and Alibaba addresses outside it), "this network", unspecified addresses and ranges that embed another address (NAT64, 6to4, Teredo). Other addresses of the server host itself on the LAN are not refused; TLS certificate checks still apply.
- Mapped hosts (`VAULTDRIVE_NEXTCLOUD_UPSTREAMS`) and the operator's own `VAULTDRIVE_NEXTCLOUD_URL` skip the address check, being the operator's choice.

## What the person sees

The pages never name Nextcloud: people read "your old drive" and its address. To them it is the drive they used before, now upgraded to end-to-end encrypted storage.

1. **The welcome**, once the app is up and no other dialog is open, on servers whose operator named the old drive (`VAULTDRIVE_NEXTCLOUD_URL`); elsewhere nobody is asked unprompted and the page is opened from the sidebar: "Your drive is now end-to-end encrypted", what that means, then "Bring your files with you" from the old drive's address, and the demo account if one is set. The answers are "Move my files", "Not now" (asked again after a week) or "I had no old drive" (never asked again). A move that did not finish is offered again at the next visit. The page is in the sidebar ("Move from old drive") until the move is done, or they answered "I had no old drive"; it stays at `/migrate-nextcloud` for "Copy again", and "See the welcome again" on it shows the welcome again.
2. **The recovery phrase.** Someone without a recovery phrase is told to set one up first, with a link to it: their files are about to depend on keys only they hold. They can go on without one, after ticking "I'll do it later".
3. **Signing in to the old drive.** The operator's address is used as is ("Use another address" to change it), or they type theirs. On a computer a Nextcloud window opens by itself; on a phone, whose browser blocks such windows, they tap "Open the sign-in page". A Cancel button and a 15-minute limit end a sign-in left waiting, and one waiting when the phone reloads the page carries on. Then the Nextcloud window opens (Login Flow v2): they sign in as they always do and grant access, and the page carries on. Or they paste an app password they created in Nextcloud.
4. **Looking through the files**, a folder at a time, with a running count.
5. **Copying**, three files at a time. The page shows the files and bytes done, the time left (from the speed over the last 20 seconds), a progress bar, and a table of the files in flight and the last ones done, each with its status (Waiting, Encrypting, Done) and, for photos, a thumbnail made in the browser from the bytes on their way. A quiet note says that files are encrypted on this device and to keep the tab open; closing the tab while it runs asks first, and a closed tab carries on at the next visit. Pause stops it. Each file is retried three times; what still fails is listed with the reason and a "Try these again" button.
6. **Shares made again**, then a summary. The app password is deleted in Nextcloud at the end, so the move leaves no access behind. The summary ("Move complete") gives the files, folders, total size and shares made again.

## Encryption

The server never sees a file in the clear in a way it could keep. Nextcloud does not answer cross-origin requests, so the browser can't reach it directly: the server relays each request to the Nextcloud server and streams the answer back as it comes, storing nothing. The browser then encrypts the file and its name with the user's keys (the Drive SDK, as for any upload) and uploads it. The relay is a pass-through for what Nextcloud already held in the clear; what vaultdrive stores is ciphertext only, and the browser test checks that no stored file holds a copied file's text.

The server keeps, per user, the state of the move and the counts the browser reports (`nextcloud_migrations`): no paths, names or credentials. The Nextcloud credentials stay in the browser tab (sessionStorage) and travel with each relayed request in the `X-Nextcloud-Auth` header.

## Large files

A file of 16 MB or more is read from the old drive in 8 MB pieces (`Range`), each asked for only when the upload is ready for it. Uploading is usually slower than downloading. A whole-file download left open while the upload catches up stops being read: the browser's per-stream window fills and the connection sits idle, and proxies with an idle limit (nginx's `send_timeout`, 60 s by default) cut it, taking the HTTP/2 connection and every request on it down too. With pieces, no download is ever left waiting. A piece that fails is asked for again, up to three times.

## Resuming and copying again

Nothing is remembered about which files were copied. Each run walks the Nextcloud tree again and, for each file, looks in Drive: a file of the same name and size is skipped, a file of the same name and another size (changed in Nextcloud since) gets a new revision, and anything else is uploaded. An upload a closed tab left unfinished is replaced. So Stop and Continue, a closed tab, a lost connection and "Copy again" a week later all come down to the same thing, and copy only what is missing or changed.

## Shares

Shares are made again only on what this move copied in: a folder merged into one already in Drive, a file skipped as already there, and the root are never shared, and are listed instead. Before anything is shared the page lists what it will share, with whom, and asks ("Share again" or "Skip sharing").

| In Nextcloud | In vaultdrive |
|---|---|
| Shared with a user | Shared with the same person, by email address: Nextcloud's address for them. User names are not looked up among this server's accounts: the share list comes from a server the person chose, so that would turn any user name into an account's address. Viewer if they could only read, editor otherwise. They get the usual invitation. Someone with no email address in Nextcloud can't be found: listed apart, by name, under "People to share with again". |
| Shared by email | Shared with that address (an invitation to someone without an account). |
| Public link without a password | A new public link, view only, with the same expiry date, brought forward to 90 days from now if later (links here last at most 90 days). The address is new. |
| Public link with a password | Not made: Nextcloud keeps only a hash of the password, and the link must not become open to anyone. Listed, to make again by hand. |
| Group, circle, federated and other shares | Not made: share with a team instead. Listed. |

## Routes

All need a signed-in session. Relayed routes take the address in `X-Nextcloud-Server` (else the default) and the credentials in `X-Nextcloud-Auth: base64(login:app-password)`.

| Route | What it does |
|---|---|
| `GET /drive/v2/migration/nextcloud` | The state: `Available`, `ServerURL`, `Prompt` (whether the app should ask now), `State` (`""`, `later`, `declined`, `in_progress`, `done`) and the counts. |
| `PUT /drive/v2/migration/nextcloud` | Records the answer (`State`) and the progress counts. |
| `POST .../server` | Checks that a Nextcloud answers at the address: its tidy `URL`, `Version`. |
| `POST .../login`, `POST .../login/poll` | Start Nextcloud's Login Flow v2 (`LoginURL`, `Token`) and ask whether it is done (`Done`, then `LoginName` and `AppPassword`, once). `LoginURL` is passed on only when it is an https address (http when the old drive itself is reached over http): the browser opens it, so a `javascript:` or `data:` address from a server someone was talked into typing in is refused (502). |
| `POST .../connect` | Checks the credentials; answers the Nextcloud user (`ID`, `DisplayName`, `Email`, `UsedSpace`). |
| `POST .../list` | One folder, one level down (`User`, `Path`): `Items` with `Path`, `Name`, `IsFolder`, `Size`, `ModifyTime`, `MIMEType`, `ETag`. |
| `GET .../file?User=&Path=` | One file, streamed; `Range` is passed on. |
| `POST .../shares` | What the user shared (`Shares`), with the email address to share with. |
| `POST .../disconnect` | Deletes the app password in Nextcloud. |

On the Nextcloud server the relay reaches only the user's own WebDAV folder: paths with `..` and user names with slashes are refused.

## Testing

`internal/server/nextcloud_test.go` covers the routes against a fake Nextcloud. `e2e/tests/nextcloud-migration.spec.ts` runs the whole move in the browser against a real, throwaway Nextcloud container: the welcome (with no mention of Nextcloud, and the demo account when `NC_DEMO_LOGIN` and `NC_DEMO_PASSWORD` match the server's settings), Login Flow v2, Stop and Continue, the tree and contents byte for byte (a 21 MiB file among them), the shares, a second run that skips everything, and a scan of the server's data for plain text. Its header says how to run it.
