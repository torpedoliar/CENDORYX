package release_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

func TestCompareSemverAndUpgradeEligibility(t *testing.T) {
	if c, ok := release.CompareSemver("0.2.0", "0.1.0"); !ok || c <= 0 {
		t.Fatalf("CompareSemver(0.2.0, 0.1.0) = %d, %v", c, ok)
	}
	if c, ok := release.CompareSemver("0.2.0", "0.2.0"); !ok || c != 0 {
		t.Fatalf("CompareSemver(0.2.0, 0.2.0) = %d, %v", c, ok)
	}
	if c, ok := release.CompareSemver("0.1.9", "0.2.0"); !ok || c >= 0 {
		t.Fatalf("CompareSemver(0.1.9, 0.2.0) = %d, %v", c, ok)
	}
	if c, ok := release.CompareSemver("0.2.0", "0.2.0-dev"); !ok || c <= 0 {
		t.Fatalf("stable must be > prerelease: %d, %v", c, ok)
	}

	m := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        release.ProductCendoryx,
		Version:        "0.3.0",
		Channel:        release.ChannelStable,
		MinFromVersion: "0.2.0",
		ReleasedAt:     "2026-11-23T12:00:00Z",
	}
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	if err := release.CheckEntitlement(m, "0.1.0", nil, now); !errors.Is(err, release.ErrMinVersionNotMet) {
		t.Fatalf("0.1.0 -> 0.3.0 (min_from 0.2.0) = %v, want ErrMinVersionNotMet", err)
	}
	if err := release.CheckEntitlement(m, "0.2.0", nil, now); err != nil {
		t.Fatalf("0.2.0 -> 0.3.0 = %v", err)
	}
	if err := release.CheckEntitlement(m, "0.3.0", nil, now); !errors.Is(err, release.ErrNotNewer) {
		t.Fatalf("0.3.0 -> 0.3.0 = %v, want ErrNotNewer", err)
	}
}

func TestPerpetualMaintenanceEntitlementFiltering(t *testing.T) {
	maint := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	issued := time.Date(2025, 11, 15, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

	lic := &license.Payload{
		FormatVersion:    2,
		Term:             "perpetual",
		Edition:          "enterprise",
		Seats:            100,
		IssuedAt:         issued,
		MaintenanceUntil: &maint,
	}

	rAllowed := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        release.ProductCendoryx,
		Version:        "0.2.0",
		Channel:        release.ChannelStable,
		MinFromVersion: "0.1.0",
		ReleasedAt:     "2026-11-10T00:00:00Z",
	}
	rTooNew := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        release.ProductCendoryx,
		Version:        "0.3.0",
		Channel:        release.ChannelStable,
		MinFromVersion: "0.1.0",
		ReleasedAt:     "2026-11-20T00:00:00Z",
	}

	if err := release.CheckEntitlement(rAllowed, "0.1.0", lic, now); err != nil {
		t.Fatalf("allowed release within maintenance = %v", err)
	}
	if err := release.CheckEntitlement(rTooNew, "0.1.0", lic, now); !errors.Is(err, release.ErrMaintenanceExpired) {
		t.Fatalf("release past maintenance_until = %v, want ErrMaintenanceExpired", err)
	}

	visible := release.FilterEntitledManifests([]release.Manifest{rAllowed, rTooNew}, "0.1.0", lic, now)
	if len(visible) != 1 || visible[0].Version != "0.2.0" {
		t.Fatalf("FilterEntitledManifests = %+v, want only 0.2.0", visible)
	}

	// Annual expired past 14-day grace denies updates too.
	exp := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	expiredLic := &license.Payload{
		FormatVersion: 2,
		Term:          "annual",
		Edition:       "enterprise",
		Seats:         50,
		IssuedAt:      issued,
		ExpiresAt:     &exp,
	}
	if err := release.CheckEntitlement(rAllowed, "0.1.0", expiredLic, now); !errors.Is(err, release.ErrMaintenanceExpired) {
		t.Fatalf("expired annual license = %v, want ErrMaintenanceExpired", err)
	}
}

