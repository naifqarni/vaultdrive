# Audit log integrity

An organization's audit log (the Activity monitor in the Account app, and
`audit_events` in the database) is a hash chain, so an administrator or an
outside auditor can show that no event was changed, removed or added out of
turn since it was recorded.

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

## Checking it

`GET /account/organization/events/integrity` (organization administrators):

```json
{"Integrity": {"Intact": true, "Events": 1842, "LegacyEvents": 0, "FirstSeq": 1,
  "LastSeq": 1842, "HeadHash": "8ab8…", "CheckedAt": 1796950095}}
```

When it is not intact, `ProblemSeq` names the first event that does not
check and `Problem` says why: changed after it was recorded, missing, linked
to the wrong event, or the newest events are missing.

## Downloading it for an auditor

`GET /account/organization/events/export/organization?Format=jsonl` returns
one JSON object per line with every hashed field (`Seq`, `Tenant`, `Time`,
`ActorUser`, `ActorSession`, `Action`, `Target`, `IP`, `RequestID`,
`PrevHash`, `Hash`) plus the readable `EventName`, oldest first, and a last
line `{"Head": {...}}`. `StartTime` and `EndTime` narrow it; the first line of
a narrowed download links to an event outside it, and one narrowed with
`EndTime` ends before the head, so only its events are checked. Without `Format` the
download is the CSV the Account app offers. Every download is itself recorded
as `organization.audit_export`.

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

- A changed, removed or reordered event in the middle of the log, and removed
  newest events, show in the check.
- Someone who can write to the database can rebuild the whole chain and the
  head. That is caught only against a head recorded outside the server: save
  `HeadHash` and `LastSeq` from time to time (a monthly download kept by the
  organization is enough), and a later chain must contain that hash at that
  number.
- Retention removes the oldest events (after the server's retention, or the
  organization's own, docs/retention.md); the check then starts at the first
  event kept, linked to the stored hash of the last one removed.
