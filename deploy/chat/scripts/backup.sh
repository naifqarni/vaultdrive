#!/bin/sh
# Backs up the chat server (Conversations) while it runs:
#   synapse.dump   the Synapse database (pg_dump custom format, one snapshot)
#   data.tar       data/: homeserver.yaml, signing.key, bot-token, media/
#   chat.env       .env (database password and the other secrets)
#   SHA256SUMS
# Run on the host from deploy/chat (or /opt/vaultdrive-chat):
#   ./scripts/backup.sh /srv/backups/chat/$(date -u +%Y%m%dT%H%M%SZ)
# Restore with ./scripts/restore.sh. The output is as private as the server.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
out=${1:?usage: backup.sh OUT_DIR}
cd "$here"
umask 077
mkdir -p "$out"
[ -z "$(ls -A "$out")" ] || { echo "backup.sh: $out is not empty" >&2; exit 1; }

docker compose exec -T db pg_dump -U synapse -d synapse -Fc --no-owner > "$out/synapse.dump.tmp"
mv "$out/synapse.dump.tmp" "$out/synapse.dump"
# media/ only grows: a file written during the copy is either in the tar or
# newer than the dump, which does not name it.
tar -C "$here" -cf "$out/data.tar" data
cp .env "$out/chat.env"
(cd "$out" && sha256sum synapse.dump data.tar chat.env > SHA256SUMS)
du -sh "$out" | sed 's/^/backup.sh: /'
