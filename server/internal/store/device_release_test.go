package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// releaseProbe enrolls devices into the policy fixture's groups and removes them again.
type releaseProbe struct {
	*policyFixture
	t   *testing.T
	ctx context.Context
	now time.Time
}

func openReleaseProbe(t *testing.T, ctx context.Context) releaseProbe {
	f := openPolicyFixture(t, ctx)
	// Registered after the fixture's cleanup, so it runs first: devices go before groups.
	t.Cleanup(func() {
		sub := "(SELECT id FROM device WHERE group_id = ANY($1::uuid[]))"
		groups := []string{f.groupA, f.groupB}
		for _, q := range []string{
			"DELETE FROM alert_notification WHERE alert_id IN (SELECT id FROM alert WHERE device_id IN " + sub + ")",
			"DELETE FROM alert WHERE device_id IN " + sub,
			"DELETE FROM command WHERE device_id IN " + sub,
			"DELETE FROM audit_event WHERE device_id IN " + sub,
			"DELETE FROM device_credential WHERE device_id IN " + sub,
			"DELETE FROM device WHERE group_id = ANY($1::uuid[])",
		} {
			if _, err := f.mig.pool.Exec(context.Background(), q, groups); err != nil {
				t.Logf("cleanup %s: %v", q, err)
			}
		}
	})
	return releaseProbe{policyFixture: f, t: t, ctx: ctx, now: time.Now().UTC().Truncate(time.Microsecond)}
}

