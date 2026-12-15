# Audit log integrity

An organization's audit log (the Activity monitor in the Account app, and
`audit_events` in the database) is a hash chain whose head the server signs
with a key kept outside the database, so an administrator or an outside
auditor can show that no event was changed, removed or added out of turn
since it was recorded, and someone who can only write to the database cannot
rebuild the chain unnoticed.

Code: `internal/auditchain` (the format and the checks, no database),
`internal/server/audit_chain.go` (chaining each event as it is written),
`audit_sign.go` (signing, the witness, checkpoints, the key),
`audit_verify.go` (the check, retention, the routes) and
`cmd/vaultdrive/audit.go` (`vaultdrive audit verify`).

## How it works

Every audit event of an organization gets the next number of that
organization's log (`seq`, from 1) and a hash:

```
hash = hex(SHA-256(F(version) F(prev_hash) F(seq) F(tenant) F(time) F(actor_user)
                   F(actor_session) F(action) F(target) F(client_ip) F(request_id)))
F(x) = decimal length of x in bytes, ":", x
version = "vaultdrive-audit-v1"
```

`prev_hash` is the hash of the event numbered `seq - 1` (empty for the first
event). `time` and `seq` are written in decimal. The length prefix keeps two
different events from producing the same input.

The server also keeps, per organization, the newest number and its hash (the
head), and the number and hash of the last event removed by retention, so the
oldest event still kept has something to link to.

Events recorded before this was added have `seq` 0. They were never sealed:
the check counts them as `LegacyEvents` and does not vouch for them.

## Signing

On its own a hash chain shows a changed event, but whoever can write to the
database can recompute every hash and the head. So the server also signs:

1. **A signed head.** Every two seconds the server looks at each chain that
   grew since it last signed it, and signs the new head (tenant, seq, hash,
   time) with its Ed25519 audit key (`signed_*` in `audit_chain_heads`).
2. **It signs only what it can vouch for.** Before signing, it checks the
   signature of the head it signed last, that the stored event at that
   number still has that hash, that the retention anchor is signed, that
   every event since then is present, linked and unchanged up to the new
   head, and that the chain has not gone back from the newest head this
   server has seen signed. That last fact is kept outside the database, in
   the *witness* (`DATA/audit-witness.log`, one `tenant seq hash time` line per
   signed head, written after the commit and compacted at start). Each server
   notes there the heads it signs and, every two seconds, the newer signed
   heads other servers sharing the database signed, once it has checked that
   the chain grew from the head it saw before (the event it saw is unchanged
   and every event after it links up to the new head). A fork signed by a
   server that never saw the newer history is refused, not adopted. A server
   whose witness cannot be written signs nothing until it can. A chain that fails
   any of this is not signed: the check shows its newer events as `Unsigned`
   and the server logs `audit chain: not signing; the chain was changed
   without the key` (and leaves that organization alone for a minute before
   looking again).
3. **Checkpoints.** Every hour (`-audit-checkpoint-interval`) the signed head
   of each chain that grew is copied to `audit_checkpoints`. A later chain
   must still pass through every checkpoint.
4. **Retention removes only what it verified.** The clean-up run first checks
   the chain and leaves one that does not verify alone. Which events have
   expired, and the hashes it signs, come from that verified read, never from
   the table while removing, so changing event times in the database cannot
   get recent events removed. It removes a whole prefix of the chain (up to
   the event before the first one that must still be kept), signs where the
   rest starts (the *anchor*: `pruned_seq`, `pruned_hash` and `anchor_*`), and
   adds an `audit.pruned` event ("Old events removed by retention") to the
   chain. Of the checkpoints below the anchor only the newest is kept. Since a
   head is signed seconds after its event is written, a checkpoint at or
   below the anchor signed more than an hour after the anchor's cutoff is
   reported as history cut off; retention itself never removes events up to
   such a checkpoint, so events signed late (a chain from before signing,
   signed at the upgrade) just wait longer to go.
5. **Chains from before signing** are adopted on the first run: verified
   whole and signed, together with an anchor left by earlier retention, unless
   this server's witness has seen that chain signed, or a signed checkpoint of
   it is kept. After its first pass a server notes the time in
   `DATA/audit-adopted` and from then on refuses an unsigned retention anchor
   instead of adopting it; a server that starts when chains are signed
   already closes adoption at once. The check reports an unsigned start as
   history cut off whenever any signature of that chain is known (kept,
   stored or witnessed) or adoption is closed, and an adoption signed more
   than an hour after this server closed adoption likewise.
   `VAULTDRIVE_AUDIT_ADOPT=1` opens it again for one start, for a database
   restored from before the upgrade.

The signed messages:

- Head and checkpoint: Ed25519 over the text
  `"vaultdrive audit checkpoint v1\ntenant T\nseq N\nhash H\ntime UNIX\n"`.
- Anchor: Ed25519 over
  `"vaultdrive audit prune v1\ntenant T\nthrough N\nhash H\ncutoff UNIX\ntime UNIX\n"`,
  where `H` is the hash of event `N`, the last one removed.
