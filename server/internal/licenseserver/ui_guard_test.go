package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

// Every password, key, and 6-digit code field must be listed in SECRET_INPUTS so it is emptied
// on every way out of its form.
func TestUIEverySecretInputIsCleared(t *testing.T) {
	html := readEmbeddedFile(t, "ui/index.html")
	js := readEmbeddedFile(t, "ui/app.js")
	list := regexp.MustCompile(`(?s)const SECRET_INPUTS = \[(.*?)\];`).FindStringSubmatch(js)
	if list == nil {
		t.Fatal("app.js has no SECRET_INPUTS list")
	}
	tag := regexp.MustCompile(`(?s)<input\b[^>]*>`)
	id := regexp.MustCompile(`\bid="([^"]+)"`)
	found := 0
	for _, in := range tag.FindAllString(html, -1) {
		m := id.FindStringSubmatch(in)
		if m == nil {
			continue
		}
		secret := strings.Contains(in, `type="password"`) || strings.Contains(in, `maxlength="6"`)
		if !secret {
			continue
		}
		found++
		if !strings.Contains(list[1], "'"+m[1]+"'") {
			t.Errorf("secret input #%s is not in SECRET_INPUTS", m[1])
		}
	}
	if found < 20 {
		t.Fatalf("only %d secret inputs found; the scan is broken", found)
	}
}

type guardFixture struct {
	startHash string
	h         *testHarness
	srv       *httptest.Server
	cust      Customer
	instID    string
	cookie    *http.Cookie
}

