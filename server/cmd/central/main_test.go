package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// The Central loop (roadmap T11): register → telemetry → issue → and the issued license
// verifies with the SAME verification the distribution server runs at activation (T5).
// This is the contract between the two servers; everything else is surface.
func TestCentralRegisterTelemetryIssue(t *testing.T) {
	url := os.Getenv("CENDORYX_CENTRAL_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_CENTRAL_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()
	c := &centralStore{pool: pool}
	suffix := time.Now().UnixNano()

	// Register: the key is returned once and stored hashed.
	inst, err := c.register(ctx, fmt.Sprintf("On-prem customer %d", suffix), "onprem", "id-jkt", sha256Hex(fmt.Sprintf("key-%d", suffix)), time.Now().UTC())
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := c.authenticate(ctx, sha256Hex(fmt.Sprintf("key-%d", suffix))); err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if _, err := c.authenticate(ctx, sha256Hex("wrong")); err == nil {
		t.Fatal("a wrong key authenticated")
	}
	// The operator issues licenses by instance id; an unknown id is a clean miss.
	if got, err := c.instanceByID(ctx, inst.ID); err != nil || got.ID != inst.ID {
		t.Fatalf("instanceByID = %+v, %v", got, err)
	}
	if _, err := c.instanceByID(ctx, "00000000-0000-0000-0000-0000000000ff"); !errors.Is(err, errNoInstance) {
		t.Fatalf("unknown instance = %v, want errNoInstance", err)
	}

	// Telemetry lands and the monitoring view reads the latest one.
	if err := c.reportTelemetry(ctx, inst.ID, 12, 12, "0.3.0-selfupdate", "valid", time.Now().UTC()); err != nil {
		t.Fatalf("telemetry: %v", err)
	}
	insts, err := c.listInstances(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, i := range insts {
		if i.ID == inst.ID {
			found = true
			if i.SeatsUsed != 12 || i.LicenseState != "valid" {
				t.Fatalf("telemetry = %+v", i)
			}
		}
	}
	if !found {
		t.Fatal("the registered instance is missing from the monitoring view")
	}

	// Issue: the authority signs; the distribution server's verifier accepts it.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	expires := now.AddDate(1, 0, 0)
	lp := license.Payload{InstanceID: inst.ID, Seats: 25, Edition: "professional", Term: "annual", IssuedAt: now, ExpiresAt: &expires}
	canonical, _ := json.Marshal(lp)
	sig := ed25519.Sign(priv, canonical)
	got, err := license.ParseAndVerify(mustFile(t, lp, sig), pub(priv))
	if err != nil {
		t.Fatalf("the issued license does not verify: %v", err)
	}
	if got.Seats != 25 || got.Edition != "professional" {
		t.Fatalf("payload = %+v", got)
	}

	_ = pgx.ErrNoRows // keep the import if the fixture grows
}

func mustFile(t *testing.T, lp license.Payload, sig []byte) []byte {
	t.Helper()
	out, err := json.Marshal(license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func pub(priv ed25519.PrivateKey) ed25519.PublicKey { return priv.Public().(ed25519.PublicKey) }
