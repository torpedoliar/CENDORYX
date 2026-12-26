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

  // 1. Lisensi pertama: 25 jatah Essential lewat formulir "Beri lisensi".
  const custRows = findAll(getEl('installations-by-customer'), (n) => n.tagName === 'TR' && n.onclick);
  assert(custRows.length === 1, 'expected 1 installation row');
  const rowIssue = () => findAll(getEl('installations-by-customer'), (n) => n.tagName === 'BUTTON' && n.textContent === 'Beri lisensi')[0];
  const body = () => getEl('lw-body');
  const kind = (id) => findAll(body(), (n) => n.tagName === 'INPUT' && n.name === 'lw-kind' && n.value === id)[0];
  const seatsInput = () => findAll(body(), (n) => n.tagName === 'INPUT' && n.type === 'number')[0];
  const editionSelect = () => findAll(body(), (n) => n.tagName === 'SELECT' && n.options.some((o) => o.value === 'enterprise'))[0];
  const summary = () => collectText(getEl('lw-summary'));
  async function open() {
    await navHash('#customer/' + CUST_ID);
    rowIssue().onclick({ stopPropagation() {} });
    await tick(10);
  }
  async function send() {
    getEl('lw-password').value = OP_PASS;
    getEl('lw-totp').value = await freshTOTP();
    await getEl('lw-next').dispatch('click');
    await tick(10);
  }
  async function done(label) {
    assert(!getEl('lw-done').classList.contains('hidden'), label + ' should reach done; err=' + getEl('lw-error').textContent);
    assert(collectText(getEl('lw-done')).includes('sudah dibuat'), label + ' done text: ' + collectText(getEl('lw-done')));
  }

  await open();
  assert(kind('new') && !kind('renew'), 'unlicensed server offers Baru, not Perpanjang');
  assert(collectText(body()).includes('Kenapa pilihan lain tidak ada?'), 'unavailable kinds are explained');
  assert(!/\(base\)|paket dasar/.test(collectText(body())), 'no technical package wording');
  seatsInput().value = '25';
  seatsInput().oninput();
  editionSelect().value = 'essential';
  editionSelect().onchange();
  await tick(30);
  assert(requestedPaths.some((p) => p.includes('/license-plan')), 'expected /license-plan call');
  assert(summary().includes('Yang akan terjadi') && summary().includes('25'), 'summary before sending: ' + summary());
  assert(!getEl('lw-stepup').classList.contains('hidden'), 'step-up container must be visible');
  await send();
  await done('base issue');

  // 2. Tambah jatah (+15).
  await open();
  kind('seats').onchange();
  seatsInput().value = '15';
  seatsInput().oninput();
  await tick(30);
  assert(summary().includes('40'), 'expected 25 + 15 = 40 total seats: ' + summary());
  await send();
  await done('seats package');

  // 3. Tambah edisi (Enterprise).
  await open();
  kind('edition').onchange();
  editionSelect().value = 'enterprise';
  editionSelect().onchange();
  await tick(30);
  assert(summary().includes('Enterprise'), 'expected Enterprise in summary: ' + summary());
  await send();
  await done('edition package');

  // 4. Perpanjang dengan jatah turun (25 -> 10) wajib disetujui.
  await open();
  kind('renew').onchange();
  await tick(10);
  seatsInput().value = '10';
  seatsInput().oninput();
  await tick(30);
  const ackCB = findAll(getEl('lw-summary'), (n) => n.id === 'lw-ack-downgrade')[0];
  assert(ackCB, 'expected #lw-ack-downgrade checkbox for seat reduction: ' + summary());
  await send(); // belum dicentang -> ditahan di browser
  assert(getEl('lw-error').textContent.includes('Centang'), 'unchecked downgrade must block submit: ' + getEl('lw-error').textContent);
  ackCB.checked = true;
  ackCB.onchange();
  await send();
  await done('downgrade renew');

  // 5. Inspect installation detail packages table (3 active packages) & sets table, then void all down to last package warning!
  await navHash('#customer/' + CUST_ID);
  findAll(getEl('installations-by-customer'), (n) => n.tagName === 'TR' && n.onclick)[0].onclick();
  await tick(10);
  await getEl('inst-tab-license').dispatch('click');
  await tick(4);
  const pkgRows = findAll(getEl('inst-packages-table'), (n) => n.tagName === 'TR');
  assert(pkgRows.length === 3, 'expected 3 packages in #inst-packages-table, got ' + pkgRows.length + ': ' + pkgRows.map(collectText).join(' / '));
  const setsText = collectText(getEl('inst-sets-table'));
  assert(setsText.includes('#4') && setsText.includes('#1'), 'expected sequence history #4..#1');

  for (let i = 0; i < 3; i++) {
    const voidBtns = findAll(getEl('inst-packages-table'), (n) => n.tagName === 'BUTTON' && n.textContent === 'Batalkan');
    assert(voidBtns.length >= 1, 'expected Batalkan button for remaining active package #' + i);
    await voidBtns[0].onclick();
    await tick(6);
    const warnTxt = collectText(getEl('void-modal-warn-text'));
    assert(warnTxt.includes('Sesudah dibatalkan'), 'the dialog states what the cancel leaves behind: ' + warnTxt);
    if (voidBtns.length === 1) {
      assert(warnTxt.includes('lisensi aktif terakhir'), 'expected last package warning on final void, got ' + warnTxt);
      assert(warnTxt.includes('MDM hanya bisa dibaca'), 'last cancel: read-only must be named: ' + warnTxt);
    }
    getEl('void-reason').value = 'UI void #' + i;
    getEl('void-password').value = OP_PASS;
    getEl('void-totp').value = await freshTOTP();
    getEl('void-confirm').checked = true;
    await getEl('void-form').dispatch('submit');
    await tick(10);
    assert(getEl('void-modal').classList.contains('hidden'), 'void modal must close on success; err=' + getEl('void-modal-error').textContent);
  }
  const activeVoidBtns = findAll(getEl('inst-packages-table'), (n) => n.tagName === 'BUTTON' && n.textContent === 'Batalkan');
  assert(activeVoidBtns.length === 0, 'all packages should now be voided (0 active Batalkan buttons)');
}
`

	cmd := exec.Command(nodeBin, "-e", faseBScript+"\n"+uiNodePrelude+registrationPanelScript, srv.URL, h.opEmail, h.opPass, h.opTOTP, strconv.FormatInt(h.now.Unix(), 10))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Fase B Node UI test failed: %v\n%s", err, string(out))
	}
}
