// Package testpg provides disposable PostgreSQL databases for integration tests.
package testpg

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CentralDB creates a private database, optionally seeded with Central's migrations.
func CentralDB(t *testing.T, ctx context.Context, migrate bool) (string, *pgxpool.Pool) {
	t.Helper()
	const env = "CENDORYX_CENTRAL_TEST_DATABASE_URL"
	base := os.Getenv(env)
	if base == "" {
		t.Skip(env + " not set")
	}
	dbURL, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse %s: %v", env, err)
	}
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect to PostgreSQL: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })

	name := fmt.Sprintf("cendoryx_central_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
	})

	dbURL.Path = "/" + name
	dbURL.RawPath = ""
	pool, err := pgxpool.New(ctx, dbURL.String())
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	t.Cleanup(pool.Close)
	if migrate {
		files, err := filepath.Glob(filepath.Join("..", "..", "migrations-central", "*.sql"))
		if err != nil || len(files) == 0 {
			t.Fatalf("find Central migrations: %d files, %v", len(files), err)
		}
		for _, file := range files {
			sql, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, string(sql)); err != nil {
				t.Fatalf("apply %s: %v", filepath.Base(file), err)
			}
		}
	}
	return dbURL.String(), pool
}
