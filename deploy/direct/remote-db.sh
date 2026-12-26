# The database steps of remote-golive.sh and remote-rollback.sh, sourced by both (deploy.sh puts
# it beside them as db.sh). Two kinds of database:
#
#   SQLite    VAULTDRIVE_DB empty in vaultdrive.env: DATA/drive.db with its -wal and -shm files,
#             copied as files.
#   Postgres  VAULTDRIVE_DB=postgres://<owner>@<service>:5432/<database>: the stack's postgres
#             service (VD_PG_SERVICE, default postgres); any other host is refused, since the copy
#             is taken inside that container. Copied with pg_dump -Fc as its superuser and put back
#             as the database's owner, both over the container's own socket, so no password is
#             ever needed, passed or written. The address itself is never printed.
#
# Where copies go: SQLite copies are <name>.db in the data volume ($VOL/migration-backups/).
# Postgres copies are <name>.pgdump in $PG_COPIES, a root-only folder outside every volume the
# server mounts, so the server can neither read a copy nor change one before it is restored.
# A copy's kind is its file ending. Needs VOL, ROOT, R and DB_OWNER from the script that sources it.
PG_SERVICE="${VD_PG_SERVICE:-postgres}" PG_SUPER="${VD_PG_SUPERUSER:-postgres}"
PG_COPIES="${VD_PG_COPIES:-$ROOT/vaultdrive-db-copies}"
pgx() { docker compose exec -T "$PG_SERVICE" "$@"; } # stdin passes through, unlike compose()

# db_detect: sets DB_KIND (sqlite or postgres) and, for Postgres, PG_DB and PG_OWNER.
db_detect() {
    local url rest auth hostpath hostport path
    url="$(sed -n 's/^[[:space:]]*VAULTDRIVE_DB=//p' "$R/vaultdrive.env" | tail -n 1)"
    url="${url%\"}" url="${url#\"}"; url="${url%\'}" url="${url#\'}"
    case "$url" in
    "") DB_KIND=sqlite PG_DB="" PG_OWNER=""; return 0 ;;
    postgres://* | postgresql://*) ;;
    *) echo "VAULTDRIVE_DB in vaultdrive.env is neither empty nor a postgres:// address: stopping"; return 1 ;;
    esac
    rest="${url#*://}" auth="" hostpath="$rest"
    case "$rest" in *@*) auth="${rest%%@*}" hostpath="${rest#*@}" ;; esac
    path=""; case "$hostpath" in */*) path="${hostpath#*/}" ;; esac
    hostport="${hostpath%%/*}"
    case "$hostport" in "$PG_SERVICE" | "$PG_SERVICE:5432") ;; *)
        echo "VAULTDRIVE_DB must point at the stack's own Postgres (host $PG_SERVICE, port 5432), where the copies are taken: stopping"
        return 1 ;;
    esac
    # pgx lets query parameters override the address (host=, dbname=, ...): allow only harmless ones.
    local kv q=""; case "$path" in *\?*) q="${path#*\?}" ;; esac
    for kv in ${q//&/ }; do
        case "${kv%%=*}" in sslmode | application_name | connect_timeout) ;; *)
            echo "VAULTDRIVE_DB may carry only sslmode, application_name and connect_timeout after ?: stopping"
            return 1 ;;
        esac
    done
    DB_KIND=postgres PG_OWNER="${auth%%:*}" PG_DB="${path%%\?*}"
    local re='^[a-z_][a-z0-9_]{0,62}$'
    [[ "$PG_OWNER" =~ $re ]] && [[ "$PG_DB" =~ $re ]] || {
        echo "VAULTDRIVE_DB must name its user and database (postgres://<user>@<host>/<database>), in lower-case letters, digits and _: stopping"
        return 1
    }
}

# db_ext: the file ending of a copy of this kind of database.
db_ext() { if [ "$DB_KIND" = postgres ]; then echo pgdump; else echo db; fi; }

# db_check: before anything live changes, that the database can be reached for a copy.
db_check() {
    [ "$DB_KIND" = postgres ] || return 0
    [ -n "$(docker compose ps -q --status running "$PG_SERVICE" </dev/null)" ] ||
        { echo "Postgres (service $PG_SERVICE) is not running in this stack: stopping"; return 1; }
    pgx psql -X -At -v ON_ERROR_STOP=1 -U "$PG_SUPER" -d "$PG_DB" -c 'SELECT 1' </dev/null >/dev/null ||
        { echo "cannot reach database $PG_DB in service $PG_SERVICE as $PG_SUPER: stopping"; return 1; }
}

