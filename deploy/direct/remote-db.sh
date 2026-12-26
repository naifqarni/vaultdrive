# The database steps of remote-golive.sh and remote-rollback.sh, sourced by both (deploy.sh puts
# it beside them as db.sh). Two kinds of database:
#
#   SQLite    VAULTDRIVE_DB empty in vaultdrive.env: DATA/drive.db with its -wal and -shm files,
#             copied as files.
#   Postgres  VAULTDRIVE_DB=postgres://<owner>@<host>/<database>: the stack's postgres service
#             (VD_PG_SERVICE, default postgres). Copied with pg_dump -Fc and put back with
#             pg_restore, inside that container, as its superuser over the container's own socket,
#             so no password is ever needed, passed or written. The address itself is never printed.
#
# A copy's kind is its file name: migration-backups/<name>.db for SQLite, <name>.pgdump for
# Postgres. Needs VOL, R and DB_OWNER from the script that sources it.
PG_SERVICE="${VD_PG_SERVICE:-postgres}" PG_SUPER="${VD_PG_SUPERUSER:-postgres}"
pgx() { docker compose exec -T "$PG_SERVICE" "$@"; } # stdin passes through, unlike compose()

# db_detect: sets DB_KIND (sqlite or postgres) and, for Postgres, PG_DB and PG_OWNER.
db_detect() {
    local url rest auth hostpath path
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

# db_copy <name>: copies the live database to $VOL/<name>.<db_ext>. The server must be stopped.
# A Postgres copy is checked readable before it counts: a half-written dump is never left as one.
db_copy() {
    local f="$VOL/$1.$(db_ext)" e
    if [ "$DB_KIND" = postgres ]; then
        (umask 077; pgx pg_dump -U "$PG_SUPER" -d "$PG_DB" -Fc </dev/null >"$f.part")
        pgx pg_restore -l <"$f.part" >/dev/null || { echo "the database copy $f.part cannot be read back"; return 1; }
        mv "$f.part" "$f"
    else
        for e in "" -wal -shm; do [ ! -e "$VOL/drive.db$e" ] || cp --preserve=mode,ownership "$VOL/drive.db$e" "$f$e"; done
    fi
}

# db_restore <copy> <keep>: puts the copy (a path under $VOL, with its ending) back as the live
# database and keeps the database it replaces as $VOL/<keep>.<ending>. The server must be stopped.
# Postgres: the schema is dropped and the copy restored in one transaction, so a restore that
# fails leaves the database as it was.
db_restore() {
    local c="$1" keep="$2" e
    case "$c" in
    *.pgdump)
        [ "$DB_KIND" = postgres ] || { echo "$c is a Postgres copy but this server is on SQLite: stopping"; return 1; }
        db_copy "$keep"
        # The copy is turned into SQL first, so a damaged one fails before anything is dropped.
        pgx sh -ec 'f=$(mktemp); trap "rm -f \"\$f\"" EXIT; pg_restore -f "$f"
            psql -X -q -1 -v ON_ERROR_STOP=1 -U "$2" -d "$3" \
                -c "DROP SCHEMA public CASCADE; CREATE SCHEMA public AUTHORIZATION \"$1\";" -f "$f" >/dev/null' \
            sh "$PG_OWNER" "$PG_SUPER" "$PG_DB" <"$VOL/$c"
        ;;
    *.db)
        [ "$DB_KIND" = sqlite ] || { echo "$c is a SQLite copy but this server is on Postgres: stopping"; return 1; }
        for e in "" -wal -shm; do
            [ ! -e "$VOL/drive.db$e" ] || mv "$VOL/drive.db$e" "$VOL/$keep.db$e"
            [ ! -e "$VOL/$c$e" ] || cp --preserve=mode,ownership "$VOL/$c$e" "$VOL/drive.db$e"
        done
        ;;
    *) echo "$c is not a database copy: stopping"; return 1 ;;
    esac
}
