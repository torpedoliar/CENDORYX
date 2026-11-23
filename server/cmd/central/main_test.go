package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

func TestCentralLicenseServerPostgresWiring(t *testing.T) {
	url := os.Getenv("CENDORYX_CENTRAL_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_CENTRAL_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	k, _ := secretbox.NewKey()
	box, _ := secretbox.New(k)
	st := licenseserver.NewPGStore(pool)
	authMgr, err := licenseserver.LoadOrInitAuthority(ctx, st, box, time.Now().UTC())
	if err != nil {
		t.Fatalf("LoadOrInitAuthority: %v", err)
	}

	h := licenseserver.NewHandler(licenseserver.Options{
		Store:      st,
		Authority:  authMgr,
		Box:        box,
		CheckReady: pool.Ping,
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/readyz = %d %s", rec.Code, rec.Body.String())
	}
}