- Key ID: the first 16 hex digits of the SHA-256 of the 32-byte public key.

`TestEncodingIsStable` in `internal/auditchain` pins the event hash and these
messages; a change needs a new version string.

## Checking it

`GET /account/organization/events/integrity` (organization administrators,
own organization only):

```json
{"Integrity": {"Intact": true, "Events": 1842, "LegacyEvents": 0, "FirstSeq": 1,
  "LastSeq": 1842, "HeadHash": "8ab8…", "CheckedAt": 1796950095,
  "Problems": [], "Notes": [], "Unsigned": 0, "AttestedThrough": 1842,
  "SignedHead": {"Tenant": "…", "Seq": 1842, "Hash": "8ab8…", "Time": 1796950094,
    "KeyID": "3f0c…", "Signature": "…"},
  "Anchor": null, "PublicKey": "BASE64…", "KeyID": "3f0c…"}}
```

When it is not intact, `ProblemSeq` names the first event that does not
check and `Problem` says why: changed after it was recorded, missing, linked
to the wrong event, the newest events missing, a signature that does not
verify, a chain that went back from what the server signed. `Problems`
lists everything found; `Notes` what is worth knowing but not wrong, such as
events removed by retention. `Unsigned` counts the events after the signed
head (signed within seconds), and `AttestedThrough` is the newest event a
valid signature covers.

`POST /account/organization/events/integrity` with `{"Checkpoints": [...]}`
(at most 1000 signed heads the administrator kept) answers the same, holding
the chain to those too. It runs at most once every ten seconds per
organization (`429` otherwise). The plain check and the JSON-lines export are
rationed too: 30 at once per organization, then one every six seconds.
Checks run a few at a time on the server and one at a time per organization.

To keep the operator honest, an administrator saves `SignedHead` from time to
time and `PublicKey` once, somewhere the server cannot reach, and later has
the chain checked against them (POST), or checks the download themselves
(below). Two signed heads for the same event number with different hashes
prove a rewrite.

The operator checks every chain in the database with the key and the
witness in the data directory (the command only reads the key; it never
makes one):

```
vaultdrive audit verify [-data DIR] [-db URL] [-org TENANT] [-pubkey KEY] [-checkpoint FILE]...
```

With `-pubkey` it needs only the public key, not the key file. Without the
witness file in the data directory it says so: a log rolled back to an older
signed head is then caught only by kept signed heads.

Organizations named in the witness or in a kept signed head are checked even
if the database holds nothing of theirs, so an erased chain fails. A
`-checkpoint` file must be exactly a saved `SignedHead`; anything else is
refused rather than skipped. The command exits 1 when a log does not verify.

## Downloading it for an auditor

`GET /account/organization/events/export/organization?Format=jsonl` returns
one JSON object per line with every hashed field (`Seq`, `Tenant`, `Time`,
`ActorUser`, `ActorSession`, `Action`, `Target`, `IP`, `RequestID`,
`PrevHash`, `Hash`) plus the readable `EventName`, oldest first, and a last
line `{"Head": {...}}` with `Algorithm`, `Tenant`, `Seq`, `Hash`, `Intact`,
the signed head (`Signed`), the retention `Anchor`, every kept `Checkpoints`,
`PublicKey` and `KeyID`. `StartTime` and `EndTime` narrow it; the first line
of a narrowed download links to an event outside it, and one narrowed with
`EndTime` ends before the head; the head line then says `"Narrowed": true`
and `vaultdrive audit verify` checks the events in the range only, from the
first one's link on, and fails unless a signed head or checkpoint lies in the
range. Without `Format` the download is the CSV the Account
app offers. Every download is
itself recorded as `organization.audit_export`.

The whole download checks with the public key saved earlier (never the one in
the file being checked) and the signed heads kept:

```
vaultdrive audit verify -file organization-audit-log.jsonl \
    -pubkey 'BASE64KEY' -checkpoint head-2026-12-01.json -checkpoint head-2026-12-08.json
```

A check that needs nothing from the server:

```python
import hashlib, json, sys

def F(x): x = str(x).encode(); return str(len(x)).encode() + b":" + x

prev, seq = None, None
for line in open(sys.argv[1]):
    ev = json.loads(line)
    if "Head" in ev:
        # A download narrowed with EndTime stops before the newest event:
        # only a download that reaches the head can be checked against it.
        if ev["Head"]["Seq"] == seq:
            assert ev["Head"]["Hash"] == prev, "head does not match the last event"
        break
    if prev is not None:
        assert ev["PrevHash"] == prev and ev["Seq"] == seq + 1, f"break at {ev['Seq']}"
    h = hashlib.sha256(b"".join(F(v) for v in ["vaultdrive-audit-v1", ev["PrevHash"], ev["Seq"],
        ev["Tenant"], ev["Time"], ev["ActorUser"], ev["ActorSession"], ev["Action"],
        ev["Target"], ev["IP"], ev["RequestID"]])).hexdigest()
    assert h == ev["Hash"], f"event {ev['Seq']} was changed"
    prev, seq = ev["Hash"], ev["Seq"]
print("intact up to", seq)
```

