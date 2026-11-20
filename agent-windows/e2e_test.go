//go:build e2e

package main

// End-to-end check against a real Cendoryx API (not run in CI):
//
//	CENDORYX_WIN_E2E_SERVER=https://127.0.0.1:18782 CENDORYX_WIN_E2E_TOKEN=<token> \
//	CENDORYX_WIN_E2E_PIN=<base64 spki of the server CA> CENDORYX_WIN_E2E_EXPECT_CERT=1 \
//	go test -tags e2e -run TestE2E -v .
//
// The platform is the fake one: the real server sees a genuine enrollment, heartbeat,
// command claim and ack, while this machine is never locked, messaged or rebooted.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestE2EEnrollAndPass(t *testing.T) {
	server := os.Getenv("CENDORYX_WIN_E2E_SERVER")
	token := os.Getenv("CENDORYX_WIN_E2E_TOKEN")
	if server == "" || token == "" {
		t.Skip("CENDORYX_WIN_E2E_SERVER / CENDORYX_WIN_E2E_TOKEN not set")
	}
	pins := splitList(os.Getenv("CENDORYX_WIN_E2E_PIN"))
	allowHTTP := os.Getenv("CENDORYX_WIN_E2E_ALLOW_HTTP") == "1"
	base, err := validateServer(server, pins, false, allowHTTP)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakePlatform{}
	s := agentState{Server: base, Pins: pins, AllowHTTP: allowHTTP, DeviceKey: "win:e2e-" + time.Now().Format("150405.000")}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err = enroll(ctx, p, s, token, "E2E-"+time.Now().Format("150405"), "Windows e2e")
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	if os.Getenv("CENDORYX_WIN_E2E_EXPECT_CERT") == "1" && (s.CertPEM == "" || s.Bearer != "") {
		t.Fatalf("expected a client certificate and no bearer, got cert=%v bearer=%v", s.CertPEM != "", s.Bearer != "")
	}
	path := filepath.Join(t.TempDir(), "state.json")
	if err := saveState(path, s); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := onePass(ctx, p, loaded, time.Now()); err != nil {
		t.Fatalf("pass: %v", err)
	}
	// Force a renewal to prove the mTLS rekey path end to end.
	if loaded.CertPEM != "" {
		client, err := newClient(loaded)
		if err != nil {
			t.Fatal(err)
		}
		renewed, ok, err := renew(ctx, client, loaded)
		if err != nil || !ok || renewed.CertPEM == loaded.CertPEM {
			t.Fatalf("renew = ok:%v err:%v", ok, err)
		}
		if _, _, err := onePass(ctx, p, renewed, time.Now()); err != nil {
			t.Fatalf("pass with the renewed certificate: %v", err)
		}
		// The old certificate must be dead after the rekey.
		if _, _, err := onePass(ctx, p, loaded, time.Now()); err == nil {
			t.Fatal("the pre-renewal certificate still authenticates")
		}
	}
	t.Logf("device=%s cert=%v messages=%v", s.DeviceID, s.CertPEM != "", p.messages)
}