// newGuardFixture: one customer with one MDM 0.3.0 server, optionally already licensed (25 seats).
func newGuardFixture(t *testing.T, licensed bool) *guardFixture {
	t.Helper()
	h := newTestHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)
	f := &guardFixture{h: h, cookie: h.signIn(h.opEmail, h.opPass, h.opTOTP)}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Guard Cust"}, f.cookie).Body.Bytes(), &f.cust)
	var rc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": f.cust.ID, "valid_minutes": 60}, f.cookie).Body.Bytes(), &rc)
	pub, priv, fp := newInstKeys(t)
	f.instID = newUUIDString()
	reg, err := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: rc.Code, InstanceID: f.instID, PublicKey: base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp, Name: "Guard Node", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if r := h.do(http.MethodPost, "/v1/installations/register", reg, nil); r.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", r.Code, r.Body.String())
	}
	issue := func(seats int) *httptest.ResponseRecorder {
		body := map[string]any{"action": "new", "seats": seats, "edition": "essential", "term": "annual", "months": 12}
		if seats != 25 {
			body = map[string]any{"action": "seats", "seats": seats, "term": "annual", "months": 12}
		}
		return h.do(http.MethodPost, "/v1/installations/"+f.instID+"/licenses", h.withOpStepUp(body), f.cookie)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /__test/advance-totp", func(w http.ResponseWriter, r *http.Request) {
		h.advance(30 * time.Second)
		h.mu.Lock()
		unix := h.now.Unix()
		h.mu.Unlock()
		_, _ = w.Write([]byte(`{"unix":` + strconv.FormatInt(unix, 10) + `}`))
	})
	// Another operator changes the license while the form is open.
	mux.HandleFunc("POST /__test/change-license", func(w http.ResponseWriter, r *http.Request) {
		rec := issue(5)
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
	mux.Handle("/", h.handler)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	ident := identity.Identity{ID: f.instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	if _, err := CheckInWithCaps(context.Background(), f.srv.URL, ident, CheckInPayload{ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339)},
		h.authority.KeyRing(), TrustCapsSpec{Ring: h.authority.KeyRing()}, &LicenseCapsSpec{Formats: []int{2, license.SetFormatVersion}}); err != nil {
		t.Fatalf("check-in = %v", err)
	}
	if licensed {
		if r := issue(25); r.Code != http.StatusCreated {
			t.Fatalf("issue = %d %s", r.Code, r.Body.String())
		}
	}
	h.advance(30 * time.Second)
	return f
}

// run logs email in on the fake DOM and runs body; the console checks of the shared prelude are skipped.
func (f *guardFixture) run(t *testing.T, email, pass, totpSecret, body string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	script := `const START_HASH = ` + strconv.Quote(f.startHash) + `;
const CUST_ID = ` + strconv.Quote(f.cust.ID) + `;
function collectText(n) { return n ? (n.textContent || '') + (n.children || []).map(collectText).join(' ') : ''; }
function findAll(n, pred, out = []) { if (!n) return out; if (pred(n)) out.push(n); for (const c of (n.children || [])) findAll(c, pred, out); return out; }
async function tick(n = 10) { for (let i = 0; i < n; i++) await new Promise((r) => setTimeout(r, 15)); }
async function freshTOTP() { const r = await fetch(BASE + '/__test/advance-totp', { method: 'POST' }); return totp(OP_TOTP, (await r.json()).unix); }
async function afterLogin(dom) {
  const { getEl, window } = dom;
  const click = (dataset) => getEl('console-view').dispatch('click', { target: { closest: () => ({ dataset, disabled: false }) } });
  const navHash = async (hash) => { window.location.hash = hash; for (const fn of (window.listeners.hashchange || [])) fn(); await tick(); };
  const openRow = async () => {
    await navHash('#customer/' + CUST_ID);
    findAll(getEl('installations-by-customer'), (n) => n.tagName === 'BUTTON' && n.textContent === 'Beri lisensi')[0].onclick({ stopPropagation() {} });
    await tick();
  };
  const kind = (id) => findAll(getEl('lw-body'), (n) => n.name === 'lw-kind' && n.value === id)[0];
  const seats = () => findAll(getEl('lw-body'), (n) => n.tagName === 'INPUT' && n.type === 'number')[0];
` + body + `
  process.exit(0);
}
`
	cmd := exec.Command(node, "-e", script+"\n"+uiNodePrelude+registrationPanelScript, f.srv.URL, email, pass, totpSecret, strconv.FormatInt(f.h.now.Unix(), 10))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestUIStepUpSecretsAreClearedOnEveryExit(t *testing.T) {
	f := newGuardFixture(t, false)
	f.run(t, f.h.opEmail, f.h.opPass, f.h.opTOTP, `
  const fields = ['lw-password', 'lw-totp', 'rekey-password', 'void-password', 'key-action-password', 'offline-password'];
  const fill = () => fields.forEach((id) => { getEl(id).value = '123456'; });
  const empty = (when) => fields.forEach((id) => assert(getEl(id).value === '', when + ': #' + id + ' still holds ' + getEl(id).value));

  await openRow();
  fill();
  await click({ go: 'overview' });
  empty('leaving the form');

  await openRow();
  fill();
  await click({ go: 'issue' });
  empty('opening the form again');

  await openRow();
  await tick(30);
  getEl('lw-password').value = OP_PASS;
  getEl('lw-totp').value = '000000';
  await getEl('lw-next').dispatch('click');
  await tick();
  assert(!getEl('lw-error').classList.contains('hidden'), 'wrong code must fail');
  empty('after a failed send');

  fill();
  await getEl('rekey-cancel').dispatch('click');
  assert(getEl('rekey-password').value === '', 'cancel on the identity panel keeps the password');
  fill();
  await getEl('key-action-cancel').dispatch('click');
  assert(getEl('key-action-password').value === '', 'cancel on the key panel keeps the password');

  await openRow();
  fill();
  await getEl('logout-btn').dispatch('click');
  await tick();
  empty('after logout');
  assert(getEl('login-password').value === '' && getEl('login-totp').value === '', 'login fields survive logout');
`)
}

func TestUIPlanChangeResetsDowngradeApproval(t *testing.T) {
	f := newGuardFixture(t, true)
	f.run(t, f.h.opEmail, f.h.opPass, f.h.opTOTP, `
  const ack = () => findAll(getEl('lw-summary'), (n) => n.id === 'lw-ack-downgrade')[0];
  const send = async () => {
    getEl('lw-password').value = OP_PASS;
    getEl('lw-totp').value = await freshTOTP();
    await getEl('lw-next').dispatch('click');
    await tick();
  };
  await openRow();
  kind('renew').onchange();
  await tick();
  seats().value = '10';
  seats().oninput();
  await tick(30);
  assert(ack(), 'downgrade must ask for approval: ' + collectText(getEl('lw-summary')));
  ack().checked = true;
  ack().onchange();
  const changed = await fetch(BASE + '/__test/change-license', { method: 'POST' });
  assert(changed.status === 201, 'server-side change failed: ' + changed.status + ' ' + await changed.text());
  await send();
  assert(!getEl('lw-error').classList.contains('hidden') && getEl('lw-done').classList.contains('hidden'), 'stale plan must be refused');
  assert(ack() && !ack().checked, 'the old approval must not carry over to the new summary');
  await send();
  assert(getEl('lw-done').classList.contains('hidden'), 'the new summary was sent without a new approval');
  assert(getEl('lw-error').textContent.includes('Centang'), 'must ask to approve again: ' + collectText(getEl('lw-error')));
`)
}

func TestUITrialShowsTheEditionThatIsSent(t *testing.T) {
	f := newGuardFixture(t, false)
	f.run(t, f.h.opEmail, f.h.opPass, f.h.opTOTP, `
  await openRow();
  kind('trial').onchange();
  await tick(30);
  const edition = findAll(getEl('lw-body'), (n) => n.tagName === 'SELECT' && n.options.some((o) => o.value === 'essential'))[0];
  assert(edition.disabled, 'trial edition must be locked');
  assert(edition.options.map((o) => o.value).join(',') === 'essential' && edition.value === 'essential', 'trial shows ' + edition.value + ' from ' + edition.options.map((o) => o.value));
  assert(collectText(getEl('lw-body')).includes('Uji coba selalu memakai edisi Essential'), 'the lock is not explained');
  const summary = collectText(getEl('lw-summary'));
  assert(summary.includes('Essential') && !/Profesional|Enterprise/.test(summary), 'summary: ' + summary);
`)
}

func TestUIMenuStaysClosedUntilEnrollmentIsDone(t *testing.T) {
	f := newGuardFixture(t, false)
	email, pass := "enroll@vendor.example", "enroll-secret-password-1"
	hash, err := auth.HashPassword(pass)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.store.CreateOperator(context.Background(), OperatorCreate{Email: email, DisplayName: "Enroll", Role: RoleOperator, PasswordHash: hash}, f.h.now); err != nil {
		t.Fatal(err)
	}
	f.run(t, email, pass, f.h.opTOTP, `
  const title = () => getEl('section-title').textContent;
  await tick();
  assert(title() === 'Pasang kode pengaman (wajib)', 'expected the enrollment screen, got ' + title());
  for (const step of [() => click({ tab: 'customers' }), () => click({ tab: 'licenses' }), () => click({ go: 'issue' }), () => navHash('#security'), () => navHash('#customer/' + CUST_ID)]) {
    await step();
    await tick();
    assert(title() === 'Pasang kode pengaman (wajib)', 'a page opened before enrollment finished: ' + title());
  }
  assert(!dom.requestedPaths.some((p) => p.startsWith('/v1/customers') || p.startsWith('/v1/licenses')), 'console data requested before enrollment');
`)
}

// A 0.3.0 server has only a v3 set (no latest_license); the customer page must still render.
func TestUICustomerDetailCountsSetOnlyServer(t *testing.T) {
	f := newGuardFixture(t, true)
	f.run(t, f.h.opEmail, f.h.opPass, f.h.opTOTP, `
  await click({ go: 'customer/' + CUST_ID });
  await tick();
  assert(getEl('ck-seats').textContent === '0 / 25', 'seats: ' + getEl('ck-seats').textContent);
  assert(getEl('ck-expiry').textContent !== '—', 'nearest expiry missing');
  const msg = getEl('lic-hist-msg');
  assert(/Essential · 25 jatah · berlaku sampai \S+/.test(msg.textContent), 'set-only server without its summary: ' + msg.textContent);
  assert(getEl('lic-hist-note').classList.contains('hidden'), 'one-license rule shown for packages');
  assert(getEl('ctab-n-licenses').classList.contains('hidden'), 'zero license records counted for packages');
`)
}

// A v2 record left on a package server stays listed and cancellable, and the dialog says
// only that record is cancelled.
func TestUIPackageServerKeepsOldLicenseRecord(t *testing.T) {
	f := newGuardFixture(t, true)
	ctx := context.Background()
	inst, err := f.h.store.GetInstallation(ctx, f.instID, f.h.now)
	if err != nil {
		t.Fatal(err)
	}
	exp := f.h.now.AddDate(1, 0, 0)
	if _, err := f.h.store.IssueLicense(ctx, IssuedLicense{
		InstallationID: f.instID, KeyID: f.h.authority.ActiveKeyID(), FormatVersion: 2, Seats: 10, Edition: "enterprise",
		Term: "annual", IssuedAt: f.h.now, ExpiresAt: &exp, SignedFile: []byte(`{}`),
	}, inst.KeyFingerprint, "", "ops", f.h.now); err != nil {
		t.Fatal(err)
	}
	f.run(t, f.h.opEmail, f.h.opPass, f.h.opTOTP, `
  await click({ go: 'customer/' + CUST_ID });
  await tick(30);
  assert(!getEl('lic-hist-wrap').classList.contains('hidden'), 'old record hidden on a package server');
  const msg = getEl('lic-hist-msg');
  assert(msg.textContent.includes('catatan lisensi lama'), 'old record not explained: ' + msg.textContent);
  assert(findAll(msg, (n) => n.tagName === 'BUTTON' && n.textContent === 'Buka paket lisensi').length === 1, 'package link missing');
  const table = getEl('lic-hist-table');
  assert(collectText(table).includes('diganti paket'), 'old record status: ' + collectText(table));
  findAll(table, (n) => n.tagName === 'BUTTON' && n.textContent === 'Batalkan')[0].onclick({ stopPropagation() {} });
  const warn = collectText(getEl('void-modal-warn-text'));
  assert(warn.includes('tetap berlaku') && !warn.includes('Dicabut'), 'dialog: ' + warn);
`)
}

// A reload or deep link reads the route before the data has arrived.
func TestUICustomerPageSurvivesReload(t *testing.T) {
	f := newGuardFixture(t, true)
	f.startHash = "#customer/" + f.cust.ID
	f.run(t, f.h.opEmail, f.h.opPass, f.h.opTOTP, `
  await tick(30);
  assert(getEl('section-title').textContent === 'Guard Cust', 'title after reload: ' + getEl('section-title').textContent);
  assert(getEl('lic-hist-msg').textContent.includes('25 jatah'), 'history after reload: ' + getEl('lic-hist-msg').textContent);
`)
}
