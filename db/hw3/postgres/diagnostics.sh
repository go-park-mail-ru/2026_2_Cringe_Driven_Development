#!/bin/sh
set -eu
psql -X --set=ON_ERROR_STOP=1 --username postgres --dbname app_db <<'SQL'
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;
SQL