## What it protects against, and what it does not

| Who | Can they change history unnoticed? |
|---|---|
| Someone with write access to the database only (SQL access, a separate Postgres host, an edited backup restored) | No. They cannot sign a head, checkpoint or anchor, the server will not sign on top of their changes, and the witness on the application host remembers how far each chain had got, so cutting events off the end, rolling back to an older signed head, or deleting a whole chain shows. What they can do: add well-formed events at the end in the second or two before the server signs the next head (as they could add rows to any table), and delete a chain on a server that never signed it (another server's witness, or a kept signed head, then shows it). |
| The operator, or anyone with the data directory (the key and the witness live there, and with SQLite the database too) | They can rewrite and re-sign the chain and doctor the witness. It will no longer pass through signed heads administrators kept. Events after an administrator's newest kept head are covered only by the server's own signatures, and the retention period is theirs to set. |
| Someone with write access to the database, through settings | The retention period an organization chose is stored in the database. Shortening it removes history through retention, signed and recorded as `audit.pruned` events in the chain, which is how it shows. |
| An organization administrator | Cannot change the log (no route writes to it), sees only their own organization's chain, and can run the check with kept heads at most every ten seconds. |

Retention removes the oldest events (after the server's retention, or the
organization's own, docs/retention.md); the check then starts at the first
event kept, linked to the signed anchor.

Limits worth knowing:

- The chain covers the hashed fields above. The Activity monitor also shows
  the actor's email and name and whether they were outside the organization,
  which a database trigger fills in from the account when the event is
  written; those display columns are not hashed. The JSON-lines download has
  the hashed `ActorUser`, which is what an investigation should rely on.
- Events from before the chain (`seq` 0) are not vouched for. The check fails
  if one is stored after the oldest chained event, or dated after it, since
  every event has been chained since the chain began. Events written outside
  the chain by the version before signing are below a watermark the upgrade
  records and are not flagged. This is a best effort: an event given a small
  free id and an early time passes, and is still not vouched for.
- A chain the signer refuses is left unsigned (it retries every minute) and
  the check reports why; its newer events stay unsigned until the operator
  repairs it or accepts a rollback.
- A server whose witness is empty or behind trusts the signed head it finds
  until it has seen one: servers that saw the newer history keep refusing a
  fork, and a signed head kept elsewhere still shows it.

## Operating the key

- The key is `DATA/audit-signing.key` (PEM PKCS #8, mode 0600), made on the
  first start, or the file named by `VAULTDRIVE_AUDIT_SIGNING_KEY`. A named
  file that is missing or unreadable stops the server rather than signing
  with a new key.
- `vaultdrive backup` copies the database and blocks, not this key. Back the
  key up separately and keep it away from database backups: a database
  backup together with the key could be rewritten and re-signed.
- The database records the public key that signs its chains (the first
  server to start records its own). A server with another key refuses to
  start, unless the recorded key is in its `VAULTDRIVE_AUDIT_TRUSTED_KEYS` (a
  rotation) or `VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY=1` is set (the old key was
  lost). So servers sharing one Postgres database must share the key.
- Each server keeps its own witness in its data directory, which must
  persist across restarts; a server with an empty one protects nothing
  until it signs again.
- Restoring an older database backup, or losing the last commits in a crash
  or a failover to a replica that was behind, rolls chains back. The witness
  reports it and the server stops signing those chains: that is the record
  working. To accept it for some organizations, start once with
  `VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK=TENANT:SEQ:HASH,...`, naming the head this
  server saw signed (its number and the first 12 hex digits of its hash); the
  server logs the setting ready to copy when it refuses the chain. Naming the
  head ties the acceptance to the rollback you looked at, so a setting left in
  place accepts nothing later. Every server sharing the database that saw the
  lost head needs it once. Each acceptance is recorded in
  that organization's log ("Lost events accepted by the server operator after
  a restore or crash"). Kept heads past the restored point still report the
  loss, as they should.
- To rotate: first list the new public key in `VAULTDRIVE_AUDIT_TRUSTED_KEYS`
  on every server and restart them, then give them the new key with the old
  public key in `VAULTDRIVE_AUDIT_TRUSTED_KEYS`, so old signatures still
  verify. `vaultdrive audit pubkey` prints a key file's public key. Take the
  old public key from the old key file or a copy kept outside, never from the
  database. If the key is lost, old signatures report "signed by key ...,
  which this verifier does not trust" until its public key is listed there.
- Upgrading from the version without signing is not a rolling restart: stop
  every server running the old version first. Its retention writes unsigned
  anchors and some of its writes are not chained; mixed with signing servers,
  those chains are refused and checks fail.
- The witness also counts as a checkpoint for retention: a removal past a
  head this server saw signed after the cutoff is reported as history cut
  off. A head signed long after its events (after a signing outage) that no
  kept checkpoint caught can, rarely, be removed by another server's
  retention and raise this on the server that saw it; the same
  `VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK` setting, which the server logs, accepts
  it after you have looked.
