# Contacts and teams

Drive's Contacts panel (the people icon on the right of the web app) and the share dialog's
people search work on this server, with two additions to what Proton offers.

## Your organization is in your contacts

Every enabled member of your organization is one of your contacts, without anyone adding them:
the panel lists them after your own contacts, and the share dialog finds them by name or address
as you type. The organization itself is a contact group named after it, holding everyone, so you
can share with the whole organization at once.

- They come from the account data the server already holds: the address's display name (or the
  account's), and the primary address. They are read-only.
- Only members of your own organization are listed, and only enabled members whose account is
  not suspended. Nobody outside the organization ever sees them. An account that is not in an
  organization with others has none.
- If you saved a colleague as one of your own contacts, they are listed once, as your contact.

Your own contacts work as in Proton: their cards are encrypted and signed by your apps; the
server only reads the clear name and addresses to list and search them.

## Contact groups and teams

Contact groups are made in the panel's Groups tab, as in Proton. A group is yours alone, unless
you tick **Share with members as a team** in it. It is then a team, after Nextcloud's Teams:

- Every member who is in your organization sees the team in their own Groups tab, with you and
  the other members of the organization in it, and can share with all of it from the share
  dialog. Addresses outside the organization stay in your view only.
- You manage the team; so does an administrator of the organization who is in it. For the other
  members it is read-only.
- Changes show up in the members' open apps right away (the core event stream tells them to
  reload their contacts and groups).

Sharing stays end-to-end encrypted. Choosing a team in the share dialog invites each of its
members, with the share's key encrypted to that member's own key, exactly as if you had typed
every address. The server never holds a key it could give out, so someone added to a team later
gets what is shared with the team from then on, not what was shared before.

What Nextcloud's Teams have that these don't (yet): moderator and admin roles inside a team,
teams that people can ask to join, teams within teams, and folders shared with a team as a whole.

## For developers

- Server: `internal/server/org_contacts.go` (organization contacts and group) and
  `internal/server/contact_groups.go` (groups, teams, events), on the routes the clients
  already call: `contacts/v4/contacts...` and `core/v4/labels...` (type 2).
- Web: `web/scripts/minimal.mjs` keeps the drawer's Contacts app, and `web/scripts/teams.mjs`
  adds the team checkbox to the group editor. Nothing else in the client changes.
- Browser test: `e2e/tests/contacts-teams.spec.ts`.
