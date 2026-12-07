package main

import "testing"

func TestPostgresPoolConfig(t *testing.T) {
	t.Setenv("POSTGRES_USER", "cellestial_app")
	t.Setenv("POSTGRES_PASSWORD", "quoted @:/?#% password")
	t.Setenv("POSTGRES_HOST", "::1")
	t.Setenv("POSTGRES_DB", "app_db")
	t.Setenv("POSTGRES_POOL_MAX_CONNS", "4")

	cfg, err := postgresPoolConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.Password != "quoted @:/?#% password" || cfg.ConnConfig.Host != "::1" ||
		cfg.MaxConns != 4 || cfg.ConnConfig.RuntimeParams["application_name"] != "cellestial-api" {
		t.Fatal("unexpected application connection configuration")
	}

	cfg, err = postgresPoolConfig(true)
	if err != nil || cfg.MaxConns != 2 || cfg.ConnConfig.RuntimeParams["application_name"] != "cellestial-migrate" {
		t.Fatal("unexpected migration connection configuration")
	}

	t.Setenv("POSTGRES_POOL_MAX_CONNS", "0")
	if _, err := postgresPoolConfig(false); err == nil {
		t.Fatal("zero pool size accepted")
	}
	t.Setenv("POSTGRES_PASSWORD", "")
	if _, err := postgresPoolConfig(true); err == nil {
		t.Fatal("empty password accepted")
	}
}
