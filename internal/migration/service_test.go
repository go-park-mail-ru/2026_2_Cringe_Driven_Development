package migration

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// TestServiceMigrationSources проверяет номера встроенных миграций без PostgreSQL.
func TestServiceMigrationSources(t *testing.T) {
	config, err := pgx.ParseConfig("postgres://127.0.0.1/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*config)
	defer db.Close()

	for _, service := range []Service{Identity, Workspace, Environments, OnlineConf} {
		t.Run(string(service), func(t *testing.T) {
			files, _, err := source(service)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := goose.NewProvider(goose.DialectPostgres, db, files); err != nil {
				t.Fatal(err)
			}
		})
	}
}
