package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Migration 0022 promises the tenant-wide keyset index for the custody history page and
// its partial twin for the ActiveOnly filter. A missing index fails this test, not only
// production dashboards (mirrors the least-privilege tests' "prove it exists" style).
func TestCustodyHistoryIndexesExist(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	definitions := map[string]string{}
	rows, err := p.pool.Query(ctx, `SELECT indexname, indexdef FROM pg_indexes
		WHERE tablename = 'shift_session' AND indexname IN ('shift_session_history_tenant', 'shift_session_active_tenant')`)
	if err != nil {
		t.Fatalf("read indexes (is migration 0022 applied?): %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, def string
		if err := rows.Scan(&name, &def); err != nil {
			t.Fatalf("scan index: %v", err)
		}
		definitions[name] = def
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read indexes: %v", err)
	}
	for _, name := range []string{"shift_session_history_tenant", "shift_session_active_tenant"} {
		def, ok := definitions[name]
		if !ok {
			t.Fatalf("index %s missing (is migration 0022 applied?)", name)
		}
		for _, want := range []string{"tenant_id", "started_at DESC", "id DESC"} {
			if !strings.Contains(def, want) {
				t.Fatalf("index %s = %s, missing %q", name, def, want)
			}
		}
	}
	if !strings.Contains(definitions["shift_session_active_tenant"], "ended_at IS NULL") {
		t.Fatalf("active index is not partial: %s", definitions["shift_session_active_tenant"])
	}
}

// Live custody history (ADR 0009): ListShiftSessions reads shift_session newest-first
// inside the tenant scope, with device/employee/active filters and token paging.
func TestListShiftSessions(t *testing.T) {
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
	const tenantB = "00000000-0000-0000-0000-000000000012"
	suffix := time.Now().UnixNano()
	employee := fmt.Sprintf("CUST-%d", suffix)
	var siteID, groupID, deviceID, operatorID string
	bg := context.Background()
	insert := func(sql string, args ...any) {
		if _, err := pMig.pool.Exec(bg, sql, args...); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}
	// Own fixtures under tenantA so cleanup is exact.
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Custody site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Custody group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("CUSTDEV-%d", suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("device: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
		tenantA, siteID, employee, "Custody Tester").Scan(&operatorID); err != nil {
		t.Fatalf("operator: %v", err)
	}
	now := time.Now().UTC()
	// One closed session (older) and one open session (newer).
	insert(`INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, ended_at, close_reason, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), $5, $6, 'logout', $7, $8)`,
		tenantA, siteID, deviceID, operatorID, now.Add(-2*time.Hour), now.Add(-1*time.Hour), employee, "Custody Tester")
	insert(`INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), $5, $6, $7)`,
		tenantA, siteID, deviceID, operatorID, now, employee, "Custody Tester")
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = $1", operatorID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()

	page, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{DeviceID: deviceID}, 10, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(page.Sessions) != 2 || page.Sessions[0].EndedAt != nil || page.Sessions[1].EndedAt == nil {
		t.Fatalf("newest-first open session expected, got %+v", page.Sessions)
	}
	if page.Sessions[0].OperatorEmployeeID != employee || page.Sessions[0].DeviceName != fmt.Sprintf("CUSTDEV-%d", suffix) {
		t.Fatalf("session identity wrong: %+v", page.Sessions[0])
	}
	if page.Sessions[0].DeviceID != deviceID || page.Sessions[0].SiteID != siteID {
		t.Fatalf("session device/site wrong: %+v", page.Sessions[0])
	}
	// The site's IANA zone travels with every row (the dashboard renders site-local times).
	if page.Sessions[0].SiteTimeZone != "Asia/Jakarta" {
		t.Fatalf("site time zone = %q, want Asia/Jakarta", page.Sessions[0].SiteTimeZone)
	}

	filtered, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{DeviceID: deviceID, ActiveOnly: true}, 10, "")
	if err != nil || len(filtered.Sessions) != 1 || filtered.Sessions[0].EndedAt != nil {
		t.Fatalf("active filter: %+v err=%v", filtered, err)
	}
	byEmployee, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{EmployeeID: employee}, 10, "")
	if err != nil || len(byEmployee.Sessions) != 2 {
		t.Fatalf("employee filter: %+v err=%v", byEmployee, err)
	}
	other, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{EmployeeID: "NOPE-NOPE"}, 10, "")
	if err != nil || len(other.Sessions) != 0 {
		t.Fatalf("unknown employee must be empty: %+v err=%v", other, err)
	}

	// Token paging walks both rows of this device exactly once.
	first, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{DeviceID: deviceID}, 1, "")
	if err != nil || len(first.Sessions) != 1 || first.NextToken == "" {
		t.Fatalf("first page: %+v err=%v", first, err)
	}
	second, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{DeviceID: deviceID}, 1, first.NextToken)
	if err != nil || len(second.Sessions) != 1 || second.NextToken != "" || second.Sessions[0].ID == first.Sessions[0].ID {
		t.Fatalf("second page: %+v err=%v", second, err)
	}
	// A session that opens between the two pages must not shift the window: the same token
	// still returns the same (older) row, never the one already seen or the brand-new one.
	// A closed (non-active) session keeps the one-active-per-device index happy while
	// still sorting above the open session because its started_at is later.
	insert(`INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, ended_at, close_reason, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), $5, $6, 'logout', $7, $8)`,
		tenantA, siteID, deviceID, operatorID, now.Add(time.Hour), now.Add(2*time.Hour), employee, "Custody Tester")
	again, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{DeviceID: deviceID}, 1, first.NextToken)
	if err != nil || len(again.Sessions) != 1 || again.Sessions[0].ID != second.Sessions[0].ID || again.Sessions[0].ID == first.Sessions[0].ID {
		t.Fatalf("page shifted after a newer session opened: %+v err=%v", again, err)
	}
	if _, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{}, 10, "bogus-token"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("bad token: %v", err)
	}

	// History is a snapshot (migration 0023): renaming the operator and changing the
	// employee id afterwards must not rewrite what was recorded at open time.
	if _, err := pMig.pool.Exec(bg, `UPDATE operator SET name = 'Renamed After The Fact', employee_id = $2 WHERE id = $1`,
		operatorID, employee+"X"); err != nil {
		t.Fatalf("rename operator: %v", err)
	}
	afterRename, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{DeviceID: deviceID}, 10, "")
	if err != nil || len(afterRename.Sessions) != 3 {
		t.Fatalf("list after rename: %+v err=%v", afterRename, err)
	}
	for _, sess := range afterRename.Sessions {
		if sess.OperatorName != "Custody Tester" || sess.OperatorEmployeeID != employee {
			t.Fatalf("history rewritten by rename: %+v", sess)
		}
	}
	// The employee filter reads the snapshot, so the ORIGINAL id still matches every row.
	bySnapshot, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{EmployeeID: employee}, 10, "")
	if err != nil || len(bySnapshot.Sessions) != 3 {
		t.Fatalf("snapshot employee filter: %+v err=%v", bySnapshot, err)
	}

	// Another tenant sees none of tenantA's custody (RLS isolation), even with the
	// same employee id filter.
	isolated, err := pApp.ListShiftSessions(ctx, tenantB, CustodyFilter{EmployeeID: employee}, 10, "")
	if err != nil || len(isolated.Sessions) != 0 {
		t.Fatalf("tenant isolation: %+v err=%v", isolated, err)
	}
	// Isolation without an explicit predicate on the filtered value: naming tenantA's
	// DEVICE under tenantB's session context returns nothing — RLS decides what is
	// visible, the filter only narrows within it.
	foreign, err := pApp.ListShiftSessions(ctx, tenantB, CustodyFilter{DeviceID: deviceID}, 10, "")
	if err != nil || len(foreign.Sessions) != 0 {
		t.Fatalf("foreign device filter leaked tenantA rows: %+v err=%v", foreign, err)
	}
	if _, err := pApp.ListShiftSessions(ctx, "not-a-uuid", CustodyFilter{}, 10, ""); !errors.Is(err, ErrInvalidTenant) {
		t.Fatalf("invalid tenant: %v", err)
	}
	// A malformed device filter is refused by the store itself (the ::uuid cast would 500).
	if _, err := pApp.ListShiftSessions(ctx, tenantA, CustodyFilter{DeviceID: "not-a-uuid"}, 10, ""); !errors.Is(err, ErrInvalidFilter) {
		t.Fatalf("malformed device filter err = %v, want ErrInvalidFilter", err)
	}
}

