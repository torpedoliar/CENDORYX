package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// Command expiry and the status summary against the real database, as the least-privilege
// role (ADR 0036). Every probe row lives in throwaway tenants created here, so a count is
// exact and no other stream's data can make these tests flaky; cleanup removes all of it.
type expiryFixture struct {
	app, mig *PG
	tag      string
	t        *testing.T
	tenants  []string
	devices  []string
	actor    AuditActor
}

func openExpiryFixture(t *testing.T, ctx context.Context) *expiryFixture {
	t.Helper()
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL not set")
	}
	app, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	mig, err := Open(ctx, migrator)
	if err != nil {
		app.Close()
		t.Fatalf("open migrator: %v", err)
	}
	f := &expiryFixture{app: app, mig: mig, tag: fmt.Sprintf("expiry-probe-%d", time.Now().UnixNano()), t: t}
	f.actor = AuditActor{Kind: "admin", Identifier: f.tag + "@example.com", ID: "00000000-0000-0000-0000-0000000000b1"}
	t.Cleanup(f.cleanup)

	var partnerID string
	if err := mig.pool.QueryRow(ctx, "SELECT partner_id::text FROM tenant WHERE id = $1", probeTenantA).Scan(&partnerID); err != nil {
		t.Fatalf("read the demo partner: %v (run cmd/seed first)", err)
	}
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		tenant, site, group := newProbeUUID(t), newProbeUUID(t), newProbeUUID(t)
		mustExec(t, mig, "INSERT INTO tenant (id, partner_id, name) VALUES ($1, $2, $3)", tenant, partnerID, f.tag)
		mustExec(t, mig, "INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1, $2, $3, 'Asia/Jakarta')", site, tenant, f.tag)
		mustExec(t, mig, "INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1, $2, $3, $4, 'dedicated')", group, tenant, site, f.tag)
		raw, _, err := newDeviceCredential()
		if err != nil {
			t.Fatalf("credential: %v", err)
		}
		if _, err := app.IssueEnrollmentToken(ctx, tenant, IssueEnrollment{
			GroupID: group, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
			ExpiresAt: now.Add(time.Hour), MaxUses: 1,
		}, now, f.actor); err != nil {
			t.Fatalf("issue enrollment token: %v", err)
		}
		enrolled, err := app.EnrollDevice(ctx, raw, EnrollmentRequest{
			DeviceKey: fmt.Sprintf("%s:%d", f.tag, i), Platform: "android", SerialNumber: fmt.Sprintf("%s-%d", f.tag, i),
		}, now)
		if err != nil {
			t.Fatalf("enroll: %v", err)
		}
		f.tenants = append(f.tenants, tenant)
		f.devices = append(f.devices, enrolled.DeviceID)
	}
	return f
}

// cleanup deletes every probe row, children before parents. The migrator is a superuser in
// dev and bypasses RLS, so no tenant context is needed to remove a whole probe tenant.
func (f *expiryFixture) cleanup() {
	ctx := context.Background()
	for _, id := range f.tenants {
		for _, stmt := range []string{
			"DELETE FROM command WHERE tenant_id = $1",
			"DELETE FROM device_credential WHERE tenant_id = $1",
			"DELETE FROM audit_event WHERE tenant_id = $1",
			"DELETE FROM alert WHERE tenant_id = $1",
			"DELETE FROM device WHERE tenant_id = $1",
			"DELETE FROM enrollment_token WHERE tenant_id = $1",
			"DELETE FROM policy_version WHERE tenant_id = $1",
			"DELETE FROM policy WHERE tenant_id = $1",
			"DELETE FROM device_group WHERE tenant_id = $1",
			"DELETE FROM site WHERE tenant_id = $1",
		} {
			_, _ = f.mig.pool.Exec(ctx, stmt, id)
		}
		_, _ = f.mig.pool.Exec(ctx, "DELETE FROM tenant WHERE id = $1", id)
	}
	f.app.Close()
	f.mig.Close()
}

// expiryTools keeps the sub-tests short: dispatch, backdate, read back and count.
type expiryTools struct {
	f         *expiryFixture
	ctx       context.Context
	tenant    string
	device    string
	now       time.Time
	dispatchN int
}

func (e *expiryTools) dispatch(tenantID, deviceID string) Command {
	e.dispatchN++
	cmd, created, err := e.f.app.DispatchCommand(e.ctx, tenantID, deviceID, CommandMessage,
		CommandInput{Text: "shift over"}, fmt.Sprintf("%s-%d", e.f.tag, e.dispatchN), e.f.actor, e.now)
	if err != nil || !created {
		e.f.t.Fatalf("dispatch: created=%v err=%v", created, err)
	}
	return cmd
}

// backdate makes a command due two days after it was created and one day past its expiry.
// It runs as the migrator because the runtime role may only move a command through the API.
func (e *expiryTools) backdate(id string) {
	if _, err := e.f.mig.pool.Exec(e.ctx, "UPDATE command SET created_at = now() - interval '2 days', expires_at = now() - interval '1 day' WHERE id = $1", id); err != nil {
		e.f.t.Fatalf("backdate %s: %v", id, err)
	}
}

