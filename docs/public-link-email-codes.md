# Email codes on public links

A public link can be restricted to a list of email addresses. Someone who opens the link then
has to enter one of those addresses and a 6-digit code the server emails to it before the server
hands out anything about the link. A forwarded or leaked link does not open for someone who
cannot read one of the listed mailboxes, short of guessing a code: a 6-digit code allows 5 tries,
and each listed address gets at most 5 codes per 15 minutes per link, so a guesser gets about 25
tries per address per 15 minutes (roughly a 1 in 40,000 chance each time), and every code they
ask for is mailed to the real address. The limits slow guessing down; they do not make it
impossible.

This is a vaultdrive extension: Proton has no such feature, so no Proton client calls these
routes. vaultdrive's build of the Drive web app has the two pieces of UI
(`web/scripts/link-email-codes.mjs`); this page is the protocol, for any other client.

## What it protects, and what it does not

It is access control on top of the end-to-end encryption, not a replacement for it.

- The link's key travels only in the link (after the `#`) or in its custom password, as before.
  It never reaches the server, and neither email codes nor grants are related to it.
- Without a grant the server refuses `/info` and `/auth`, so a visitor gets neither the SRP
  challenge nor the encrypted share keys. The same holds for signed-in users who reach the link
  through its token routes (`GET /drive/urls/{token}`, `fetch_metadata`, `path`, bookmarks).
- A server operator could of course lift the check; the encryption still keeps the content from
  them. The check is for outsiders holding the link.

## Who passes

- A visitor with a grant for the link: a token obtained by verifying a code (below), sent in
  the header `x-vd-link-verification` or the cookie `vd-link-<token>`. A grant lasts as long as a
  link session (12 hours) and only for an address still on the list.
- A signed-in user one of whose own addresses is on the list, without a code.
- Whoever manages the share (its owner, or a member with admin rights).

Taking an address off the list voids its codes and grants and closes the link sessions opened
with it; restricting a link that was open closes the sessions opened before. Closed sessions
answer 2501, as after a password change. Deleting the link deletes its list.

## Routes

All bodies are JSON. Errors have the usual `{Code, Error}` shape.

### For the link's manager (signed in)

`GET /drive/urls/{token}/emails` returns `{Emails: [...], Available: bool}`. `Available` is false
when the server has no mail server set up; a link cannot be restricted then.

`PUT /drive/urls/{token}/emails` with `{Emails: [...]}` replaces the list (addresses are trimmed
and lower-cased, at most 50) and returns the same shape. `{Emails: []}` lifts the restriction.
Errors: 2001 for an invalid address, 2011 without a mail server, 2501 for a link the caller does
not manage.

### For visitors (no account needed)

`GET /drive/urls/{token}/email-code` returns `{EmailCodeRequired: bool, Verified: bool}` for this
caller (with its grant, if it sends one). A client calls it before `/info`.

`POST /drive/urls/{token}/email-code` with `{Email}` emails a code if the address is on the
list, and returns `{ExpiresIn: 600}`. It answers the same for an address that is not on the
list, so the list cannot be probed, but sends nothing. 2028 when too many codes were asked for.

`POST /drive/urls/{token}/email-code/verify` with `{Email, Code}` returns
`{VerificationToken, Email, ExpiresIn}` and sets the grant cookie (HttpOnly, SameSite=Strict).
A code works once. 2001 for a wrong or expired code, 2028 when the client address made too many
wrong guesses.

While a link is restricted and the caller has no grant, `GET /drive/urls/{token}/info` and
`POST /drive/urls/{token}/auth` answer 422 with code **200700** and
`Details: {EmailCodeRequired: true}`. A client that does not know the feature shows the message
("This link is restricted. Verify your email address to open it").

## A client's flow

1. `GET /drive/urls/{token}/email-code`. If `EmailCodeRequired` and not `Verified`, ask for an
   email address.
2. `POST .../email-code` with it, then ask for the code from the email.
3. `POST .../email-code/verify`. Keep `VerificationToken` and send it as
   `x-vd-link-verification` on `/info` and `/auth` (a browser on the same origin can rely on the
   cookie instead).
4. Continue with the link's normal SRP sign-in. The link session it gives needs no grant.

## Limits

| What | Limit |
|---|---|
| Code lifetime | 10 minutes |
| Wrong tries per code | 5, then the code is void |
| Codes per link and address | 5 per 15 minutes |
| Codes per client address | 20 per 15 minutes |
| Codes per link | 100 per 15 minutes |
| Wrong codes per client address | 30 per 15 minutes |
| Addresses per link | 50 |

The counters for sends are in memory, per node; the tries on a code are in the database, so
every node counts them. Codes are stored as an HMAC with the server secret, grants as a hash.

## Audit log

Each step goes into the audit log of the link owner's organization, with the share and link IDs:
`drive.public_link_emails_change` (the manager, with the number of addresses),
`drive.public_link_code_sent`, `drive.public_link_code_refused` (an address not on the list),
`drive.public_link_code_failed` and `drive.public_link_code_verified` (visitors, with the
address they typed and their IP address).

## Tests

`internal/server/public_email_test.go` covers every route and rule above.
`e2e/tests/link-email-codes.spec.ts` drives it through the web app: the owner restricts a link
in the sharing dialog, a visitor gets the code by email and opens the folder, and a second
visitor with the forwarded link is stopped.
