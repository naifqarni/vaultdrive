# Seat licensing

vaultdrive can be sold by the seat, both as a hosted service (one server, many
paying organizations) and on-premises (one customer, one server, possibly with
no internet). A **license** is a small signed text file that says:

- who the customer is,
- what it covers: the **whole server** (on-premises) or **one organization**
  (hosted),
- how many **seats** (accounts) and how much **storage** may be shared out,
- which **features** are included (empty: all of them),
- when it **expires**, and how many **grace days** follow.

Licensing is off unless the server trusts a signing key. Without one, or for an
organization no license covers, the server behaves as before: the limits are
the operator's (`-plan-max-members`, `-org-quota-gb`, the panel's limits).

## Signing keys

Licenses are signed with Ed25519 and checked offline: the server needs no
network to verify one, so air-gapped installs work the same way.

```sh
vaultdrive license keygen -out vendor-signing.key   # prints the public key
```

Keep the private key offline (it never needs to be on a server). Then either:

- **Release builds**: put the public key into the binary, so that customers can
  only use licenses you signed:
  `go build -ldflags "-X github.com/naifqarni/vaultdrive/internal/license.BuiltinKeys=ed25519:..." ./cmd/vaultdrive`.
  Such a build ignores `-license-public-key`.
- **Builds from source**: set `VAULTDRIVE_LICENSE_PUBLIC_KEY=ed25519:...` (or
  `-license-public-key`). Several keys can be given, comma-separated, to rotate.

## Issuing a license

```sh
# On-premises: the whole server, 250 seats, 5 TiB, one year
vaultdrive license issue -key vendor-signing.key -customer "Ministry of X" \
  -seats 250 -storage-gb 5120 -days 365 -out ministry-x.license

# Hosted: one organization (its ID is in the admin panel), until a date
vaultdrive license issue -key vendor-signing.key -customer "Acme" -org <org ID> \
  -seats 40 -expires 2027-12-31 -grace-days 30 -features sso,scim -out acme.license

vaultdrive license verify -public-key ed25519:... acme.license
```

`-seats 0` and `-storage-gb 0` mean no limit; without `-expires` or `-days` the
license never expires. The file starts with readable `#` comment lines and ends
with the signed token; whitespace is ignored, so a mail client that wraps it does
no harm. Editing anything in it breaks the signature.

## Installing it

- In the admin panel: the **License** card on top, paste the file, **Install
  license**. A license replaces the one already installed for the same server or
  organization, so a renewal is just installing the new file.
- With `-license-file /path/to/file` (or `VAULTDRIVE_LICENSE_FILE`), installed at
  start-up. A file that does not verify stops the server from starting, so a
  typo does not go unnoticed. If a license issued later is already installed
  for the same scope (a renewal pasted in the panel), the file is skipped, so a
  restart never puts the old license back.
- With the API: `PUT /api/license` with `{"License": "<file text>"}` (see
  [admin.md](admin.md#api)).

The comment lines at the top of a file are not signed, so a file whose summary
does not match what is signed is refused: nobody is shown seats or dates the
license does not grant. A bare token, without comments, installs as well.

An organization's administrators read the license that covers them with
`GET /core/v4/organizations/license`: their organization's own in full, or for
a server license only its state, expiry, grace and features (its usage counts
the whole server). `License` is `null` when nothing covers them.

Installed licenses are stored in the database and verified again whenever they
are read; every node of a cluster picks up a new one within 30 seconds.

## What a license enforces

**Seats.** A server license counts every account on the server except guests
(other organizations' users invited to a share). An organization license counts
the organization's users, invited ones included, and caps the organization's
member limit (the Account app shows it as the organization's users). A seat is
checked wherever an account can appear:

- an organization admin adding or inviting a user,
- a first single sign-on that creates the account,
- a SCIM provider provisioning an active user, or reactivating one: a provisioned
  user holds a seat from then on, so their first sign-in cannot fail for want of
  one; deactivating a provisioned user who never signed in frees it,
- sign-up, and the operator creating an organization (server licenses).

Suspended users still hold their seat; delete them to free it.

**Storage.** The storage shared out (users' quotas and shared drives) cannot go
over the license's: an organization license caps the organization's pool, a
server license the sum over the server.

**Features.** A license that lists features turns the others' set-up off. Today
these are `sso` (the operator configuring an identity provider) and `scim`
(an organization turning on provisioning). What is already set up keeps working.

## Expiry: grace, then read-only

1. Until it expires, everything works.
2. For the **grace days** after expiry (30 unless the license says otherwise)
   everything still works; the panel shows the license as expired and when it
   turns read-only.
3. Then the server or organization is **read-only**. Everyone can still sign in,
   open, preview, download, share and delete their files, export them, and move
   them elsewhere: data is never locked away. What stops is anything that adds:
   new files, folders, versions and uploads (refused with code 2011 and a
   message to renew, so the apps do not offer to buy storage), new users, and
   more storage. Turning on SCIM provisioning needs the `scim` feature whether it
   is set up (`POST`) or switched back on (`PUT` with `State` 1).

Installing a renewal lifts read-only at once.

A license that is removed leaves its server or organization unlicensed, which
means back to the operator's own limits.