# db_size_kib: how big the live database is, in KiB.
db_size_kib() {
    if [ "$DB_KIND" = postgres ]; then
        pgx psql -X -At -v ON_ERROR_STOP=1 -U "$PG_SUPER" -d "$PG_DB" \
            -c 'SELECT pg_database_size(current_database()) / 1024' </dev/null
    else
        local k=0 e s
        for e in "" -wal -shm; do
            [ ! -e "$VOL/drive.db$e" ] || { s=$(du -sk "$VOL/drive.db$e" | cut -f1); k=$((k + s)); }
        done
        echo "$k"
    fi
}

# db_path <name>: where the copy <name> of this kind of database is (or goes).
db_path() { if [ "$DB_KIND" = postgres ]; then echo "$PG_COPIES/$1.pgdump"; else echo "$VOL/$1.db"; fi; }

# db_copy <name>: copies the live database to $(db_path <name>). The server must be stopped.
# A Postgres copy is read back in full before it counts: a half-written dump is never left as one.
db_copy() {
    local f e
    f="$(db_path "$1")"
    if [ "$DB_KIND" = postgres ]; then
        mkdir -p -m 700 "$PG_COPIES" "${f%/*}" && chmod 700 "$PG_COPIES" "${f%/*}" || return 1
        (umask 077; pgx pg_dump -U "$PG_SUPER" -d "$PG_DB" -Fc </dev/null >"$f.part") ||
            { rm -f "$f.part"; echo "pg_dump of database $PG_DB failed"; return 1; }
        pgx pg_restore -f /dev/null <"$f.part" ||
            { rm -f "$f.part"; echo "the database copy $f.part cannot be read back"; return 1; }
        mv "$f.part" "$f"
    else
        for e in "" -wal -shm; do
            [ ! -e "$VOL/drive.db$e" ] || cp --preserve=mode,ownership "$VOL/drive.db$e" "$f$e" ||
                { echo "copying drive.db$e failed"; return 1; }
        done
    fi
}

# db_restore <copy> <keep>: puts the copy (its full path, with its ending) back as the live
# database and keeps the database it replaces as <keep> (a name for db_path). The server must be
# stopped. Postgres: the copy is checked, then turned into SQL, then the schema is dropped and the
# SQL run in one transaction as the database's owner (never the superuser), so a restore that
# fails leaves the database as it was. The SQL is written to the container's /tmp: room for it
# is counted in the free-space checks. Returns non-zero if any step fails.
db_restore() {
    local c="$1" keep="$2" e
    case "$c" in
    *.pgdump)
        [ "$DB_KIND" = postgres ] || { echo "$c is a Postgres copy but this server is on SQLite: stopping"; return 1; }
        [ -f "$c" ] || { echo "the database copy $c is gone: stopping"; return 1; }
        pgx pg_restore -f /dev/null <"$c" || { echo "the database copy $c cannot be read: stopping"; return 1; }
        db_copy "$keep" || { echo "could not keep the current database before the restore: stopping"; return 1; }
        pgx sh -ec 'f=$(mktemp); trap "rm -f \"\$f\"" EXIT; pg_restore -f "$f"
            psql -X -q -1 -v ON_ERROR_STOP=1 -U "$1" -d "$2" \
                -c "DROP SCHEMA public CASCADE; CREATE SCHEMA public AUTHORIZATION \"$1\";" -f "$f" >/dev/null' \
            sh "$PG_OWNER" "$PG_DB" <"$c"
        ;;
    *.db)
        [ "$DB_KIND" = sqlite ] || { echo "$c is a SQLite copy but this server is on Postgres: stopping"; return 1; }
        [ -f "$c" ] || { echo "the database copy $c is gone: stopping"; return 1; }
        # The copy is copied in beside the live files first, so a failed cp changes nothing.
        local k; k="$(db_path "$keep")"
        for e in "" -wal -shm; do
            rm -f "$VOL/drive.db.restoring$e"
            [ ! -e "$c$e" ] || cp --preserve=mode,ownership "$c$e" "$VOL/drive.db.restoring$e" ||
                { rm -f "$VOL"/drive.db.restoring*; return 1; }
        done
        for e in "" -wal -shm; do
            [ ! -e "$VOL/drive.db$e" ] || mv "$VOL/drive.db$e" "$k$e" || return 1
            [ ! -e "$VOL/drive.db.restoring$e" ] || mv "$VOL/drive.db.restoring$e" "$VOL/drive.db$e" || return 1
        done
        ;;
    *) echo "$c is not a database copy: stopping"; return 1 ;;
    esac
}