// The device read models must answer "is the device held?" (holder_present) truthfully
// without exposing the operator identity, which the HTTP layer redacts per ADR 0047.
// This pins the open-session EXISTS in the list query and the flag on GetDevice.
func TestDeviceReadModelsReportHolderPresent(t *testing.T) {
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
	suffix := time.Now().UnixNano()
	employee := fmt.Sprintf("HOLD-%d", suffix)
	var siteID, groupID, deviceID, operatorID string
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Holder site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Holder group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("HOLDDEV-%d", suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("device: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
		tenantA, siteID, employee, "Holder Tester").Scan(&operatorID); err != nil {
		t.Fatalf("operator: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = $1", operatorID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()

	// The group filter scopes the page to exactly this device.
	listOf := func() []Device {
		t.Helper()
		page, err := pApp.ListDevices(ctx, tenantA, Filter{GroupID: groupID}, 10, "")
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		return page.Devices
	}
	if devs := listOf(); len(devs) != 1 || devs[0].HolderPresent {
		t.Fatalf("free device must report holder_present=false, got %+v", devs)
	}

	if _, err := pMig.pool.Exec(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), now(), $5, $6)`,
		tenantA, siteID, deviceID, operatorID, employee, "Holder Tester"); err != nil {
		t.Fatalf("open shift: %v", err)
	}

	devs := listOf()
	if len(devs) != 1 || !devs[0].HolderPresent {
		t.Fatalf("held device must report holder_present=true, got %+v", devs)
	}
	d, err := pApp.GetDevice(ctx, tenantA, deviceID)
	if err != nil {
		t.Fatalf("get device: %v", err)
	}
	if !d.HolderPresent || d.CurrentShift == nil || d.CurrentShift.OperatorEmployeeID != employee {
		t.Fatalf("detail = holder=%v shift=%+v", d.HolderPresent, d.CurrentShift)
	}

	// Only an OPEN session counts: ending the shift frees the device again.
	if _, err := pMig.pool.Exec(bg, `UPDATE shift_session SET ended_at = now(), close_reason = 'logout'
		WHERE device_id = $1 AND ended_at IS NULL`, deviceID); err != nil {
		t.Fatalf("end shift: %v", err)
	}
	if devs := listOf(); len(devs) != 1 || devs[0].HolderPresent {
		t.Fatalf("closed shift must free the device, got %+v", devs)
	}
}

// Least privilege for custody (ADR 0009/0047): the runtime role closes sessions and
// acknowledges alerts, but must never rewrite session facts (started_at, operator), alert
// prose (summary), or even READ the operator PIN verifier. Permission denials are checked
// before RLS, so the probe does not need a tenant GUC; the allowed paths run under
// withTenant like production.
func TestLeastPrivilegeCustodyGrants(t *testing.T) {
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
	suffix := time.Now().UnixNano()
	var siteID, groupID, deviceID, operatorID, sessionID, alertID string
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Grant site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Grant group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("GRANTDEV-%d", suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("device: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("GRANT-%d", suffix), "Grant Tester").Scan(&operatorID); err != nil {
		t.Fatalf("operator: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), now(), $5, $6) RETURNING id::text`,
		tenantA, siteID, deviceID, operatorID, fmt.Sprintf("GRANT-%d", suffix), "Grant Tester").Scan(&sessionID); err != nil {
		t.Fatalf("session: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO alert (id, tenant_id, device_id, type, summary)
		VALUES (gen_random_uuid(), $1, $2, 'operator.unknown', 'grant probe') RETURNING id::text`,
		tenantA, deviceID).Scan(&alertID); err != nil {
		t.Fatalf("alert: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE id = $1", alertID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = $1", operatorID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()

	// A forbidden write or read must fail with insufficient_privilege (42501), which the
	// permission system answers before RLS is even consulted.
	mustDeny := func(label, sql string, args ...any) {
		t.Helper()
		if _, err := pApp.pool.Exec(bg, sql, args...); err == nil {
			t.Fatalf("%s: runtime role must not be allowed: %s", label, sql)
		} else {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("%s: err = %v, want insufficient_privilege (42501)", label, err)
			}
		}
	}
	mustDeny("read pin_verifier", `SELECT pin_verifier FROM operator WHERE id = $1`, operatorID)
	mustDeny("rewrite session start", `UPDATE shift_session SET started_at = started_at WHERE id = $1::uuid`, sessionID)
	mustDeny("rewrite alert summary", `UPDATE alert SET summary = summary WHERE id = $1::uuid`, alertID)

	// The allowed paths, under the ordinary tenant-scoped transaction: closing a session
	// touches exactly the end-of-session columns, acknowledging exactly the lifecycle ones.
	err = pApp.withTenantWrite(bg, tenantA, func(tx pgx.Tx) error {
		tag, err := tx.Exec(bg, `UPDATE shift_session SET ended_at = now(), close_reason = 'logout'
			 WHERE id = $1::uuid AND ended_at IS NULL`, sessionID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			t.Fatalf("session close touched %d rows", tag.RowsAffected())
		}
		tag, err = tx.Exec(bg, `UPDATE alert SET status = 'acknowledged', acknowledged_at = now()
			 WHERE id = $1::uuid AND status = 'open'`, alertID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			t.Fatalf("alert acknowledge touched %d rows", tag.RowsAffected())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("allowed custody writes: %v", err)
	}
}

// A device that goes offline mid-shift leaves a session no logout will ever close. After
// ShiftSessionMaxOpenHours the sweeper closes it as late_offline, with ended_at capped at
// started_at + the limit (the real end is unknown; the close_reason says so). Fresh open
// sessions and closed history are never touched. Each open session sits on its own device
// and its own operator: the partial unique indexes of 0001 allow exactly one of each.
func TestSweepStaleShiftSessions(t *testing.T) {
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
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	var siteID, groupID string
	deviceIDs := make([]string, 0, 3)
	operatorIDs := make([]string, 0, 2)
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Sweep site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Sweep group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	insertDevice := func(tag string) string {
		var id string
		if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
			VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
			tenantA, siteID, groupID, fmt.Sprintf("%s-%d", tag, suffix)).Scan(&id); err != nil {
			t.Fatalf("device %s: %v", tag, err)
		}
		deviceIDs = append(deviceIDs, id)
		return id
	}
	insertOperator := func(tag string) string {
		var id string
		if err := pMig.pool.QueryRow(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
			VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
			tenantA, siteID, fmt.Sprintf("%s-%d", tag, suffix), "Sweep Tester").Scan(&id); err != nil {
			t.Fatalf("operator %s: %v", tag, err)
		}
		operatorIDs = append(operatorIDs, id)
		return id
	}
	// Inserts one session and returns its id; startedAt is microsecond-truncated so the
	// capped end (started_at + 72h) can be asserted exactly.
	insertSession := func(devID, opID, employee string, started time.Time, ended *time.Time, reason *string) (string, time.Time) {
		started = started.Truncate(time.Microsecond)
		var id string
		if ended == nil {
			if err := pMig.pool.QueryRow(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
				VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), $5, $6, $7) RETURNING id::text`,
				tenantA, siteID, devID, opID, started, employee, "Sweep Tester").Scan(&id); err != nil {
				t.Fatalf("open session: %v", err)
			}
		} else {
			if err := pMig.pool.QueryRow(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, ended_at, close_reason, operator_employee_id, operator_name)
				VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), $5, $6, $7, $8, $9) RETURNING id::text`,
				tenantA, siteID, devID, opID, started, ended, reason, employee, "Sweep Tester").Scan(&id); err != nil {
				t.Fatalf("closed session: %v", err)
			}
		}
		return id, started
	}

	staleDev := insertDevice("SWEEPDEV1")
	freshDev := insertDevice("SWEEPDEV2")
	historyDev := insertDevice("SWEEPDEV3")
	staleOp := insertOperator("SWEEPOP1")
	freshOp := insertOperator("SWEEPOP2")
	staleID, staleStart := insertSession(staleDev, staleOp, fmt.Sprintf("SWEEPOP1-%d", suffix), now.Add(-100*time.Hour), nil, nil)
	freshID, _ := insertSession(freshDev, freshOp, fmt.Sprintf("SWEEPOP2-%d", suffix), now.Add(-1*time.Hour), nil, nil)
	closedStart := now.Add(-200 * time.Hour).Truncate(time.Microsecond)
	closedEnd := closedStart.Add(time.Hour)
	logout := "logout"
	historyID, _ := insertSession(historyDev, staleOp, fmt.Sprintf("SWEEPOP1-%d", suffix), closedStart, &closedEnd, &logout)
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = ANY($1::uuid[])", deviceIDs)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = ANY($1::uuid[])", operatorIDs)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = ANY($1::uuid[])", deviceIDs)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()

	n, err := pApp.SweepStaleShiftSessions(ctx, tenantA, now, 100)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 1 {
		t.Fatalf("sweep closed %d sessions, want 1", n)
	}
	var endedAt time.Time
	var reason string
	if err := pMig.pool.QueryRow(bg, `SELECT ended_at, close_reason FROM shift_session WHERE id = $1::uuid`, staleID).
		Scan(&endedAt, &reason); err != nil {
		t.Fatalf("read stale: %v", err)
	}
	if reason != "late_offline" {
		t.Fatalf("close_reason = %q, want late_offline", reason)
	}
	if want := staleStart.Add(ShiftSessionMaxOpenHours * time.Hour); !endedAt.Equal(want) {
		t.Fatalf("ended_at = %v, want capped at started_at+72h = %v", endedAt, want)
	}
	// A fresh open session stays open; a closed history row keeps its own end and reason.
	var stillOpen int
	if err := pMig.pool.QueryRow(bg, `SELECT count(*) FROM shift_session WHERE id = $1::uuid AND ended_at IS NULL`, freshID).Scan(&stillOpen); err != nil {
		t.Fatalf("read fresh: %v", err)
	}
	if stillOpen != 1 {
		t.Fatal("the fresh open session must not be closed")
	}
	var gotEnded time.Time
	var gotReason string
	if err := pMig.pool.QueryRow(bg, `SELECT ended_at, close_reason FROM shift_session WHERE id = $1::uuid`, historyID).
		Scan(&gotEnded, &gotReason); err != nil {
		t.Fatalf("read history: %v", err)
	}
	if !gotEnded.Equal(closedEnd) || gotReason != "logout" {
		t.Fatalf("history row changed: %v %q", gotEnded, gotReason)
	}
}

// A successful wipe destroyed the operator's session along with the device's memory
// (ADR 0032): acknowledging the wipe command closes the open session as wiped, in the
// same transaction as the ack. A failed wipe closes nothing.
func TestWipeAckClosesShiftSession(t *testing.T) {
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
	suffix := time.Now().UnixNano()
	var siteID, groupID string
	deviceIDs := make([]string, 0, 2)
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Wipe site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Wipe group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	insertDevice := func(tag string) string {
		var id string
		if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
			VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
			tenantA, siteID, groupID, fmt.Sprintf("%s-%d", tag, suffix)).Scan(&id); err != nil {
			t.Fatalf("device %s: %v", tag, err)
		}
		deviceIDs = append(deviceIDs, id)
		return id
	}
	wipedDev := insertDevice("WIPEDEV1")
	failedDev := insertDevice("WIPEDEV2")
	openSession := func(devID string) string {
		var operatorID, sessionID string
		if err := pMig.pool.QueryRow(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
			VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
			tenantA, siteID, fmt.Sprintf("WIPE-%s-%d", devID[:8], suffix), "Wipe Tester").Scan(&operatorID); err != nil {
			t.Fatalf("operator: %v", err)
		}
		if err := pMig.pool.QueryRow(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), now(), $5, $6) RETURNING id::text`,
			tenantA, siteID, devID, operatorID, fmt.Sprintf("WIPE-%s-%d", devID[:8], suffix), "Wipe Tester").Scan(&sessionID); err != nil {
			t.Fatalf("open session: %v", err)
		}
		return sessionID
	}
	wipeCommand := func(devID string) string {
		var id string
		if err := pMig.pool.QueryRow(bg, `INSERT INTO command (id, tenant_id, device_id, idempotency_key, command_type, status, sent_at, expires_at, created_by_type, created_by_identifier)
			VALUES (gen_random_uuid(), $1, $2, $3, 'wipe', 'sent', now(), now() + interval '1 hour', 'admin', 'wipe-session-test') RETURNING id::text`,
			tenantA, devID, fmt.Sprintf("wipe-%d-%s", suffix, devID[:8])).Scan(&id); err != nil {
			t.Fatalf("command: %v", err)
		}
		return id
	}
	succeededSession := openSession(wipedDev)
	succeededCmd := wipeCommand(wipedDev)
	failedSession := openSession(failedDev)
	failedCmd := wipeCommand(failedDev)
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = ANY($1::uuid[])", deviceIDs)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM command WHERE device_id = ANY($1::uuid[])", deviceIDs)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE employee_id LIKE 'WIPE-%' AND tenant_id = $1", tenantA)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = ANY($1::uuid[])", deviceIDs)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()

	if _, err := pApp.AcknowledgeCommand(ctx, tenantA, wipedDev, succeededCmd, "succeeded", "", time.Now().UTC()); err != nil {
		t.Fatalf("ack succeeded: %v", err)
	}
	var reason string
	var endedAt *time.Time
	if err := pMig.pool.QueryRow(bg, `SELECT ended_at, close_reason FROM shift_session WHERE id = $1::uuid`, succeededSession).
		Scan(&endedAt, &reason); err != nil {
		t.Fatalf("read wiped session: %v", err)
	}
	if endedAt == nil || reason != "wiped" {
		t.Fatalf("wipe ack must close the session as wiped, got ended=%v reason=%q", endedAt, reason)
	}

	// A failed wipe is not a wipe: the session stays open, still awaiting a logout.
	if _, err := pApp.AcknowledgeCommand(ctx, tenantA, failedDev, failedCmd, "failed", "wipe rejected by the device", time.Now().UTC()); err != nil {
		t.Fatalf("ack failed: %v", err)
	}
	var stillOpen int
	if err := pMig.pool.QueryRow(bg, `SELECT count(*) FROM shift_session WHERE id = $1::uuid AND ended_at IS NULL`, failedSession).Scan(&stillOpen); err != nil {
		t.Fatalf("read failed-wipe session: %v", err)
	}
	if stillOpen != 1 {
		t.Fatal("a failed wipe must not close the session")
	}
}

