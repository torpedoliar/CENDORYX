package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

func TestUIUpgradePlanAndBannersMarkup(t *testing.T) {
	html := readEmbeddedFile(t, "ui/index.html")
	for _, needle := range []string{
		`id="lw-stepup"`,
		`id="lw-password"`,
		`id="lw-totp"`,
		`id="inst-license-banners"`,
		`id="inst-packages-section"`,
		`id="inst-packages-table"`,
		`id="inst-packages-empty"`,
		`id="inst-sets-section"`,
		`id="inst-sets-table"`,
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("ui/index.html missing %s", needle)
		}
	}

	js := readEmbeddedFile(t, "ui/app.js")
	for _, needle := range []string{
		"/license-plan",
		"/packages",
		"/license-sets",
		"acknowledge_downgrade",
		"confirm_conversion",
		"sequence_conflict",
		"legacy_mdm_single_package",
		"legacy_mdm_on_v3",
		"grace_forfeited_until",
		"mdm_ahead",
		"set_conflict",
		"openPackageVoidDialog",
	} {
		if !strings.Contains(js, needle) {
			t.Fatalf("ui/app.js missing %s", needle)
		}
	}
}

func TestUIFaseBStackedPackagesWizardAndDetail(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}

	h := newTestHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)
	opCookie := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	cRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Stacked UI Cust"}, opCookie)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", cRec.Code, cRec.Body.String())
	}
	var cust Customer
	_ = json.Unmarshal(cRec.Body.Bytes(), &cust)

	var rc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 60}, opCookie).Body.Bytes(), &rc)

	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	regReq, _ := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: rc.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Name: "UI Stacked Node", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if r := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); r.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", r.Code, r.Body.String())
	}

	// Simulate an initial capable 0.3.0 check-in so supports_v3=true.
	ctrlMux := http.NewServeMux()
	ctrlMux.HandleFunc("POST /__test/advance-totp", func(w http.ResponseWriter, r *http.Request) {
		h.advance(30 * time.Second)
		h.mu.Lock()
		unix := h.now.Unix()
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"unix":` + strconv.FormatInt(unix, 10) + `}`))
	})
	ctrlMux.Handle("/", h.handler)

	srv := httptest.NewServer(ctrlMux)
	defer srv.Close()

	ident := identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	if _, err := CheckInWithCaps(context.Background(), srv.URL, ident, CheckInPayload{
		ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
	}, h.authority.KeyRing(), TrustCapsSpec{Ring: h.authority.KeyRing()}, &LicenseCapsSpec{
		Formats: []int{2, license.SetFormatVersion},
	}); err != nil {
		t.Fatalf("capable check-in = %v", err)
	}

	// Advance 30s before login so Node's login TOTP doesn't collide with any Go step.
	h.advance(30 * time.Second)

	faseBScript := `
const CUST_ID = ` + strconv.Quote(cust.ID) + `;
const INST_ID = ` + strconv.Quote(instID) + `;

function collectText(node) {
  if (!node) return '';
  let s = node.textContent || '';
  for (const c of (node.children || [])) s += ' ' + collectText(c);
  return s;
}
function findAll(node, pred, out = []) {
  if (!node) return out;
  if (pred(node)) out.push(node);
  for (const c of (node.children || [])) findAll(c, pred, out);
  return out;
}
async function tick(n = 8) {
  for (let i = 0; i < n; i++) await new Promise((r) => setTimeout(r, 15));
}
async function freshTOTP() {
  const res = await fetch(BASE + '/__test/advance-totp', { method: 'POST', headers: { Origin: BASE } });
  const j = await res.json();
  return totp(OP_TOTP, j.unix);
}

async function afterLogin(dom) {
  const { getEl, requestedPaths } = dom;
  async function navHash(hash) {
    dom.window.location.hash = hash;
    for (const fn of (dom.window.listeners['hashchange'] || [])) fn();
    await tick(8);
  }
  await navHash('#customer/' + CUST_ID);

  // 1. Issue base 25 essential annual via Wizard (uses /license-plan and step-up #lw-password + #lw-totp).
  const custRows = findAll(getEl('installations-by-customer'), (n) => n.tagName === 'TR' && n.onclick);
  assert(custRows.length === 1, 'expected 1 installation row');
  const issueBtn = findAll(custRows[0], (n) => n.tagName === 'BUTTON' && /Terbitkan/i.test(n.textContent))[0];
  assert(issueBtn, 'expected Terbitkan button on unlicensed installation');
  issueBtn.onclick({ stopPropagation() {} });
  await tick(6);
  // Step 2 -> 3
  assert(getEl('lw-title').textContent.includes('Jenis'), 'expected step 2 title, got ' + getEl('lw-title').textContent);
  await getEl('lw-next').onclick();
  await tick(6);
  // Step 3 -> Step 4 (triggers POST /license-plan)
  const inputs3 = findAll(getEl('lw-body'), (n) => n.tagName === 'INPUT');
  inputs3[0].value = '25';
  inputs3[0].oninput();
  const selects3 = findAll(getEl('lw-body'), (n) => n.tagName === 'SELECT');
  selects3[0].value = 'essential';
  selects3[0].onchange();
  await getEl('lw-next').onclick();
  await tick(8);
  assert(requestedPaths.some((p) => p.includes('/license-plan')), 'expected /license-plan call');
  assert(!getEl('lw-stepup').classList.contains('hidden'), 'step-up container must be visible on step 4');
  assert(collectText(getEl('lw-body')).includes('Sesudah (v3 · seq 1)'), 'expected v3 diff table header on step 4');
  getEl('lw-password').value = OP_PASS;
  getEl('lw-totp').value = await freshTOTP();
  await getEl('lw-next').onclick();
  await tick(10);
  assert(!getEl('lw-done').classList.contains('hidden'), 'wizard should reach done after base issue; err=' + getEl('lw-error').textContent);
  assert(collectText(getEl('lw-done')).includes('Sequence #1'), 'expected Sequence #1 in done view');

  // 2. Add stacked seats (+15) via Wizard.
  await navHash('#customer/' + CUST_ID);
  const custRows2 = findAll(getEl('installations-by-customer'), (n) => n.tagName === 'TR' && n.onclick);
  custRows2[0].onclick();
  await tick(8);
  getEl('inst-tab-license').onclick();
  await tick(4);
  const manageBtn = findAll(getEl('inst-license-summary'), (n) => n.tagName === 'BUTTON' && /Kelola/.test(n.textContent))[0];
  assert(manageBtn, 'expected Kelola / tambah paket button for v3 summary');
  manageBtn.onclick();
  await tick(8);
  // Step 1 -> Step 2 (wait for packages to finish loading inside wizard)
  await getEl('lw-next').onclick();
  await tick(8);
  const radios = findAll(getEl('lw-body'), (n) => n.tagName === 'INPUT' && n.name === 'lw-kind');
  const seatsRadio = radios[2]; // new, renew, seats, edition, trial
  assert(!seatsRadio.disabled, 'seats package kind must be enabled on supports_v3 installation');
  seatsRadio.checked = true;
  seatsRadio.onchange();
  await getEl('lw-next').onclick();
  await tick(4);
  const seatDeltaInput = findAll(getEl('lw-body'), (n) => n.tagName === 'INPUT')[0];
  seatDeltaInput.value = '15';
  seatDeltaInput.oninput();
  await getEl('lw-next').onclick();
  await tick(8);
  assert(collectText(getEl('lw-body')).includes('40'), 'expected 25 + 15 = 40 total seats in plan diff');
  getEl('lw-password').value = OP_PASS;
  getEl('lw-totp').value = await freshTOTP();
  await getEl('lw-next').onclick();
  await tick(10);
  assert(collectText(getEl('lw-done')).includes('Sequence #2'), 'expected Sequence #2 after seats package');

  // 3. Add stacked edition (enterprise) via Wizard.
  await navHash('#customer/' + CUST_ID);
  findAll(getEl('installations-by-customer'), (n) => n.tagName === 'TR' && n.onclick)[0].onclick();
  await tick(8);
  findAll(getEl('inst-license-summary'), (n) => n.tagName === 'BUTTON' && /Kelola/.test(n.textContent))[0].onclick();
  await tick(8);
  await getEl('lw-next').onclick();
  await tick(8);
  const edRadio = findAll(getEl('lw-body'), (n) => n.tagName === 'INPUT' && n.name === 'lw-kind')[3];
  assert(!edRadio.disabled, 'edition package kind must be enabled when base < enterprise');
  edRadio.checked = true;
  edRadio.onchange();
  await getEl('lw-next').onclick();
  await tick(4);
  const edSel = findAll(getEl('lw-body'), (n) => n.tagName === 'SELECT')[0];
  edSel.value = 'enterprise';
  edSel.onchange();
  await getEl('lw-next').onclick();
  await tick(8);
  assert(collectText(getEl('lw-body')).includes('Enterprise'), 'expected Enterprise in plan diff');
  getEl('lw-password').value = OP_PASS;
  getEl('lw-totp').value = await freshTOTP();
  await getEl('lw-next').onclick();
  await tick(10);
  assert(collectText(getEl('lw-done')).includes('Sequence #3'), 'expected Sequence #3 after edition package');

  // 4. Downgrade renew (base 25 -> 10 seats) requires #lw-ack-downgrade checkbox!
  await navHash('#customer/' + CUST_ID);
  findAll(getEl('installations-by-customer'), (n) => n.tagName === 'TR' && n.onclick)[0].onclick();
  await tick(8);
  findAll(getEl('installations-by-customer'), (n) => n.tagName === 'BUTTON' && /Perpanjang/.test(n.textContent))[0].onclick({ stopPropagation() {} });
  await tick(8);
  await getEl('lw-next').onclick();
  await tick(4);
  const renewSeatsInput = findAll(getEl('lw-body'), (n) => n.tagName === 'INPUT')[0];
  renewSeatsInput.value = '10';
  renewSeatsInput.oninput();
  await getEl('lw-next').onclick();
  await tick(8);
  const ackCB = findAll(getEl('lw-body'), (n) => n.id === 'lw-ack-downgrade')[0];
  assert(ackCB, 'expected #lw-ack-downgrade checkbox for seat reduction');
  getEl('lw-password').value = OP_PASS;
  getEl('lw-totp').value = await freshTOTP();
  await getEl('lw-next').onclick(); // unchecked -> blocked client-side!
  assert(getEl('lw-error').textContent.includes('Centang'), 'unchecked downgrade must block submit');
  ackCB.checked = true;
  ackCB.onchange();
  await getEl('lw-next').onclick();
  await tick(10);
  assert(collectText(getEl('lw-done')).includes('Sequence #4'), 'expected Sequence #4 after downgrade renew');

  // 5. Inspect installation detail packages table (3 active packages) & sets table, then void all down to last package warning!
  await navHash('#customer/' + CUST_ID);
  findAll(getEl('installations-by-customer'), (n) => n.tagName === 'TR' && n.onclick)[0].onclick();
  await tick(10);
  getEl('inst-tab-license').onclick();
  await tick(4);
  const pkgRows = findAll(getEl('inst-packages-table'), (n) => n.tagName === 'TR').slice(1);
  assert(pkgRows.length === 3, 'expected 3 packages in #inst-packages-table, got ' + pkgRows.length);
  const setsText = collectText(getEl('inst-sets-table'));
  assert(setsText.includes('#4') && setsText.includes('#1'), 'expected sequence history #4..#1');

  for (let i = 0; i < 3; i++) {
    const voidBtns = findAll(getEl('inst-packages-table'), (n) => n.tagName === 'BUTTON' && n.textContent === 'Void');
    assert(voidBtns.length >= 1, 'expected Void button for remaining active package #' + i);
    await voidBtns[0].onclick();
    await tick(6);
    const warnTxt = collectText(getEl('void-modal-warn-text'));
    if (voidBtns.length === 1) {
      assert(warnTxt.includes('paket aktif terakhir'), 'expected last package warning on final void, got ' + warnTxt);
    }
    getEl('void-reason').value = 'UI void #' + i;
    getEl('void-password').value = OP_PASS;
    getEl('void-totp').value = await freshTOTP();
    getEl('void-confirm').checked = true;
    await getEl('void-form').dispatch('submit');
    await tick(10);
    assert(getEl('void-modal').classList.contains('hidden'), 'void modal must close on success; err=' + getEl('void-modal-error').textContent);
  }
  const activeVoidBtns = findAll(getEl('inst-packages-table'), (n) => n.tagName === 'BUTTON' && n.textContent === 'Void');
  assert(activeVoidBtns.length === 0, 'all packages should now be voided (0 active Void buttons)');
}
`

	cmd := exec.Command(nodeBin, "-e", faseBScript+"\n"+uiNodePrelude, srv.URL, h.opEmail, h.opPass, h.opTOTP, strconv.FormatInt(h.now.Unix(), 10))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Fase B Node UI test failed: %v\n%s", err, string(out))
	}
}
