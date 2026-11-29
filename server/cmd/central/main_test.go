package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestCentralLicenseServerPostgresWiring(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)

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
