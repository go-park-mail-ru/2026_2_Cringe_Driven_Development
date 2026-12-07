package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

// postgresPoolConfig читает параметры подключения и задаёт предел пула.
// migrate выбирает отдельный бюджет соединений для разового запуска Goose.
func postgresPoolConfig(migrate bool) (*pgxpool.Config, error) {
	user := os.Getenv("POSTGRES_USER")
	password := os.Getenv("POSTGRES_PASSWORD")
	if user == "" || password == "" {
		return nil, errors.New("POSTGRES_USER and POSTGRES_PASSWORD are required")
	}
	host := getEnv("POSTGRES_HOST", "db")
	database := getEnv("POSTGRES_DB", "app_db")
	dsn := url.URL{
		Scheme:  "postgres",
		User:    url.UserPassword(user, password),
		Host:    net.JoinHostPort(host, "5432"),
		Path:    "/" + database,
		RawPath: "/" + url.PathEscape(database),
	}
	cfg, err := pgxpool.ParseConfig(dsn.String())
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection configuration")
	}
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	if migrate {
		cfg.MaxConns = 2
		cfg.ConnConfig.RuntimeParams["application_name"] = "cellestial-migrate"
		return cfg, nil
	}

	maxConns, err := strconv.ParseInt(getEnv("POSTGRES_POOL_MAX_CONNS", "4"), 10, 32)
	if err != nil || maxConns < 1 {
		return nil, errors.New("POSTGRES_POOL_MAX_CONNS must be a positive integer")
	}
	cfg.MaxConns = int32(maxConns)
	cfg.ConnConfig.RuntimeParams["application_name"] = "cellestial-api"
	return cfg, nil
}

// openPostgres открывает и проверяет пул API. Закрывает его вызывающая сторона.
func openPostgres(ctx context.Context) (*pgxpool.Pool, error) {
	cfg, err := postgresPoolConfig(false)
	if err != nil {
		return nil, err
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(checkCtx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	var user, statementTimeout, lockTimeout string
	const sessionSettings = `SELECT current_user, current_setting('statement_timeout'), current_setting('lock_timeout')`
	err = pool.QueryRow(checkCtx, sessionSettings).Scan(&user, &statementTimeout, &lockTimeout)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("read database session settings: %w", err)
	}
	slog.InfoContext(ctx, "connected to postgres",
		slog.String("db_user", user),
		slog.Int("pool_max_conns", int(cfg.MaxConns)),
		slog.String("statement_timeout", statementTimeout),
		slog.String("lock_timeout", lockTimeout),
	)
	return pool, nil
}

// migratePostgres применяет встроенные миграции с учётными данными администратора.
func migratePostgres() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := postgresPoolConfig(true)
	if err != nil {
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("create migration pool: %w", err)
	}
	defer pool.Close()
	return migrations.Up(ctx, pool)
}
