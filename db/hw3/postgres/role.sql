\set ON_ERROR_STOP on
\getenv app_password POSTGRES_APP_PASSWORD
\getenv app_connection_limit POSTGRES_APP_CONNECTION_LIMIT

BEGIN;
-- Установку пароля выполняет администратор. Не пишем секрет в диагностику.
SET LOCAL log_min_duration_statement = -1;
SET LOCAL log_min_error_statement = 'panic';
SET LOCAL log_statement = 'none';
SET LOCAL password_encryption = 'scram-sha-256';
SET LOCAL pg_stat_statements.track = 'none';
SET LOCAL auto_explain.log_min_duration = -1;

SELECT current_database() AS database_name \gset

DO $role$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'cellestial_app') THEN
        CREATE ROLE cellestial_app;
    END IF;
    IF EXISTS (
        SELECT
          FROM pg_auth_members AS membership
          JOIN pg_roles AS member ON member.oid = membership.member
         WHERE member.rolname = 'cellestial_app'
    ) THEN
        RAISE EXCEPTION 'cellestial_app must not be a member of other roles';
    END IF;
END
$role$;

ALTER ROLE cellestial_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
    NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD :'app_password';

-- Лимит включается в учебном стенде с фиксированным бюджетом подключений.
\if :{?app_connection_limit}
SELECT format('ALTER ROLE cellestial_app CONNECTION LIMIT %s', :'app_connection_limit'::integer) \gexec
\endif
ALTER ROLE cellestial_app IN DATABASE :"database_name" SET statement_timeout = '800ms';
ALTER ROLE cellestial_app IN DATABASE :"database_name" SET lock_timeout = '200ms';

REVOKE CONNECT, TEMPORARY ON DATABASE :"database_name" FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT CONNECT ON DATABASE :"database_name" TO cellestial_app;
GRANT USAGE ON SCHEMA public TO cellestial_app;

GRANT SELECT (id, login, password_hash), INSERT (login, password_hash)
    ON public.users TO cellestial_app;
GRANT SELECT (token_hash, user_id, expires_at), INSERT (user_id, token_hash, expires_at), DELETE
    ON public.refresh_sessions TO cellestial_app;
GRANT SELECT (id, owner_id, name, file_key, cells_count, created_at, updated_at),
      INSERT (owner_id, name, file_key, cells_count), UPDATE (cells_count, updated_at)
    ON public.notebooks TO cellestial_app;

COMMIT;
