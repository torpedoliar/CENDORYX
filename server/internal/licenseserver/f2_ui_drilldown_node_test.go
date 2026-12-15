package licenseserver

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// TestUIInstallationDrilldownRendering executes the real embedded app.js against a live
// httptest server and drives the customer -> server drill-down: the customer group renders a
// disconnected server as "Terputus" (never dead), clicking the row opens the detail panel, and
// the activity sub-tab renders old -> current state from the stored diff.
func TestUIInstallationDrilldownRendering(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}

	h := newTestHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)
	opCookie := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	if rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Drill UI Cust"}, opCookie); rec.Code != http.StatusCreated {
		t.Fatalf("seed customer = %d %s", rec.Code, rec.Body.String())
	}

	// Seed a registered installation whose last check-in is 30h old -> disconnected.
	pub, _, fp := newInstKeys(t)
	instUUID := newUUIDString()
	ctx := context.Background()
	custs, err := h.store.ListCustomers(ctx)
	if err != nil || len(custs) == 0 {
		t.Fatalf("ListCustomers = %d, %v", len(custs), err)
	}
	regCode, err := h.store.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: custs[0].ID, CodeHash: sha256HexString("CDX-REG-UIDRL-00001"), ExpiresAt: h.now.Add(time.Hour),
	}, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.RedeemRegistrationCode(ctx, regCode.CodeHash, RegistrationPayload{
		InstanceID: instUUID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp, Name: "Drill Server",
	}, "10.1.1.1", h.now); err != nil {
		t.Fatalf("RedeemRegistrationCode: %v", err)
	}
	// Two health-bearing check-ins so the activity trail has a diff, then age the server 30h.
	for i, health := range []ReportedHealth{validHealth(), func() ReportedHealth { x := validHealth(); x.LastBackupStatus = "failed"; return x }()} {
		at := h.now.Add(time.Duration(i) * time.Minute)
		if _, err := h.store.RecordCheckIn(ctx, CheckInPayload{
			InstanceID: instUUID, KeyFingerprint: fp, ServerVersion: "0.2." + strconv.Itoa(7+i), SeatsUsed: 5 + i,
			Timestamp: at.Format(time.RFC3339), Health: &health,
		}, "10.1.1.1", at); err != nil {
			t.Fatalf("RecordCheckIn %d: %v", i, err)
		}
	}
	h.now = h.now.Add(30 * time.Hour)

	server := httptest.NewServer(h.handler)
	defer server.Close()

	script := drilldownScript + "\n" + uiNodePrelude
	cmd := exec.Command(nodeBin, "-e", script, server.URL, h.opEmail, h.opPass, h.opTOTP, strconv.FormatInt(h.now.Unix(), 10))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("UI drill-down check failed:\n%s\nerr: %v", string(out), err)
	}
}

// drilldownScript runs after uiNodePrelude has logged the operator in. The prelude keeps its
// DOM helpers inside main(), so the drill-down script rebuilds its own lookup table from the
// elements the fake DOM already holds via the app's renders.
const drilldownScript = `
async function afterLogin(dom) {
  const getEl = dom.getEl;
  const host = getEl('installations-by-customer');
  assert(host.children.length >= 1, 'customer group must render');
  const group = host.children.find((g) => g.tagName === 'SECTION');
  assert(group, 'customer group section missing');

  // Find the server row and click it.
  const table = group.children.find((c) => c.tagName === 'DIV').children.find((c) => c.tagName === 'TABLE');
  const tbody = table.children.find((c) => c.tagName === 'TBODY');
  assert(tbody.children.length === 1, 'exactly one server row, got ' + tbody.children.length);
  const row = tbody.children[0];
  const rowText = row.children.map((c) => (c.textContent || '') + (c.children || []).map((g) => g.textContent || '').join('')).join('|');
  assert(rowText.includes('Terputus'), 'stale server must read Terputus, got: ' + rowText);
  assert(!rowText.includes('Mati'), 'stale server must never read Mati');

  await row.onclick();
  await new Promise((r) => setTimeout(r, 120));

  const detail = getEl('installation-detail');
  assert(!detail.classList.contains('hidden'), 'detail panel must open');
  const summary = getEl('inst-summary-meta');
  const summaryText = (summary.textContent || '') + summary.children.map((c) => c.textContent || '').join('');
  assert(summaryText.includes('Terputus'), 'summary must show Terputus: ' + summaryText);
  const note = getEl('connection-note');
  assert((note.textContent || '').includes('Putus koneksi tidak berarti server mati'), 'connection note missing');

  // Activity tab: old -> current state from the stored checkin_diff.
  getEl('inst-tab-activity').listeners.click[0]();
  const activityBody = getEl('inst-activity-table').querySelector('tbody');
  assert(activityBody.children.length === 1, 'one activity row expected, got ' + activityBody.children.length);
  const actText = JSON.stringify(activityBody.children[0].children.map((c) => (c.textContent || '') + (c.children || []).map((g) => g.textContent || '').join('')));
  assert(actText.includes('checkin_diff'), 'activity kind missing: ' + actText);
  assert(actText.includes('seats used'), 'snapshot diff keys missing: ' + actText);
  assert(actText.includes('0.2.7') && actText.includes('0.2.8'), 'old -> current versions missing: ' + actText);

  console.log('DRILLDOWN-OK');
}
`
