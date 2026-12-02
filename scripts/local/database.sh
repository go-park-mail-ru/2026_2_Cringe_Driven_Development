#!/bin/sh
# Готовит локальные роли, мигрирует каждую схему от владельца и выдаёт прикладные права.
set -eu

export PGHOST=db PGDATABASE=cellestial PGUSER=cellestial PGPASSWORD=cellestial-local
psql -X -v ON_ERROR_STOP=1 <<'SQL'
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
SQL

for service in identity workspace environments onlineconf; do
    psql -X -v ON_ERROR_STOP=1 -v service="$service" <<'SQL'
SELECT format('CREATE ROLE %I LOGIN PASSWORD %L', :'service' || '_owner', 'owner-local')
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'service' || '_owner')
\gexec
SELECT format('CREATE ROLE %I LOGIN PASSWORD %L', :'service' || '_app', 'app-local')
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'service' || '_app')
\gexec
SELECT format('CREATE SCHEMA IF NOT EXISTS %I AUTHORIZATION %I', :'service', :'service' || '_owner')
\gexec
SQL
    DATABASE_URL="postgres://${service}_owner:owner-local@db/cellestial?sslmode=disable" \
        /app/migrate --service "$service" up
    psql -X -v ON_ERROR_STOP=1 -v service="$service" <<'SQL'
BEGIN;
SELECT format('GRANT USAGE ON SCHEMA %I TO %I', :'service', :'service' || '_app')
\gexec
SELECT format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO %I', :'service', :'service' || '_app')
\gexec
SELECT format('GRANT USAGE ON ALL SEQUENCES IN SCHEMA %I TO %I', :'service', :'service' || '_app')
\gexec
SELECT format('REVOKE INSERT, UPDATE, DELETE ON %I.goose_db_version FROM %I', :'service', :'service' || '_app')
\gexec
SELECT 'REVOKE INSERT, UPDATE, DELETE ON identity.onlineconf_admins FROM identity_app'
WHERE :'service' = 'identity'
\gexec
COMMIT;
SQL
done