// Refused custody logins raise alerts, but a device retrying every minute must not flood
// the admin's queue: one open alert per device+type per hour (dedup), and the agent-supplied
// employee id is sanitized before it is quoted in the summary.
func TestCustodyAlertDedupAndSanitization(t *testing.T) {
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
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	var siteID, groupID, deviceID, operatorID string
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Alert site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	// A dedicated group: every named login is refused as a mode mismatch.
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'dedicated') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Alert group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("ALERTDEV-%d", suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("device: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = $1", operatorID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()
	ev := func(seq int64, id, payload string, at time.Time) AgentEvent {
		return AgentEvent{ClientEventID: id, Kind: "shift_login", Sequence: seq,
			Payload: json.RawMessage(payload), OccurredAt: at}
	}
	alertCount := func(alertType string) int {
		t.Helper()
		var n int
		if err := pMig.pool.QueryRow(bg, `SELECT count(*) FROM alert WHERE device_id = $1::uuid AND type = $2`,
			deviceID, alertType).Scan(&n); err != nil {
			t.Fatalf("alert count: %v", err)
		}
		return n
	}

	// A control character in the employee id must not reach the alert summary.
	results, _, err := pApp.UploadEvents(ctx, tenantA, deviceID, []AgentEvent{
		ev(1, "11111111-1111-4111-8111-111111111111", `{"operator":"BAD\u0007EMP-1"}`, now),
	}, now)
	if err != nil || results[0].Disposition != EventRejected || results[0].Reason != "unknown_operator" {
		t.Fatalf("sanitized refusal: %+v err=%v", results, err)
	}
	if alertCount("operator.unknown") != 1 {
		t.Fatalf("operator.unknown alerts=%d, want 1", alertCount("operator.unknown"))
	}
	var summary string
	if err := pMig.pool.QueryRow(bg, `SELECT summary FROM alert WHERE device_id = $1::uuid AND type = 'operator.unknown'`,
		deviceID).Scan(&summary); err != nil {
		t.Fatalf("read summary: %v", err)
	}
	if strings.ContainsRune(summary, '\u0007') || strings.Contains(summary, "BAD\u0007EMP-1") {
		t.Fatalf("alert summary kept a control character: %q", summary)
	}
	if !strings.Contains(summary, "BADEMP-1") {
		t.Fatalf("alert summary lost the sanitized id: %q", summary)
	}

	// A second refusal five minutes later dedups: one open alert per device+type per hour.
	results, _, err = pApp.UploadEvents(ctx, tenantA, deviceID, []AgentEvent{
		ev(2, "22222222-2222-4222-8222-222222222222", `{"operator":"BAD-EMP-2"}`, now.Add(5*time.Minute)),
	}, now.Add(5*time.Minute))
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("second refusal: %+v err=%v", results, err)
	}
	if got := alertCount("operator.unknown"); got != 1 {
		t.Fatalf("dedup failed: operator.unknown alerts=%d, want 1", got)
	}

	// After the hour the tap reopens: the next refusal raises a fresh alert.
	results, _, err = pApp.UploadEvents(ctx, tenantA, deviceID, []AgentEvent{
		ev(3, "33333333-3333-4333-8333-333333333333", `{"operator":"BAD-EMP-3"}`, now.Add(61*time.Minute)),
	}, now.Add(61*time.Minute))
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("hour-later refusal: %+v err=%v", results, err)
	}
	if got := alertCount("operator.unknown"); got != 2 {
		t.Fatalf("operator.unknown alerts=%d, want 2 after the dedup window", got)
	}

	// The mode-mismatch branch dedups the same way.
	if err := pMig.pool.QueryRow(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("ALERT-OP-%d", suffix), "Alert Tester").Scan(&operatorID); err != nil {
		t.Fatalf("operator: %v", err)
	}
	for i, at := range []time.Time{now.Add(2 * time.Hour), now.Add(2*time.Hour + 5*time.Minute)} {
		results, _, err = pApp.UploadEvents(ctx, tenantA, deviceID, []AgentEvent{
			ev(int64(4+i), fmt.Sprintf("44444444-4444-4333-8333-33333333333%d", i+1),
				`{"operator":"`+fmt.Sprintf("ALERT-OP-%d", suffix)+`"}`, at),
		}, at)
		if err != nil || results[0].Disposition != EventRejected || results[0].Reason != "unknown_operator" {
			t.Fatalf("mode-mismatch refusal %d: %+v err=%v", i, results, err)
		}
	}
	if got := alertCount("shift.not_shared_mode"); got != 1 {
		t.Fatalf("shift.not_shared_mode alerts=%d, want 1 (dedup)", got)
	}
}

