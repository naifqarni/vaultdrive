# Allowed networks of an organization

An organization's administrator can limit where its people reach the server
from, for example to the office network and the VPN.

## What it covers

Once the list is on, these are refused from any address outside it:

- the password sign-in of a member, before any session is made;
- every signed-in request of a member of the organization, administrators
  included, from every client (web, desktop, mobile, Docs, office editing);
- block uploads and downloads made with a member's storage token, so a
  download link handed out inside the office does not work outside it.

Guests of the organization are left out unless `IncludeGuests` is 1, since
they work from their own networks. Public links are not covered: they carry
no account (turn them off with the sharing policy instead). Other
organizations and accounts on their own are not affected.

A refused request answers HTTP 403 with code 2011. Each refused account and
address is written to the organization's audit log as
`auth.network_refused`, at most once a minute.

## API

`GET /core/v4/organizations/networks` (organization administrators):

```json
{"Networks": {"Enabled": 1, "IncludeGuests": 0, "UpdateTime": 1796950095,
  "YourIP": "198.51.100.20",
  "Networks": [{"CIDR": "198.51.100.0/24", "Label": "Head office"}, {"CIDR": "2001:db8::/48", "Label": "VPN"}]}}
```

`PUT /core/v4/organizations/networks` with `Enabled` (0 or 1),
`IncludeGuests` (0 or 1) and `Networks`. Each entry is a CIDR range or a
single address, IPv4 or IPv6, at most 100; ranges are stored masked
(`198.51.100.7/24` becomes `198.51.100.0/24`) and repeats are dropped. A range
that holds every address (`/0`) is refused. Changes are audited as
`organization.networks_change`.

The address used is the one the server sees, through its trusted proxies
(`VAULTDRIVE_TRUSTED_PROXIES`, by default loopback only; see
[deploy-behind-proxy.md](deploy-behind-proxy.md#client-addresses)). Behind a
proxy the server does not trust, every request seems to come from the proxy.
List only the proxies themselves: a client at an address listed as a proxy
can claim any address, and so pass the allow-list.

## Not locking yourself out

The server refuses to turn the list on when it leaves out the address the
administrator is saving it from (`YourIP`). If the organization still loses
access (a new office address, a VPN change), the server operator turns the
list off: on the organization's page of the admin panel, **Allowed networks**,
**Turn off allowed networks**. It asks for the operator's password and a new
authenticator code, and cannot be done with an API token
(`DELETE /api/organizations/<org-id>/networks` with `{"Password", "Code"}` from
a signed-in panel session). The list itself is kept, so an administrator can
fix it and turn it back on; until then the organization's people can sign in
from any network. The organization's administrators are emailed, and it is
audited as `operator.org_networks_off`. `GET` on the same path shows the list.

Before turning it off, check that the request really comes from the
organization (a call back to an administrator you know): an attacker outside
the allowed networks gains most from asking for it.

A change takes effect within ten seconds on every server node.
