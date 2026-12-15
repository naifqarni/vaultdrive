# SCIM: storage tiers and HR attributes

This page covers what an organization's identity provider can set beyond who
has an account. [admin.md](admin.md#user-provisioning-scim) covers turning
provisioning on and deactivating people.

## How it is split

The identity provider says **who** someone is and **which tier** they are on.
Drive says **what each tier means** and enforces it. This is how Google
Workspace, Dropbox and Box work too: storage is set in the product, per
organizational unit or group, and the directory only places people in those
groups. Drive does not accept a raw number of bytes from the provider, for
three reasons:

- **Checks.** A tier is checked against the organization's storage and the
  license when it is made and every time it is given out. A change that does
  not fit is refused whole, and the provider shows the refusal in its
  provisioning log.
- **Blast radius.** A typo in a directory attribute can at worst move people
  between tiers the administrators made. It cannot hand one person the whole
  pool, or give everyone zero.
- **Audit.** Making, resizing and removing tiers are changes in Drive, by a
  named administrator. They sit in the organization's tamper-evident audit
  log next to every change to a member's storage.

## Storage tiers

Owners make tiers in Drive, for example "Standard" with 50 GiB and "Power
users" with 1 TiB. Anyone who may see members can list them.

| Route | |
| --- | --- |
| `GET /core/v4/organizations/storage-tiers` | The tiers, their sizes, which is the default, and how many members are on each. |
| `POST /core/v4/organizations/storage-tiers` | `{"Name": "Standard", "MaxSpace": 53687091200, "Default": 0}`. Owners only. |
| `PUT /core/v4/organizations/storage-tiers/{name}` | `{"MaxSpace": …}` resizes everyone on the tier. `{"Default": 1}` makes it the default, `0` clears that. Owners only. |
| `DELETE /core/v4/organizations/storage-tiers/{name}` | Only for a tier that nobody is on, nobody is provisioned with, and that is not the default. Owners only. |

Rules:

- **Names** are 1 to 64 letters, digits, spaces, `-`, `_` or `.`, and are
  matched in any case. A name the provider sends that Drive does not have is
  refused with the list of tiers there are. Drive never guesses.
- **Which tier applies.** The tier on the member's SCIM entry wins. If there is
  none, the tier from the realm's storage group applies. If there is none of
  those either, the organization's **default** tier applies, but only to
  members who sign in through the provider. Members with a password keep the
  storage an administrator gave them.
- **Several realm groups.** Someone in several tier subgroups gets the largest
  of those tiers. This matches how Entra group-based licensing adds
  assignments together.
- **One source at a time.** While a tier sets a member's storage, changing it
  by hand in Drive, or in the operator console, is refused. Take the member
  off the tier in the provider first. A member who leaves every tier keeps the
  storage they had, and it can be set by hand again.
- **The owner** of the organization is never put on a tier by the provider. A
  broken provider must not be able to stop the owner's uploads, just as it
  cannot deactivate them.
- **Lowering never deletes.** A member over their new storage keeps every file
  and can still read, download, move and delete. Only new uploads are refused
  until they are under it again (the same as Dropbox's "stop syncing" and
  Google's limits). The audit event is marked `over_quota=1`.
- **Live.** The change reaches the member's open apps through the User event,
  with no sign-out.
- **Deactivation first.** A storage check never holds back a deactivation or a
  rename. A tier on an inactive entry is applied when the entry is activated
  again, and that activation is refused if the tier does not fit.
- **First sign-in.** A provisioned address gets its tier's storage, or the
  default tier's, when its account is made.

Audit events: `storage.tier_create`, `storage.tier_update`,
`storage.tier_delete` (by the administrator), `storage.tier_applied`,
`storage.tier_released` (per member, by the administrator, `scim` or `sso`),
and `scim.user_storage_tier` when the provider changes an entry's tier.

## SCIM attributes

| Attribute | Schema | Kept | Effect in Drive |
| --- | --- | --- | --- |
| `userName`, `active`, `name`, `displayName`, `externalId` | core | yes | as before (admin.md) |
| `title` | core | yes | none; read back to the provider |
| `employeeNumber`, `costCenter`, `organization`, `division`, `department`, `manager.value` | `urn:ietf:params:scim:schemas:extension:enterprise:2.0:User` | yes | none; read back to the provider |
| `storageTier` | `urn:ietf:params:scim:schemas:extension:vaultdrive:2.0:User` | yes | the member's storage tier |
| anything else (emails, phones, addresses, roles) | | no | accepted and dropped |

The extension is spelled under `urn:ietf:params:scim:schemas:extension`
because Microsoft Entra ID only maps custom attributes in that namespace.
`GET /scim/v2/Schemas` and `/ResourceTypes` describe both extensions.

Values are at most 255 characters. Control characters and text-direction
characters (bidi overrides and isolates) are refused, so a value cannot show
as something it is not. A body that names the same attribute twice is refused,
and `null` clears an attribute as `remove` does.

HR attributes are kept, but Drive grants nothing on them: a manager named by
the provider gets no access to anyone's files. Without them, providers that
compare what they read back with what they sent (Okta, for one) re-send them on
every cycle.

## Mapping it in your provider

### Keycloak (our single sign-on)

1. In the realm, make a top-level group, for example `drive-storage`, and one
   subgroup per tier, each named exactly like a tier in Drive (`Standard`,
   `Power users`).
2. In the operator console, on the organization's **Sign-in** section, enter
   `drive-storage` as the **Storage group**.
3. Put people in the subgroups. The sync, once a minute, moves them. Subgroups
   that name no tier are reported as the sync's error and change nothing. A
   storage group that suddenly answers with nobody is acted on only when the
   next sync says the same.

A customer's own Keycloak that provisions over SCIM (for example with a SCIM
client extension) maps a user attribute, such as `driveStorageTier`, to
`urn:ietf:params:scim:schemas:extension:vaultdrive:2.0:User:storageTier`.

### Microsoft Entra ID

1. In the app registration, add **app roles** named after the tiers
   (`Standard`, `Power users`), and assign users or groups to them in the
   enterprise app.
2. In **Provisioning, Mappings, Provision Microsoft Entra ID Users, Show
   advanced options, Edit attribute list**, add
   `urn:ietf:params:scim:schemas:extension:vaultdrive:2.0:User:storageTier`
   as a String.
3. Add a mapping of type **Expression**:
   `SingleAppRoleAssignment([appRoleAssignments])`, with that attribute as its
   target.
4. Optionally, map `department`, `manager` and `jobTitle` to the enterprise
   attributes and `title`. Entra sends these out of the box.

Entra applies a group's app role to its members, so the group decides the
tier, the way group-based licensing does.

### Okta

1. In the app's **Provisioning, To App**, open the **Profile Editor** and add
   an attribute `storageTier` (string, an enum of the tier names is best),
   with the external namespace
   `urn:ietf:params:scim:schemas:extension:vaultdrive:2.0:User`.
2. Assign the app to groups, and on each group assignment set `storageTier`.
   Okta's group priority decides which group wins for someone in several.
3. Okta sends the enterprise attributes it has mapped by default
   (department, manager and so on).

## Not done yet

- **SCIM Groups.** `GET /Groups` is still empty. Tiers come from a user
  attribute, which every major provider can fill from a group (see above).
  Pushing groups as such would also let teams come from Entra and Okta.
- **Manager as heir.** The manager is kept but not used. A later change could
  suggest the manager as the heir when a departed member's shares are handed
  over (share-succession.md), once it is clear how to stop a provider from
  naming itself heir.
- **Per-person sharing policy** (for example no public links for one group).
  Sharing policy stays organization-wide, set in Drive.
