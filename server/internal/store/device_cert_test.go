package store

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/pki"
)

// IssueDeviceCertificate persists a freshly signed client cert as the device's one live
// credential and revokes whatever came before (ADR 0043). Authenticated afterwards by its
// DER fingerprint.
func TestIssueDeviceCertificate(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const groupA = "00000000-0000-0000-0000-000000000031"
	suffix := time.Now().UnixNano()
	deviceKey := fmt.Sprintf("probe-certiss:%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("certiss-test-%d", suffix)}
	defer func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_credential WHERE device_id IN (SELECT id FROM device WHERE device_key LIKE 'probe-certiss%')")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE device_key LIKE 'probe-certiss%'")
	}()

	raw, _, _ := newDeviceCredential()
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{GroupID: groupA, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(raw), ExpiresAt: now.Add(time.Hour), MaxUses: 1}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	dev, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: deviceKey, Platform: "android"}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	if _, err := pApp.AuthenticateDevice(ctx, dev.Credential, now); err != nil {
		t.Fatalf("bearer should authenticate before cert issuance: %v", err)
	}

	issuer, err := pki.NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	issue := func() DeviceCertificate {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: dev.DeviceID}}, key)
		if err != nil {
			t.Fatal(err)
		}
		out, err := issuer.IssueClientCert(csrDER, dev.DeviceID, now)
		if err != nil {
			t.Fatal(err)
		}
		return DeviceCertificate{
			CertDER: out.CertDER, SerialHex: out.SerialHex,
			NotBefore: out.NotBefore, NotAfter: out.NotAfter, PublicKeySHA: out.PublicKeySHA,
		}
	}

	first := issue()
	if err := pApp.IssueDeviceCertificate(ctx, tenantA, dev.DeviceID, first, now); err != nil {
		t.Fatalf("issue cert: %v (missing INSERT on cert columns fails here)", err)
	}
	d, err := pApp.AuthenticateDeviceByCert(ctx, first.CertDER, now)
	if err != nil || d.DeviceID != dev.DeviceID {
		t.Fatalf("cert auth = %+v, %v", d, err)
	}
	// The bearer was revoked by the issuance (one live credential per device).
	if _, err := pApp.AuthenticateDevice(ctx, dev.Credential, now); !errors.Is(err, ErrDeviceUnauthenticated) {
		t.Fatalf("bearer still live after cert issuance: %v", err)
	}

	t.Run("a second certificate revokes the first", func(t *testing.T) {
		second := issue()
		if err := pApp.IssueDeviceCertificate(ctx, tenantA, dev.DeviceID, second, now.Add(time.Minute)); err != nil {
			t.Fatalf("reissue: %v", err)
		}
		if _, err := pApp.AuthenticateDeviceByCert(ctx, first.CertDER, now); !errors.Is(err, ErrDeviceUnauthenticated) {
			t.Fatalf("the first cert still resolves after reissue: %v", err)
		}
		if _, err := pApp.AuthenticateDeviceByCert(ctx, second.CertDER, now); err != nil {
			t.Fatalf("the second cert does not resolve: %v", err)
		}
	})

	t.Run("the cert row carries the recorded metadata", func(t *testing.T) {
		var serial string
		var notAfter time.Time
		if err := pMig.pool.QueryRow(ctx, "SELECT serial_number_hex, not_after FROM device_credential WHERE public_key_sha256 = $1", first.PublicKeySHA).Scan(&serial, &notAfter); err != nil {
			t.Fatal(err)
		}
		// PostgreSQL timestamptz carries microsecond precision, so compare truncated.
		if serial == "" || !notAfter.Equal(first.NotAfter.Truncate(time.Microsecond)) {
			t.Fatalf("serial=%q notAfter=%v, want %q %v", serial, notAfter, first.SerialHex, first.NotAfter)
		}
	})
}