// The usage report aggregates custody sessions per UTC day: closed sessions count their
// exact duration, an open session counts "so far" (up to the query moment), and days with
// no sessions are absent from the result. Buckets follow the server's UTC calendar — the
// conservative single-clock default recorded in open-questions.md.
func TestCustodyUsageAggregatesPerLocalDay(t *testing.T) {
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
	suffix := time.Now().UnixNano()
	// Day 1: 2026-01-10 UTC. Two closed sessions (1h and 2h) = 3h total, avg 1.5h.
	// Day 2: 2026-01-11 UTC. One open session started 30 min before `now`.
	day1 := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 1, 11, 0, 0, 0, 0, time.UTC)
	var siteID, groupID, deviceID, operatorID string
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Usage site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Usage group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("USAGEDEV-%d", suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("device: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("USAGE-%d", suffix), "Usage Tester").Scan(&operatorID); err != nil {
		t.Fatalf("operator: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = $1", operatorID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()
	open := func(clientEventID string, started, ended *time.Time) {
		if ended == nil {
			if _, err := pMig.pool.Exec(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
				VALUES (gen_random_uuid(), $1, $2, $3, $4, $5::uuid, $6, $7, $8)`,
				tenantA, siteID, deviceID, operatorID, clientEventID, started, "USAGE", "Usage Tester"); err != nil {
				t.Fatalf("open session: %v", err)
			}
		} else {
			if _, err := pMig.pool.Exec(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, ended_at, close_reason, operator_employee_id, operator_name)
				VALUES (gen_random_uuid(), $1, $2, $3, $4, $5::uuid, $6, $7, 'logout', $8, $9)`,
				tenantA, siteID, deviceID, operatorID, clientEventID, started, ended, "USAGE", "Usage Tester"); err != nil {
				t.Fatalf("closed session: %v", err)
			}
		}
	}
	h := func(d time.Time, dur time.Duration) *time.Time { t2 := d.Add(dur); return &t2 }
	started1 := day1.Add(1 * time.Hour)
	open("11111111-1111-4111-8111-111111111111", &started1, h(started1, 1*time.Hour))
	started2 := day1.Add(5 * time.Hour)
	open("22222222-2222-4222-8222-222222222222", &started2, h(started2, 2*time.Hour))
	queryNow := day2.Add(30 * time.Minute)
	started3 := queryNow.Add(-30 * time.Minute)
	open("33333333-3333-4333-8333-333333333333", &started3, nil)
	// A night shift: 2026-01-10 20:00 UTC is 2026-01-11 03:00 in Asia/Jakarta, the zone of
	// every site of this tenant. It belongs to the 11th, where a UTC bucket would misfile it.
	started4 := day1.Add(20 * time.Hour)
	open("44444444-4444-4444-8444-444444444444", &started4, h(started4, 1*time.Hour))
	if zone, err := pApp.UsageTimeZone(ctx, tenantA); err != nil || zone != "Asia/Jakarta" {
		t.Fatalf("usage zone = %q, %v; want Asia/Jakarta", zone, err)
	}

	days, err := pApp.CustodyUsage(ctx, tenantA, day1, day2, queryNow)
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if len(days) != 2 {
		t.Fatalf("days = %+v, want 2", days)
	}
	if days[0].Date != "2026-01-10" || days[0].Sessions != 2 {
		t.Fatalf("day1 = %+v", days[0])
	}
	if days[0].TotalSeconds != 3*3600 || days[0].AvgSeconds != 1.5*3600 {
		t.Fatalf("day1 durations = %v/%v, want 10800/5400", days[0].TotalSeconds, days[0].AvgSeconds)
	}
	if days[1].Date != "2026-01-11" || days[1].Sessions != 2 {
		t.Fatalf("day2 = %+v, want the open session plus the local-night shift", days[1])
	}
	if days[1].TotalSeconds != 1800+3600 {
		t.Fatalf("day2 counted %v, want 5400 (night shift 1h + open session so far)", days[1].TotalSeconds)
	}
}

// The operator CRUD (wave task 16A): every write lands with an audit row in the same
// transaction, the employee id is unique per tenant (409 via ErrOperatorExists), an
// operator with custody history cannot be deleted (FK RESTRICT -> ErrOperatorInUse), and
// the runtime role can never write (or read) pin_verifier.
func TestOperatorCrudWithLeastPrivilegeRole(t *testing.T) {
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
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	actor := AuditActor{Kind: "admin", Identifier: fmt.Sprintf("operator-crud-%d@example.com", suffix), ID: "00000000-0000-0000-0000-0000000000aa"}
	var siteID string
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("OpCRUD site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE operator_id IN (SELECT id FROM operator WHERE employee_id LIKE 'OPCRUD-%')")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE employee_id LIKE 'OPCRUD-%'")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()

	dept := "Packaging"
	created, err := pApp.CreateOperator(ctx, tenantA, Operator{
		SiteID: siteID, EmployeeID: fmt.Sprintf("OPCRUD-%d", suffix), Name: "Crud Tester",
		Department: &dept, Active: true,
	}, actor, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID == "" || created.EmployeeID != fmt.Sprintf("OPCRUD-%d", suffix) || created.Active != true {
		t.Fatalf("created = %+v", created)
	}
	// The create is audited in the same transaction.
	auditCount := func(action string) int {
		t.Helper()
		var n int
		if err := pMig.pool.QueryRow(bg, `SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = $2`,
			actor.Identifier, action).Scan(&n); err != nil {
			t.Fatalf("audit count: %v", err)
		}
		return n
	}
	if got := auditCount("operator.create"); got != 1 {
		t.Fatalf("operator.create audit rows = %d, want 1", got)
	}

	// Duplicate employee id: 409 semantics.
	if _, err := pApp.CreateOperator(ctx, tenantA, Operator{
		SiteID: siteID, EmployeeID: created.EmployeeID, Name: "Duplicate", Active: true,
	}, actor, now); !errors.Is(err, ErrOperatorExists) {
		t.Fatalf("duplicate err = %v, want ErrOperatorExists", err)
	}

	// List inside the tenant finds it; another tenant sees nothing (RLS).
	page, err := pApp.ListOperators(ctx, tenantA, siteID, 10, "")
	if err != nil || len(page.Operators) != 1 || page.Operators[0].ID != created.ID {
		t.Fatalf("list = %+v err=%v", page, err)
	}
	if _, err := pApp.ListOperators(ctx, tenantA, "not-a-uuid", 10, ""); !errors.Is(err, ErrInvalidFilter) {
		t.Fatalf("malformed site filter err = %v, want ErrInvalidFilter", err)
	}
	other := "00000000-0000-0000-0000-000000000012"
	foreign, err := pApp.ListOperators(ctx, other, siteID, 10, "")
	if err != nil || len(foreign.Operators) != 0 {
		t.Fatalf("foreign tenant leaked operators: %+v err=%v", foreign, err)
	}

	// Update (rename + deactivate) lands and is audited.
	falsy := false
	updated, err := pApp.UpdateOperator(ctx, tenantA, created.ID, OperatorPatch{
		Name: strPtrO("Renamed Tester"), Active: &falsy,
	}, actor, now.Add(time.Minute))
	if err != nil || updated.Name != "Renamed Tester" || updated.Active {
		t.Fatalf("update = %+v err=%v", updated, err)
	}
	if got := auditCount("operator.update"); got != 1 {
		t.Fatalf("operator.update audit rows = %d, want 1", got)
	}
	if _, err := pApp.UpdateOperator(ctx, tenantA, "00000000-0000-0000-0000-0000000000e2", OperatorPatch{Name: strPtrO("Ghost")}, actor, now); !errors.Is(err, ErrOperatorNotFound) {
		t.Fatalf("update missing err = %v, want ErrOperatorNotFound", err)
	}

	// An operator referenced by custody history cannot be deleted (FK RESTRICT).
	var groupID, deviceID string
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("OpCRUD group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("OPCRUDDEV-%d", suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("device: %v", err)
	}
	defer func() { _, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", deviceID) }()
	defer func() { _, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID) }()
	if _, err := pMig.pool.Exec(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4::uuid, gen_random_uuid(), now(), $5, $6)`,
		tenantA, siteID, deviceID, created.ID, created.EmployeeID, "Renamed Tester"); err != nil {
		t.Fatalf("open session: %v", err)
	}
	if err := pApp.DeleteOperator(ctx, tenantA, created.ID, actor, now); !errors.Is(err, ErrOperatorInUse) {
		t.Fatalf("delete in-use err = %v, want ErrOperatorInUse", err)
	}
	// Free the reference, then delete: audited once.
	if _, err := pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = $1", deviceID); err != nil {
		t.Fatalf("close session: %v", err)
	}
	if err := pApp.DeleteOperator(ctx, tenantA, created.ID, actor, now); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := auditCount("operator.delete"); got != 1 {
		t.Fatalf("operator.delete audit rows = %d, want 1", got)
	}
	if err := pApp.DeleteOperator(ctx, tenantA, created.ID, actor, now); !errors.Is(err, ErrOperatorNotFound) {
		t.Fatalf("delete missing err = %v, want ErrOperatorNotFound", err)
	}

	// The grant probe: pin_verifier is neither writable nor updatable through the runtime
	// role (42501, checked before RLS).
	if _, err := pApp.pool.Exec(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name, pin_verifier)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'OPCRUD-PIN', 'Probe', 'verifier')`, tenantA, siteID); err == nil {
		t.Fatal("pin_verifier must not be insertable by the runtime role")
	}
}

func strPtrO(v string) *string { return &v }