func (r releaseProbe) token() string {
	r.t.Helper()
	raw := fmt.Sprintf("%s-%d", r.tag, time.Now().UnixNano())
	mustExec(r.t, r.mig, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, 'https://release-probe')`,
		probeTenantA, r.groupA, HashEnrollmentToken(raw), r.now.Add(-time.Minute), r.now.Add(time.Hour))
	return raw
}

func (r releaseProbe) enroll(key, platform string) EnrolledDevice {
	r.t.Helper()
	d, err := r.app.EnrollDevice(r.ctx, r.token(), EnrollmentRequest{DeviceKey: r.tag + key, Platform: platform}, r.now)
	if err != nil {
		r.t.Fatalf("enroll %s: %v", key, err)
	}
	return d
}

func (r releaseProbe) retire(id string) RetiredDevice {
	r.t.Helper()
	out, err := r.app.RetireDevice(r.ctx, probeTenantA, id, r.actor, r.now)
	if err != nil {
		r.t.Fatalf("retire: %v", err)
	}
	return out
}

func (r releaseProbe) releasing(tenant, id string) bool {
	r.t.Helper()
	page, err := r.app.ListDevices(r.ctx, tenant, Filter{Releasing: true}, 200, "")
	if err != nil {
		r.t.Fatalf("list releasing: %v", err)
	}
	for _, d := range page.Devices {
		if d.ID == id {
			return true
		}
	}
	return false
}

// ADR 0067: retiring a live Android handset keeps its credential, marked releasing, until a
// heartbeat confirms the restrictions are gone.
func TestTwoStageRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	d, err := r.app.SaveDraft(ctx, probeTenantA, r.policyA, 0, []byte(`{"camera":{"disabled":true}}`), r.now, r.actor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.app.PublishPolicy(ctx, probeTenantA, r.policyA, d.Policy.Revision, r.now, r.actor); err != nil {
		t.Fatal(err)
	}
	enrolled := r.enroll("phone", "android")
	id := enrolled.DeviceID
	_, cursor, err := r.app.SignalReasons(ctx, probeTenantA, id, Cursor{})
	if err != nil || cursor.PolicyVersion != 1 {
		t.Fatalf("cursor before release = %+v, %v", cursor, err)
	}

	if out := r.retire(id); out.ReleaseState != ReleasePending || out.CredentialsRevoked != 0 {
		t.Fatalf("retire = %+v, want a pending release with the credential kept", out)
	}
	// Offline for weeks, then back: the same credential still works, marked releasing.
	later := r.now.Add(20 * 24 * time.Hour)
	dev, err := r.app.AuthenticateDevice(ctx, enrolled.Credential, later)
	if err != nil || !dev.Releasing {
		t.Fatalf("authenticate while releasing = %+v, %v", dev, err)
	}
	reasons, next, err := r.app.SignalReasons(ctx, probeTenantA, id, cursor)
	if err != nil || next.PolicyVersion != 0 || len(reasons) == 0 {
		t.Fatalf("signal while releasing = %v %+v, %v; want a wake at version 0", reasons, next, err)
	}
	got, err := r.app.GetDevice(ctx, probeTenantA, id)
	if err != nil || got.ReleaseState != ReleasePending || got.ReleaseDeadline == nil || !got.ReleaseDeadline.Equal(enrolled.CredentialUntil.Truncate(time.Microsecond)) {
		t.Fatalf("detail = state %q deadline %v (credential until %v), %v", got.ReleaseState, got.ReleaseDeadline, enrolled.CredentialUntil, err)
	}
	if !r.releasing(probeTenantA, id) {
		t.Fatal("the releasing list misses the device")
	}

	// Another tenant sees nothing and cannot finish the release.
	if _, err := r.app.GetDevice(ctx, probeTenantB, id); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("tenant B reads the device: %v", err)
	}
	if r.releasing(probeTenantB, id) {
		t.Fatal("tenant B lists tenant A's releasing device")
	}
	if err := r.app.RecordHeartbeat(ctx, probeTenantB, id, Heartbeat{ReleaseConfirmed: true}, later); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("tenant B confirmation = %v", err)
	}
	// A heartbeat that confirms nothing leaves it pending.
	if err := r.app.RecordHeartbeat(ctx, probeTenantA, id, Heartbeat{}, later); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.app.GetDevice(ctx, probeTenantA, id); got.ReleaseState != ReleasePending {
		t.Fatalf("unconfirmed heartbeat left state %q", got.ReleaseState)
	}

	if err := r.app.RecordHeartbeat(ctx, probeTenantA, id, Heartbeat{ReleaseConfirmed: true}, later); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if got, _ := r.app.GetDevice(ctx, probeTenantA, id); got.ReleaseState != ReleaseDone || got.ReleaseDeadline != nil {
		t.Fatalf("after confirmation state = %q deadline %v", got.ReleaseState, got.ReleaseDeadline)
	}
	if _, err := r.app.AuthenticateDevice(ctx, enrolled.Credential, later); !errors.Is(err, ErrDeviceUnauthenticated) {
		t.Fatalf("credential after release = %v, want unauthenticated", err)
	}
	if r.releasing(probeTenantA, id) {
		t.Fatal("a released device is still listed as releasing")
	}
	if n := r.auditCount(t, "device.release", "device_id", id); n != 1 {
		t.Fatalf("device.release audit rows = %d, want 1", n)
	}
}

// A new enrollment in the middle of a release ends it: one live credential, no release marks.
func TestReenrollDuringRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	old := r.enroll("phone", "android")
	r.retire(old.DeviceID)
	fresh := r.enroll("phone", "android")
	if fresh.DeviceID != old.DeviceID {
		t.Fatalf("re-enroll created %s, want the same row %s", fresh.DeviceID, old.DeviceID)
	}
	if _, err := r.app.AuthenticateDevice(ctx, old.Credential, r.now); !errors.Is(err, ErrDeviceUnauthenticated) {
		t.Fatalf("old credential = %v, want unauthenticated", err)
	}
	if dev, err := r.app.AuthenticateDevice(ctx, fresh.Credential, r.now); err != nil || dev.Releasing {
		t.Fatalf("new credential = %+v, %v", dev, err)
	}
	if got, err := r.app.GetDevice(ctx, probeTenantA, old.DeviceID); err != nil || got.ReleaseState != "" || got.RetiredAt != nil {
		t.Fatalf("after re-enroll = state %q retired %v, %v", got.ReleaseState, got.RetiredAt, err)
	}
}

// Windows, and a handset without a live credential, are revoked at once.
func TestImmediateRetire(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	pc := r.enroll("pc", "windows")
	lost := r.enroll("lost", "android")
	mustExec(t, r.mig, "UPDATE device_credential SET created_at = $2, expires_at = $3 WHERE device_id = $1", lost.DeviceID, r.now.Add(-48*time.Hour), r.now.Add(-24*time.Hour))
	for _, d := range []EnrolledDevice{pc, lost} {
		if out := r.retire(d.DeviceID); out.ReleaseState != ReleaseDone || out.CredentialsRevoked != 1 {
			t.Fatalf("retire = %+v, want an immediate revocation", out)
		}
		if _, err := r.app.AuthenticateDevice(ctx, d.Credential, r.now.Add(-time.Minute)); !errors.Is(err, ErrDeviceUnauthenticated) {
			t.Fatalf("credential = %v, want unauthenticated", err)
		}
		if r.releasing(probeTenantA, d.DeviceID) {
			t.Fatal("listed as releasing")
		}
	}
}

// A releasing device's certificate is deliberately not renewed, so it must not raise the
// dashboard's certificate health card.
func TestReleasingCertificateLeavesTheExpirySummary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	id := r.enroll("cert", "android").DeviceID
	cert := DeviceCertificate{CertDER: []byte(r.tag), NotBefore: r.now.Add(-time.Hour), NotAfter: r.now.Add(48 * time.Hour)}
	if err := r.app.IssueDeviceCertificate(ctx, probeTenantA, id, cert, r.now); err != nil {
		t.Fatal(err)
	}
	before, err := r.app.CredentialExpirySummary(ctx, probeTenantA)
	if err != nil {
		t.Fatal(err)
	}
	if out := r.retire(id); out.ReleaseState != ReleasePending {
		t.Fatalf("retire = %+v", out)
	}
	after, err := r.app.CredentialExpirySummary(ctx, probeTenantA)
	if err != nil || after.Live != before.Live-1 || after.ExpiringSoon != before.ExpiringSoon-1 {
		t.Fatalf("summary %+v -> %+v, %v; want the releasing certificate gone", before, after, err)
	}
}