type commandState struct {
	status      string
	finishedAt  *time.Time
	cancelledAt *time.Time
}

func (e *expiryTools) state(id string) commandState {
	var s commandState
	if err := e.f.mig.pool.QueryRow(e.ctx, "SELECT status, finished_at, cancelled_at FROM command WHERE id = $1", id).
		Scan(&s.status, &s.finishedAt, &s.cancelledAt); err != nil {
		e.f.t.Fatalf("read command %s: %v", id, err)
	}
	return s
}

func (e *expiryTools) auditRows() int {
	var n int
	if err := e.f.mig.pool.QueryRow(e.ctx,
		"SELECT count(*) FROM audit_event WHERE tenant_id = $1 AND action = 'device.command.expire'", e.tenant).Scan(&n); err != nil {
		e.f.t.Fatalf("count audit rows: %v", err)
	}
	return n
}

func (e *expiryTools) summary(tenantID string) CommandSummary {
	s, err := e.f.app.CommandSummary(e.ctx, tenantID)
	if err != nil {
		e.f.t.Fatalf("command summary: %v", err)
	}
	return s
}

// Custody retention (T14, ADR 0010): closed sessions past the window are gone; open ones
// and recent history stay. The 5-year window is config, so the test sweeps a tiny recent
// cutoff to keep itself fast.
func TestSweepCustodyRetention(t *testing.T) {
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

	const tenant = "00000000-0000-0000-0000-000000000011"
	const group = "00000000-0000-0000-0000-000000000031"
	now := time.Now().UTC()
	suffix := now.UnixNano()
	mk := func(started, ended time.Time, serial string) string {
		var did string
		if err := pMig.pool.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, device_key)
			VALUES (gen_random_uuid(), $1::uuid, '00000000-0000-0000-0000-000000000021'::uuid, $2::uuid, 'android', $3, now(), now(), $4) RETURNING id::text`,
			tenant, group, serial, "crett:"+serial).Scan(&did); err != nil {
			t.Fatalf("seed device: %v", err)
		}
		var oid string
		if err := pMig.pool.QueryRow(ctx, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name) VALUES (gen_random_uuid(), $1::uuid, '00000000-0000-0000-0000-000000000021'::uuid, $2, $3) RETURNING id::text`,
			tenant, "E-"+serial, "Retention Probe").Scan(&oid); err != nil {
			t.Fatalf("seed operator: %v", err)
		}
		if _, err := pMig.pool.Exec(ctx, `INSERT INTO shift_session (id, tenant_id, device_id, operator_id, site_id, started_at, ended_at, close_reason, operator_employee_id, operator_name, client_event_id)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3::uuid, '00000000-0000-0000-0000-000000000021'::uuid, $4, $5, 'late_offline', $6, $7, gen_random_uuid())`,
			tenant, did, oid, started, ended, "E-"+serial, "Retention Probe"); err != nil {
			t.Fatalf("seed session: %v", err)
		}
		return did
	}
	oldSerial := fmt.Sprintf("CRETT-OLD-%d", suffix)
	recentSerial := fmt.Sprintf("CRETT-NEW-%d", suffix)
	openSerial := fmt.Sprintf("CRETT-OPEN-%d", suffix)
	oldDev := mk(now.AddDate(0, 0, -400), now.AddDate(0, 0, -399), oldSerial)
	recentDev := mk(now.AddDate(0, 0, -60), now.AddDate(0, 0, -59), recentSerial)
	openDev := mk(now.AddDate(0, 0, -30), now.AddDate(0, 0, -30), openSerial)
	// leave the open one open (ended_at handles it) — set it NULL separately
	_, _ = pMig.pool.Exec(ctx, `UPDATE shift_session SET ended_at = NULL, close_reason = NULL WHERE device_id = $1::uuid`, openDev)

	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = ANY($1)", []string{oldDev, recentDev, openDev})
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = ANY($1)", []string{oldDev, recentDev, openDev})
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE employee_id IN ($1, $2, $3)", "E-"+oldSerial, "E-"+recentSerial, "E-"+openSerial)
	}
	defer cleanup()

	cutoff := now.AddDate(0, 0, -200) // 200-day window: the -399-day session is history
	n, err := pMig.SweepCustodyRetention(ctx, tenant, cutoff, 100)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n < 1 {
		t.Fatalf("swept = %d, want the ancient session gone", n)
	}
	remaining := func(dev string) int {
		var c int
		if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM shift_session WHERE device_id = $1::uuid", dev).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if remaining(oldDev) != 0 {
		t.Fatal("ancient closed session was not swept")
	}
	if remaining(recentDev) != 1 {
		t.Fatal("recent history was swept")
	}
	if remaining(openDev) != 1 {
		t.Fatal("the open session was swept")
	}
}
