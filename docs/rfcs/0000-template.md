# NNNN. Title

| | |
|---|---|
| Pull request | #… |
| Status | Draft / Under review / Accepted / Superseded by NNNN |
| Threat-model sections | e.g. 3.2, 5.2, 13.2 |

<!--
Copy to NNNN-short-title.md. Keep each section short. Write "None" with a
reason rather than leaving a section out. Small fixes to an existing check
may fill in only Summary, Attackers and Tests (the short form).
-->

## Summary

What changes, in two or three sentences, and what it protects.

## Motivation

The problem: a finding, a feature, a client requirement. Link the finding or
the issue. If it fixes a vulnerability, say how it was found and who could
exploit it before the fix.

## Design

How it works. Name the routes, tables, tokens and keys involved, and where the
check lives (handler, data layer, middleware, client). Say what the server
learns or stores that it did not before.

## Attackers

For each attacker in [threat-model.md](../threat-model.md), what they can do
with this change that they could not before, and what they can no longer do.
Skip rows that do not apply, but say which you considered.

| Attacker | Before | After |
|---|---|---|
| Malicious server | | |
| Operator | | |
| Keycloak administrator | | |
| Organization administrator | | |
| Removed member or leaver | | |
| Another tenant | | |
| Network attacker | | |
| Outsider (public link, guest, sign-up) | | |
| Session thief (stolen token or cookie) | | |

Then the questions a reviewer will ask:

- **Input**: which fields come from the client or another service, and how are
  they bounded and validated?
- **Authorization**: who may call it, and is the answer for "not allowed" the
  same as for "does not exist"?
- **Tenancy**: can an ID from another organization reach it?
- **Keys**: does the server now hand out, accept or trust a key or a piece of
  ciphertext? Who signed it, and does the client check that signature?
- **Revocation**: when access is taken away (removal, suspension, sign-out,
  password change), what still works and for how long?
- **Abuse**: rate limits, quotas and memory bounds.
- **Audit**: which audit event records it, with what actor?

## Alternatives

What else was considered and why it was not chosen.

## Compatibility

Effect on Proton's clients (web, Android, iOS, Windows, SDK) and on existing
data. Migrations, and what happens to rows made before the change.

## Tests

Contract tests that fail without the change, and any browser test in `e2e/`.
Name them.

## Threat model update

Which lines of `threat-model.md` this pull request changes, or "None".

## Review

Filled in after the independent security review: each finding, its severity,
and how it was fixed or why it was not.

| # | Finding | Severity | Resolution |
|---|---|---|---|
