#!/bin/sh
# Runs once, when the postgres container starts on an empty volume
# (deploy/compose.yaml). It makes the server's own database user, which is
# not a superuser and cannot create roles or bypass row-level security, and
# owns only the vaultdrive database; the role the server takes on for each
# organization's statements (internal/store/rls.go); and then switches off
# password sign-in for the superuser, so the only way in as an administrator
# is `docker compose exec postgres psql -U postgres` on the machine itself.
set -eu
: "${PGPASSWORD:?set PGPASSWORD in deploy/postgres.env}"
psql -v ON_ERROR_STOP=1 --no-psqlrc --username postgres --dbname vaultdrive -v pw="$PGPASSWORD" <<'SQL'
CREATE ROLE vaultdrive LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD :'pw';
ALTER DATABASE vaultdrive OWNER TO vaultdrive;
ALTER SCHEMA public OWNER TO vaultdrive;
CREATE ROLE vaultdrive_rls NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
GRANT vaultdrive_rls TO vaultdrive;
ALTER ROLE postgres PASSWORD NULL;
SQL