func TestDockerDigestArtifactAndBundleVerification(t *testing.T) {
	priv, kr := genTestReleaseKeys(t, "r1")
	sumHex := strings.Repeat("a", 64)
	goodDigest := "sha256:" + sumHex

	mDocker := release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.2.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    "2026-11-23T12:00:00Z",
		Artifacts: []release.ArtifactSpec{
			{
				OS:       "linux",
				Arch:     "amd64",
				Variant:  "docker",
				Kind:     "docker",
				Filename: "cendoryx-api@" + goodDigest,
				Digest:   goodDigest,
				SHA256:   sumHex,
			},
		},
	}
	signedDocker, err := release.SignManifest(mDocker, "r1", priv)
	if err != nil {
		t.Fatalf("SignManifest docker: %v", err)
	}
	if err := release.VerifyManifest(signedDocker, kr); err != nil {
		t.Fatalf("VerifyManifest docker: %v", err)
	}

	badDocker := mDocker
	badDocker.Artifacts = []release.ArtifactSpec{{
		OS: "linux", Arch: "amd64", Kind: "docker", Filename: "cendoryx-api:latest", Digest: "latest", SHA256: sumHex,
	}}
	if _, err := release.SignManifest(badDocker, "r1", priv); err == nil {
		t.Fatal("expected docker artifact without sha256:<64hex> digest to be rejected")
	}

	// Offline bundle (tar.gz and zip) extraction + verification
	payload := []byte("binary-or-archive-bytes-0.2.0")
	pSum := sha256.Sum256(payload)
	m := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        release.ProductCendoryx,
		Version:        "0.2.0",
		Channel:        release.ChannelPilot,
		MinFromVersion: "0.1.0",
		ReleasedAt:     "2026-11-23T12:00:00Z",
		Artifacts: []release.ArtifactSpec{{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: "cendoryx-0.2.0-linux-amd64-online.tar.gz", SizeBytes: int64(len(payload)), SHA256: hex.EncodeToString(pSum[:]),
		}},
	}
	signed, err := release.SignManifest(m, "r1", priv)
	if err != nil {
		t.Fatal(err)
	}
	manBytes, _ := json.Marshal(signed)

	// Build zip bundle
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	wf1, _ := zw.Create("manifest.json")
	_, _ = wf1.Write(manBytes)
	wf2, _ := zw.Create("cendoryx-0.2.0-linux-amd64-online.tar.gz")
	_, _ = wf2.Write(payload)
	_ = zw.Close()

	dstZip := t.TempDir()
	gotM, err := release.VerifyAndExtractBundle(bytes.NewReader(zb.Bytes()), int64(zb.Len()), "bundle.zip", dstZip, kr)
	if err != nil || gotM.Version != "0.2.0" {
		t.Fatalf("VerifyAndExtractBundle(zip) = %+v, err=%v", gotM, err)
	}

	// Build tar.gz bundle
	var tb bytes.Buffer
	gzw := gzip.NewWriter(&tb)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{Name: "manifest.json", Size: int64(len(manBytes)), Mode: 0o644})
	_, _ = tw.Write(manBytes)
	_ = tw.WriteHeader(&tar.Header{Name: "cendoryx-0.2.0-linux-amd64-online.tar.gz", Size: int64(len(payload)), Mode: 0o644})
	_, _ = tw.Write(payload)
	_ = tw.Close()
	_ = gzw.Close()

	dstTar := t.TempDir()
	gotMTar, err := release.VerifyAndExtractBundle(bytes.NewReader(tb.Bytes()), int64(tb.Len()), "bundle.tar.gz", dstTar, kr)
	if err != nil || gotMTar.Version != "0.2.0" {
		t.Fatalf("VerifyAndExtractBundle(tar.gz) = %+v, err=%v", gotMTar, err)
	}
}
