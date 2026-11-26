package database

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNeonStyleTLSURLParsesWithoutConnecting(t *testing.T) {
	cfg, err := pgxpool.ParseConfig("postgres://synthetic:synthetic@example.invalid:5432/streamforge?sslmode=require")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.TLSConfig == nil {
		t.Fatal("sslmode=require did not enable TLS")
	}
	if _, err = Open(context.Background(), "not a database url"); err == nil {
		t.Fatal("expected invalid URL error")
	}
}
