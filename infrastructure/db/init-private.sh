#!/bin/sh
# Runs only on a fresh PostgreSQL data directory, as the database bootstrap user.
set -eu

if [ "${POSTGRES_USER:-}" != platform_admin ] || [ "${POSTGRES_DB:-}" != platform ]; then
    echo "Unexpected private database identity; refusing initialization" >&2
    exit 1
fi
: "${APP_DB_PASSWORD_FILE:?Application database password file is required}"
PLATFORM_APP_PASSWORD="$(cat "$APP_DB_PASSWORD_FILE")"
if [ "${#PLATFORM_APP_PASSWORD}" -lt 32 ]; then
    echo "Application database password is too short" >&2
    exit 1
fi
export PLATFORM_APP_PASSWORD
# psql quotes the value as a SQL literal rather than interpolating shell text.
# Database and PostGIS stay administered by platform_admin; application tables and migrations
# are owned by the non-superuser role. Local administrative access uses docker exec.
psql -X --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -v ON_ERROR_STOP=1 <<'SQL'
\getenv app_password PLATFORM_APP_PASSWORD
CREATE ROLE platform_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD :'app_password';
REVOKE ALL ON DATABASE platform FROM PUBLIC;
GRANT CONNECT ON DATABASE platform TO platform_app;
CREATE EXTENSION IF NOT EXISTS postgis;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO platform_app;
SET ROLE platform_app;
\i /opt/platform/init.sql
RESET ROLE;
SQL
unset PLATFORM_APP_PASSWORD
