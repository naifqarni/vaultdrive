#!/bin/sh
# Runs once, when the postgres container starts on an empty volume
# (deploy/compose.yaml). It makes the server's own database user, which is
# not a superuser and cannot create roles or bypass row-level security, and
# owns only the vaultdrive database; the role the server takes on for each
# organization's statements (internal/store/rls.go). 00-superuser-password-off.sql
# has already switched off password sign-in for the superuser. If this
# script fails (PGPASSWORD missing from postgres.env), Postgres does not run
# it again: fix postgres.env, then delete the postgres-data volume and start
# again.
set -eu
: "${PGPASSWORD:?set PGPASSWORD in deploy/postgres.env}"
# psql reads the password from its environment (\getenv), never from its command line, which
# any process in the container could see while it runs.
psql -v ON_ERROR_STOP=1 --no-psqlrc --username postgres --dbname vaultdrive <<'SQL'
\getenv pw PGPASSWORD
-- Never write a statement holding the password to the log, even when it fails.
SET log_statement = 'none';
SET log_min_error_statement = panic;
CREATE ROLE vaultdrive LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD :'pw';
ALTER DATABASE vaultdrive OWNER TO vaultdrive;
ALTER SCHEMA public OWNER TO vaultdrive;
CREATE ROLE vaultdrive_rls NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
GRANT vaultdrive_rls TO vaultdrive;
SQL
