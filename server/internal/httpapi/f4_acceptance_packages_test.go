package httpapi

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

// Task 15 checklist item 9 and the pre-backup gate, local only: real bundle verification code
// (signature, hash, version rules) is exercised on synthetic in-memory bundles; no updater,
// MSI, shell or host is touched.

func e2eBundle(t *testing.T, priv ed25519.PrivateKey, version, minFrom string, tamperHash, tamperSig bool) []byte {
	t.Helper()
	art := []byte("synthetic-artifact")
	sum := sha256.Sum256(art)
	m := release.Manifest{
		FormatVersion: release.FormatVersion, Product: release.ProductCendoryx, Version: version,
		Channel: release.ChannelStable, MinFromVersion: minFrom, ReleasedAt: "2026-12-15T00:00:00Z",
		Artifacts: []release.ArtifactSpec{{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: "cendoryx-" + version + ".tar.gz", SizeBytes: int64(len(art)), SHA256: hex.EncodeToString(sum[:]),
		}},
	}
	signed, err := release.SignManifest(m, "r1", priv)
	if err != nil {
		t.Fatal(err)
	}
	if tamperSig {
		signed.Version = "9.9.9" // changes the signed payload after signing
	}
	if tamperHash {
		art = []byte("tampered-artifact!")
	}
	raw, _ := json.Marshal(signed)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string][]byte{"manifest.json": raw, m.Artifacts[0].Filename: art} {
		_ = tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o644, Typeflag: tar.TypeReg})
		_, _ = tw.Write(body)
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestCentralAcceptanceInvalidPackagesRefused(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ring := license.KeyRing{"r1": pub}
	verify := func(b []byte) (release.Manifest, error) {
		return release.VerifyAndExtractBundle(bytes.NewReader(b), int64(len(b)), "u.tar.gz", t.TempDir(), ring)
	}
	if m, err := verify(e2eBundle(t, priv, "0.3.0", "0.2.0", false, false)); err != nil || m.Version != "0.3.0" {
		t.Fatalf("valid bundle refused: %v", err)
	}
	if _, err := verify(e2eBundle(t, priv, "0.3.0", "0.2.0", false, true)); !errors.Is(err, release.ErrInvalidSignature) {
		t.Fatalf("bad signature = %v, want ErrInvalidSignature", err)
	}
	if _, err := verify(e2eBundle(t, priv, "0.3.0", "0.2.0", true, false)); !errors.Is(err, release.ErrArtifactMismatch) {
		t.Fatalf("bad hash = %v, want ErrArtifactMismatch", err)
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	b := e2eBundle(t, priv, "0.3.0", "0.2.0", false, false)
	if _, err := release.VerifyAndExtractBundle(bytes.NewReader(b), int64(len(b)), "u.tar.gz", t.TempDir(), license.KeyRing{"r1": otherPub}); err == nil {
		t.Fatal("bundle signed by an unknown key was accepted")
	}
	m, _ := verify(e2eBundle(t, priv, "0.3.0", "0.2.5", false, false))
	if err := release.CheckEntitlement(m, "0.2.0", nil, time.Now()); !errors.Is(err, release.ErrMinVersionNotMet) {
		t.Fatalf("min_from_version = %v, want ErrMinVersionNotMet", err)
	}
	if err := release.CheckEntitlement(m, "0.3.0", nil, time.Now()); !errors.Is(err, release.ErrNotNewer) {
		t.Fatalf("same version = %v, want ErrNotNewer", err)
	}
}

// A failed pre-upgrade backup stops the upgrade before the updater starts: the task fails, the
// run is marked failed, and nothing is applied or retried.
func TestUpgradeBlockedWhenPreBackupFails(t *testing.T) {
	up := &e2ePreBackupFail{}
	ex := &central.TaskExecutor{Upgrade: up}
	task := central.Task{
		TaskID: e2eUUID(), InstallationID: e2eUUID(), ActionType: central.ActionUpgradeOfficial,
		Params: json.RawMessage(`{"release_id":"` + e2eUUID() + `"}`), Status: central.StatusApproved,
		ApprovedBy: "admin:owner@example.com", ApprovalMode: "admin",
	}
	_, _, err := ex.Execute(context.Background(), task)
	if err == nil || !strings.Contains(err.Error(), "pre-update backup failed") {
		t.Fatalf("execute = %v, want pre-update backup failure", err)
	}
	if up.failed != 1 {
		t.Fatalf("recorded run not marked failed: %d", up.failed)
	}
	if up.swapped != 0 {
		t.Fatal("updater swap started although the pre-upgrade backup failed")
	}
}

type e2ePreBackupFail struct{ swapped, failed int }

func (u *e2ePreBackupFail) RecordRun(context.Context, central.Task, string) (string, error) {
	return "00000000-0000-4000-8000-0000000000e2", nil
}
func (u *e2ePreBackupFail) Apply(context.Context, central.Task, string) (central.UpgradeRun, error) {
	// The pre-update backup step fails before the swap would start.
	return central.UpgradeRun{}, errors.New("pre-update backup failed")
}
func (u *e2ePreBackupFail) FailRun(context.Context, string, string) error { u.failed++; return nil }
