#!/bin/sh
# Backs up the chat server (Conversations) while it runs:
#   synapse.dump   the Synapse database (pg_dump custom format, one snapshot)
#   data.tar       data/: homeserver.yaml, signing.key, bot-token, media/
#   chat.env       .env (database password and the other secrets)
#   SHA256SUMS
# Run as root on the host from deploy/chat (or /opt/vaultdrive-chat):
#   ./scripts/backup.sh /srv/backups/chat/$(date -u +%Y%m%dT%H%M%SZ)
# Restore with ./scripts/restore.sh. The output is as private as the server.
# Drilled on ranlab.dev: docs/backup-drill.md.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
out=${1:?usage: backup.sh OUT_DIR}
cd "$here"
umask 077
mkdir -p "$out"
[ -z "$(ls -A "$out")" ] || { echo "backup.sh: $out is not empty" >&2; exit 1; }

# </dev/null: docker compose exec reads stdin, and would swallow the rest of
# this script when it is piped in (ssh host sh -s < backup.sh).
docker compose exec -T db pg_dump -U synapse -d synapse -Fc --no-owner < /dev/null > "$out/synapse.dump.tmp"
mv "$out/synapse.dump.tmp" "$out/synapse.dump"
# media/ only grows: a file written during the copy is either in the tar or
# newer than the dump, which does not name it.
tar -C "$here" -cf "$out/data.tar" data
cp .env "$out/chat.env"
(cd "$out" && sha256sum synapse.dump data.tar chat.env > SHA256SUMS)
du -sh "$out" | sed 's/^/backup.sh: /'
