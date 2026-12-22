-- Исходная схема API на 63e22a8 (без служебной таблицы Goose).
BEGIN;
CREATE TABLE users (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    login         text        NOT NULL,
    password_hash text        NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

-- Логин уникален без учёта регистра: "Alice" и "alice" — один пользователь.
CREATE UNIQUE INDEX users_login_lower_key ON users (lower(login));

CREATE TABLE refresh_sessions (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash text        NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX refresh_sessions_user_id_idx ON refresh_sessions (user_id);

-- Содержимое блокнота лежит в S3 по ключу file_key, здесь только метаданные.
CREATE TABLE notebooks (
    id          bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    bigint      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name        text        NOT NULL,
    file_key    text        NOT NULL UNIQUE,
    cells_count integer     NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- Под список блокнотов пользователя, свежие первыми.
CREATE INDEX notebooks_owner_id_updated_at_idx ON notebooks (owner_id, updated_at DESC);

COMMIT;
