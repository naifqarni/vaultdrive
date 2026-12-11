# Security RFCs

A pull request that touches security fills in an RFC before it merges. That
means anything in authentication, sessions, permissions, keys or encryption,
sharing and public links, organizations and tenancy, integrations with other
services (Keycloak, chat, mail, office, Nextcloud), or code that handles
untrusted input.

The RFC is how the independent security review starts: the reviewer reads it
next to the diff and [threat-model.md](../threat-model.md), and checks that the
change does what the RFC says and nothing the threat model forbids.

## How

1. Copy [0000-template.md](0000-template.md) to `NNNN-short-title.md`, where
   `NNNN` is the next free number (four digits, counting up from `0001`).
2. Fill it in. Short is fine; an empty section is not. Write "None" and why.
3. Commit it in the same pull request as the change, and link it from the
   pull request description.
4. If the change moves any line of the threat model (an attacker can do more
   or less, a gap opens or closes), update `threat-model.md` in the same pull
   request and say so in the RFC.
5. The review's findings are answered in the RFC's last section before merging:
   each fixed, or explained.

A small fix to an existing check (one handler, no new route, no new trust)
can use the template's short form: fill in Summary, Attackers and Tests only.

The format follows Parsec's `docs/rfcs`: one numbered Markdown file per
decision, kept in the repository after the change lands, so the reasoning
behind a security rule can be found later next to the code.
