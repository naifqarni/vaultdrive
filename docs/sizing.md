# Sizing

How big a machine vaultdrive needs, from the load tests in [performance.md](performance.md)
and the on-premises bundle's own footprint. vaultdrive runs as **one server process**
(docs/architecture.md, "Stateless API nodes": sign-in challenges, rate limits and Docs rooms
are kept in memory), so it grows by giving that machine more CPU, memory and disk, by giving
PostgreSQL a machine of its own, and by moving blocks to S3-compatible storage.

## What uses what

- **CPU** goes to sign-ins (SRP), folder listings and event polls. Encryption happens in
  the browsers and apps, never on the server, so uploads and downloads cost the server
  little CPU: they are disk and network bound.
- **Memory**: the server idles at about 30 to 60 MB and stays under 500 MB in the load
  tests; Caddy with the web apps takes 30 to 100 MB. The rest of the machine's memory is
  Postgres in the stack (its shared buffers and the page cache that keeps its tables and
  recent blocks fast); plan at least 1 GB for it.
- **Disk** holds the encrypted blocks (about the size of the files people store, plus 1 to
  2% for encryption and thumbnails), the metadata database (typically under 1% of the
  blocks), versions (Drive keeps old revisions until they are deleted), the trash, and
  backups if they stay on the machine.
- **Network**: one person uploading or downloading at full speed takes 20 to 30 MiB/s
  (performance.md, "Uploads").

One organization's busiest hour, measured (performance.md, "A first customer's
organization"): everyone with Drive and Calendar open and polling, everyone signing in within
15 minutes, 30% working (folders, uploads and downloads of 1 to 50 MiB, the Calendar week, sharing,
the search index), 10% editing in Docs. On two cores, with Postgres on the same two:

| People | Requests/s | vaultdrive CPU | Memory (RSS) | Slowest metadata p95 | Data written in that hour |
|---:|---:|---:|---:|---:|---:|
| 300 | 50 | 10% of a core | 80 to 90 MB | 21 ms | about 2 GB |
| 1,000 | 170 | 25 to 30% of a core | 95 to 110 MB | 24 ms | 8 to 10 GB |
| 4,000 | 660 | one core | 100 MB | 227 ms (Postgres), 68 ms (SQLite): the Calendar week, four requests | |
| 10,000 | 1,150 | two cores, saturated | 180 MB | over 1 s: past the knee | |

Disk traffic at 1,000 people is a few MB/s and well under 100 operations a second, so any SSD
is enough; the data written is the uploads themselves. Postgres held at most 17 connections (the
pool's 16 and one more).

## Recommended machines

"Users" are accounts that use Drive during a working day. Storage is the files they keep,
the most important number to get right: measure it on the system you are replacing.

| Users | CPU | Memory | Metadata | Blocks | Disk | Notes |
|---|---|---|---|---|---|---|
| up to 50 (pilot) | 2 vCPU | 4 GB | PostgreSQL in the stack | local disk, SSD | SSD | the minimum `install.sh` accepts is 2 GB of memory and 10 GB of disk |
| 50 to 500, e.g. **300** | **4 vCPU** | **8 GB** | **PostgreSQL in the stack**, 2 GB of the 8 | local SSD | SSD, 1,000 IOPS and 50 MB/s sustained or more | the default bundle. 300 people at their busiest use a tenth of one core; the rest is headroom for sign-in rushes, backups and the web build |
| 500 to 2,000, e.g. **1,000** | **8 vCPU** | **16 GB** | **PostgreSQL** (in the stack, or your own), 4 GB of the 16 | local SSD or S3-compatible | SSD, 3,000 IOPS and 125 MB/s or more (a cloud volume's baseline) | 1,000 people need a third of a core. The rest is headroom for sign-in rushes, backups and the web build |
| 2,000 to 10,000 | 16 vCPU | 32 GB | PostgreSQL on its own machine (4 vCPU, 16 GB, SSD) | S3-compatible (MinIO, Ceph) | | separate the database first; connect directly or through a session-mode pooler, never transaction mode (storage.md, "Connection poolers"). Above 3,000 people in one organization, raise `VAULTDRIVE_TENANT_RATE_LIMIT` (below) |
| over 10,000 | | | | | | talk to us: this needs the horizontal scaling steps in architecture.md |

The headroom is deliberate. The measured load is a fraction of these machines, but sign-in
rushes, a backup or restore running during working hours, many large uploads at once, and an
office that arrives at 9:00 sharp all arrive together. With 4 vCPU, the 300-person server stays
under its service levels with ten times its people.

Disk: plan for **1.3 times the data you expect in the first year** for blocks (versions and
trash), plus the same again on another machine for backups. Use SSDs for the metadata
database in every row; blocks can live on slower disks or object storage.


## Settings a company needs

- **Staff behind one public address.** If people reach a hosted server from an office through NAT,
  a proxy or a VPN, the per-address limits treat the whole office as one person: in the load
  test, 225 of 291 morning sign-ins from one address were refused. List each such address with
  the number of people behind it in `VAULTDRIVE_SHARED_ADDRESSES`, e.g. `203.0.113.7=400`
  (pull request 353, waiting for its security review). Until that is released, set
  `VAULTDRIVE_RATE_LIMIT` to twice the number of people behind the busiest address (600 for
  300 people); this raises the limit for every address. A server on the organization's own
  network, where every person has their own address, needs nothing.
- **Organizations above about 3,000 people.** `VAULTDRIVE_TENANT_RATE_LIMIT` (30,000 requests a
  minute per organization on one node) is reached at about 3,000 people working at once
  (166 requests a second per 1,000). For a larger organization, or a server that only hosts
  one organization, set it to 15 times its headcount, or `-1`.
- **Network.** 1,000 people at their busiest moved about 3 MiB/s up and 6 MiB/s down. One
  person at full speed takes 20 to 30 MiB/s, so a 1 Gbit/s link keeps large downloads fast.

## Monitoring

The optional monitoring stack (`deploy/monitoring`, [monitoring.md](monitoring.md)) adds
about 600 MB of memory limits (Prometheus, Alertmanager, Grafana, exporters) and 2 GB of
disk for 30 days of metrics. Its alerts fire when the server's memory or the disk runs
short, which is the signal to move up a row.
