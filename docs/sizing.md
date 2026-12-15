# Sizing

How big a machine vaultdrive needs, from the load tests in [performance.md](performance.md)
and the on-premises bundle's own footprint. vaultdrive runs as **one server process**
(docs/architecture.md, "Stateless API nodes": sign-in challenges, rate limits and Docs rooms
are kept in memory), so it grows by giving that machine more CPU, memory and disk, and by
moving metadata to PostgreSQL and blocks to S3-compatible storage.

## What uses what

- **CPU** goes to sign-ins (SRP), folder listings and event polls. Encryption happens in
  the browsers and apps, never on the server, so uploads and downloads cost the server
  little CPU: they are disk and network bound.
- **Memory**: the server idles at about 30 to 60 MB and stays under 500 MB in the load
  tests; Caddy with the web apps takes 30 to 100 MB. The rest of the machine's memory is
  the page cache that keeps SQLite and recent blocks fast.
- **Disk** holds the encrypted blocks (about the size of the files people store, plus 1 to
  2% for encryption and thumbnails), the metadata database (typically under 1% of the
  blocks), versions (Drive keeps old revisions until they are deleted), the trash, and
  backups if they stay on the machine.
- **Network**: one person uploading or downloading at full speed takes 20 to 30 MiB/s
  (performance.md, "Uploads").

A signed-in client polls about twice every 30 seconds. One 4-core node sustained 1,690
requests per second of the web client's mix on SQLite and 2,700 on PostgreSQL, which is
about 25,000 signed-in clients for polling alone; folder listings, uploads and sign-ins at
the start of the working day are what set the real limit, hence the headroom below.

## Recommended machines

"Users" are accounts that use Drive during a working day. Storage is the files they keep,
the most important number to get right: measure it on the system you are replacing.

| Users | CPU | Memory | Metadata | Blocks | Notes |
|---|---|---|---|---|---|
| up to 50 (pilot) | 2 vCPU | 4 GB | SQLite | local disk, SSD | the minimum `install.sh` accepts is 2 GB of memory and 10 GB of disk |
| 50 to 500 | 4 vCPU | 8 GB | SQLite | local SSD | the default bundle |
| 500 to 2,000 | 8 vCPU | 16 GB | PostgreSQL (`--postgres`, or your own) | local SSD or S3-compatible | PostgreSQL on the same machine is fine; give it 4 GB of the 16 |
| 2,000 to 10,000 | 16 vCPU | 32 GB | PostgreSQL on its own machine (4 vCPU, 16 GB, SSD) | S3-compatible (MinIO, Ceph) | separate the database first; put PgBouncer in transaction mode in front of it |
| over 10,000 | | | | | talk to us: this needs the horizontal scaling steps in architecture.md |

Disk: plan for **1.3 times the data you expect in the first year** for blocks (versions and
trash), plus the same again on another machine for backups. Use SSDs for the metadata
database in every row; blocks can live on slower disks or object storage.

## Kubernetes

The Helm chart's defaults (`deploy/helm/vaultdrive/values.yaml`) suit the "50 to 500" row:
the server requests 250m CPU and 512 MiB and may use 2 GiB, the web pods 50m and 64 MiB each.
Raise `server.resources` with the table above, and `persistence.size` with the expected
data. The server runs as one replica; the web pods can scale freely.

## Monitoring

The optional monitoring stack (`deploy/monitoring`, [monitoring.md](monitoring.md)) adds
about 600 MB of memory limits (Prometheus, Alertmanager, Grafana, exporters) and 2 GB of
disk for 30 days of metrics. Its alerts fire when the server's memory or the disk runs
short, which is the signal to move up a row.
