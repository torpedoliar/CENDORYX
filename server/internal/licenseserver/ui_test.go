package licenseserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

func TestEmbeddedUIServesWithSecurityHeaders(t *testing.T) {
	h := newTestHarness(t)
	rec := h.do(http.MethodGet, "/", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("CSP = %q", csp)
	}
	if xfo := rec.Header().Get("X-Frame-Options"); xfo != "DENY" {
		t.Fatalf("X-Frame-Options = %q", xfo)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", nosniff)
	}
	if !strings.Contains(rec.Body.String(), "Cendoryx") {
		t.Fatal("embedded UI HTML missing Cendoryx marker")
	}

	req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	recJS := httptest.NewRecorder()
	h.handler.ServeHTTP(recJS, req)
	if recJS.Code != http.StatusOK || !strings.Contains(recJS.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("GET /assets/app.js = %d ct=%q", recJS.Code, recJS.Header().Get("Content-Type"))
	}
}

// Regression test for Bug #3 + PR-A2 UI flows: executes the real embedded License Server UI
// (ui/app.js) against a live httptest server to verify:
//  1. A legacy pre-A2 unenrolled owner lands in #self-enroll-2fa-panel, rejects wrong password,
//     and on valid enrollment redirects cleanly to #login-view with old session revoked.
//  2. An enrolled owner managing a viewer's 2FA (enable + disable via step-up) stays in #console-view,
//     and "Nonaktifkan 2FA" is hidden for privileged roles.
func TestUISelfTwoFactorRedirectsToLoginWithout401Error(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}

	h, code := newUnsetHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)

	// Complete initial setup with mandatory 2FA for the primary founder, then seed a legacy
	// pre-A2 unenrolled owner in store to exercise the transitional self-enrollment UI.
	if rec := h.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{
		"code": code, "passphrase": "recovery-passphrase-2026",
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("recovery pack = %d %s", rec.Code, rec.Body.String())
	}
	founderSec, _ := auth.NewTOTPSecret()
	founderCode, _ := auth.TOTPCode(founderSec, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code": code, "email": "founder-ui@vendor.example", "display_name": "Founder UI",
		"password": "founder-password-1234", "totp_secret": founderSec, "totp_code": founderCode,
	}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("setup complete = %d %s", rec.Code, rec.Body.String())
	}

	const ownerEmail = "ui-owner@vendor.example"
	const ownerPass = "owner-password-1234"
	ownerHash, err := auth.HashPassword(ownerPass)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.CreateOperator(context.Background(), OperatorCreate{
		Email: ownerEmail, DisplayName: "Legacy UI Owner", Role: RoleOwner, PasswordHash: ownerHash,
	}, h.now); err != nil {
		t.Fatal(err)
	}

	founderCookie := cookieOf(t, h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "founder-ui@vendor.example", "password": "founder-password-1234", "totp_code": founderCode,
	}, nil))
	const otherEmail = "ui-viewer@vendor.example"
	if rec := h.do(http.MethodPost, "/v1/operators", map[string]any{
		"email": otherEmail, "display_name": "Viewer User", "role": RoleViewer, "password": "other-password-1234", "enable_2fa": false,
	}, founderCookie); rec.Code != http.StatusCreated {
		t.Fatalf("create viewer operator = %d %s", rec.Code, rec.Body.String())
	}

	ts := httptest.NewServer(h.handler)
	defer ts.Close()

	// Node script running the real embedded /assets/app.js against the live httptest server.
	script := `
const vm = require('vm');
const crypto = require('crypto');

const BASE = process.argv[1];
const OWNER_EMAIL = process.argv[2];
const OWNER_PASS = process.argv[3];
const OTHER_EMAIL = process.argv[4];
const SERVER_UNIX = Number(process.argv[5]);

function assert(cond, msg) {
  if (!cond) throw new Error('ASSERTION FAILED: ' + msg);
}

// RFC 6238 SHA1 6-digit TOTP matching server/internal/auth/totp.go.
function base32Decode(str) {
  const alpha = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  const clean = str.toUpperCase().replace(/[^A-Z2-7]/g, '');
  let bits = 0, val = 0;
  const out = [];
  for (const ch of clean) {
    val = (val << 5) | alpha.indexOf(ch);
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      out.push((val >> bits) & 0xff);
    }
  }
  return Buffer.from(out);
}
function totp(secret, unixSec) {
  const key = base32Decode(secret);
  const counter = Math.floor(unixSec / 30);
  const buf = Buffer.alloc(8);
  buf.writeUInt32BE(Math.floor(counter / 0x100000000), 0);
  buf.writeUInt32BE(counter >>> 0, 4);
  const hmac = crypto.createHmac('sha1', key).update(buf).digest();
  const off = hmac[hmac.length - 1] & 0x0f;
  const code = ((hmac[off] & 0x7f) << 24) | ((hmac[off+1] & 0xff) << 16) | ((hmac[off+2] & 0xff) << 8) | (hmac[off+3] & 0xff);
  return String(code % 1000000).padStart(6, '0');
}

class ClassList {
  constructor(el) { this.el = el; this.set = new Set(); }
  syncFrom(str) { this.set = new Set(String(str || '').split(/\s+/).filter(Boolean)); }
  add(...c) { c.forEach((x) => this.set.add(x)); }
  remove(...c) { c.forEach((x) => this.set.delete(x)); }
  contains(c) { return this.set.has(c); }
  toggle(c, force) {
    if (force === undefined) { if (this.set.has(c)) this.set.delete(c); else this.set.add(c); return this.set.has(c); }
    if (force) this.set.add(c); else this.set.delete(c);
    return Boolean(force);
  }
  toString() { return [...this.set].join(' '); }
}

class FakeElement {
  constructor(tag, id) {
    this.tagName = String(tag || 'div').toUpperCase();
    this.id = id || '';
    this.children = [];
    this.parentNode = null;
    this.value = '';
    this.checked = false;
    this.disabled = false;
    this.required = false;
    this.dataset = {};
    this.files = [];
    this.options = [];
    this.listeners = {};
    this.onclick = null;
    this._text = '';
    this.classList = new ClassList(this);
  }
  get className() { return this.classList.toString(); }
  set className(v) { this.classList.syncFrom(v); }
  get textContent() { return this._text; }
  set textContent(v) { this._text = String(v == null ? '' : v); }
  get firstChild() { return this.children[0] || null; }
  appendChild(c) { c.parentNode = this; this.children.push(c); if (c.tagName === 'OPTION') this.options.push(c); return c; }
  append(...nodes) { nodes.forEach((n) => this.appendChild(n)); }
  removeChild(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); c.parentNode = null; }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  before() {}
  closest() { return null; }
  focus() {}
  reset() { this.value = ''; }
  addEventListener(ev, fn) { (this.listeners[ev] = this.listeners[ev] || []).push(fn); }
  async dispatch(ev, evObj) {
    const e = Object.assign({ preventDefault() {}, target: this }, evObj || {});
    for (const fn of (this.listeners[ev] || [])) await fn(e);
  }
  querySelector(sel) {
    if (sel === 'tbody') {
      if (!this._tbody) { this._tbody = new FakeElement('tbody'); this.appendChild(this._tbody); }
      return this._tbody;
    }
    return new FakeElement('div');
  }
  querySelectorAll() { return []; }
  findButtons(pred) {
    const out = [];
    const walk = (n) => {
      if (n.tagName === 'BUTTON' && pred(n)) out.push(n);
      for (const ch of (n.children || [])) walk(ch);
    };
    walk(this);
    return out;
  }
}

async function main() {
  const html = await (await fetch(BASE + '/')).text();
  const appJS = await (await fetch(BASE + '/assets/app.js')).text();

  // Populate every id declared in the real index.html with its initial classes (e.g. hidden).
  const byId = new Map();
  const tagRe = /<([a-z0-9]+)([^>]*\bid="([^"]+)"[^>]*)>/gi;
  let m;
  while ((m = tagRe.exec(html)) !== null) {
    const [, tag, attrs, id] = m;
    const el = new FakeElement(tag, id);
    const clsM = /\bclass="([^"]*)"/i.exec(attrs);
    if (clsM) el.className = clsM[1];
    byId.set(id, el);
  }
  function getEl(id) {
    if (!byId.has(id)) byId.set(id, new FakeElement('div', id));
    return byId.get(id);
  }

  // Real cookie jar for fetch against httptest.NewServer.
  let cookieHeader = '';
  const realFetch = global.fetch;
  async function wrappedFetch(path, opts) {
    const url = path.startsWith('http') ? path : BASE + path;
    const headers = Object.assign({ Origin: BASE }, (opts && opts.headers) || {});
    if (cookieHeader) headers.Cookie = cookieHeader;
    const res = await realFetch(url, Object.assign({}, opts, { headers }));
    const setCookies = typeof res.headers.getSetCookie === 'function'
      ? res.headers.getSetCookie()
      : (res.headers.get('set-cookie') ? [res.headers.get('set-cookie')] : []);
    for (const sc of setCookies) {
      const pair = sc.split(';')[0];
      if (pair.includes('=')) {
        const val = pair.slice(pair.indexOf('=') + 1);
        cookieHeader = val ? pair : '';
      }
    }
    return res;
  }

  let nextPrompt = '';
  const document = {
    body: new FakeElement('body'),
    getElementById: getEl,
    createElement: (tag) => new FakeElement(tag),
    querySelector: () => new FakeElement('div'),
    querySelectorAll: () => [],
  };
  const windowObj = {
    location: { origin: BASE },
    addEventListener: () => {},
  };
  const sandbox = {
    window: windowObj,
    document,
    fetch: wrappedFetch,
    prompt: () => nextPrompt,
    FormData,
    Blob,
    URL,
    Date,
    setTimeout,
    clearTimeout,
    setInterval: () => 1,
    clearInterval: () => {},
    console,
  };
  vm.runInNewContext(appJS, sandbox, { filename: 'app.js' });

  // Wait for initial boot IIFE to settle on #login-view.
  await new Promise((r) => setTimeout(r, 80));
  assert(!getEl('login-view').classList.contains('hidden'), 'initial boot must show #login-view');

  async function loginViaUI(email, password, codeStr) {
    getEl('login-email').value = email;
    getEl('login-password').value = password;
    getEl('login-totp').value = codeStr || '';
    await getEl('login-form').dispatch('submit');
  }

  // 1. Login as legacy unenrolled owner without 2FA -> #self-enroll-2fa-panel visible with secret.
  await loginViaUI(OWNER_EMAIL, OWNER_PASS, '');
  assert(!getEl('console-view').classList.contains('hidden'), 'login must show #console-view');
  assert(getEl('login-view').classList.contains('hidden'), 'login must hide #login-view');
  assert(!getEl('self-enroll-2fa-panel').classList.contains('hidden'), 'unenrolled owner must see #self-enroll-2fa-panel');
  const rawSecret = getEl('self-enroll-secret').textContent.split(' ')[0].trim();
  assert(rawSecret.length >= 16, 'self-enroll totp secret must be populated');

  // 2a. Wrong password proof must stay 401 in-console and NOT redirect or weaken auth.
  getEl('self-enroll-password').value = 'wrong-password';
  getEl('self-enroll-code').value = totp(rawSecret, SERVER_UNIX);
  await getEl('self-enroll-2fa-form').dispatch('submit');
  assert(getEl('login-view').classList.contains('hidden'), 'wrong password must NOT leave console');
  assert(!getEl('console-view').classList.contains('hidden'), 'wrong password must keep #console-view visible');
  assert(getEl('global-alert').classList.contains('error'), 'wrong password must show error alert');

  // 2b. Correct password + valid TOTP on SELF -> must redirect cleanly to #login-view with NO 401 error!
  getEl('self-enroll-password').value = OWNER_PASS;
  getEl('self-enroll-code').value = totp(rawSecret, SERVER_UNIX);
  await getEl('self-enroll-2fa-form').dispatch('submit');

  assert(!getEl('login-view').classList.contains('hidden'), 'self-2FA enable must show #login-view');
  assert(getEl('console-view').classList.contains('hidden'), 'self-2FA enable must hide #console-view');
  assert(getEl('login-error').classList.contains('hidden'), 'self-2FA enable must NOT show #login-error');
  assert(!getEl('global-alert').classList.contains('error'), 'self-2FA enable must NOT set error on #global-alert (got: ' + getEl('global-alert').textContent + ')');

  // Confirm old session cookie really was revoked on the backend (auth not weakened).
  const meAfterEnable = await wrappedFetch('/v1/auth/me', { method: 'GET' });
  assert(meAfterEnable.status === 401, 'old session after self-2FA enable must return 401, got ' + meAfterEnable.status);

  // 2c. Re-login without TOTP must be rejected; with TOTP (at SERVER_UNIX - 30 so current/next step stay unused) must succeed.
  await loginViaUI(OWNER_EMAIL, OWNER_PASS, '');
  assert(!getEl('login-error').classList.contains('hidden'), 'login without TOTP after 2FA enabled must fail');
  assert(!getEl('login-view').classList.contains('hidden'), 'failed login must remain on #login-view');

  await loginViaUI(OWNER_EMAIL, OWNER_PASS, totp(rawSecret, SERVER_UNIX - 30));
  assert(!getEl('console-view').classList.contains('hidden'), 'login with valid TOTP must enter #console-view');
  assert(getEl('self-enroll-2fa-panel').classList.contains('hidden'), 'enrolled owner must hide #self-enroll-2fa-panel');

  function findRowButton(email, label) {
    const tbody = getEl('operators-table').querySelector('tbody');
    for (const tr of tbody.children) {
      const emailCell = tr.children[0] && tr.children[0].textContent;
      if (emailCell === email) {
        const btns = tr.findButtons((b) => b.textContent === label);
        if (btns.length) return btns[0];
      }
    }
    return null;
  }

  // Owner row must hide "Nonaktifkan 2FA" and show "Reset 2FA".
  assert(!findRowButton(OWNER_EMAIL, 'Matikan kode pengaman'), 'owner row must hide Matikan kode pengaman');
  assert(findRowButton(OWNER_EMAIL, 'Reset kode pengaman'), 'owner row must show Reset kode pengaman');

  // 3. Owner enabling 2FA for viewer must keep owner in #console-view (no false redirect).
  const enableOtherBtn = findRowButton(OTHER_EMAIL, 'Pasang kode pengaman');
  assert(enableOtherBtn, 'viewer row must have Aktifkan 2FA button');
  await enableOtherBtn.onclick();
  const otherSecret = getEl('op-2fa-secret').textContent.split(' ')[0].trim();
  getEl('op-2fa-password').value = OWNER_PASS;
  getEl('op-2fa-current-code').value = totp(rawSecret, SERVER_UNIX);
  getEl('op-2fa-code').value = totp(otherSecret, SERVER_UNIX);
  await getEl('op-2fa-enable-form').dispatch('submit');
  assert(!getEl('console-view').classList.contains('hidden'), 'enabling 2FA for viewer must keep owner in #console-view');
  assert(getEl('login-view').classList.contains('hidden'), 'enabling 2FA for viewer must NOT show #login-view');
  assert(!getEl('global-alert').classList.contains('error'), 'enabling 2FA for viewer must not error: ' + getEl('global-alert').textContent);

  // 4. Disabling 2FA for viewer uses step-up panel and keeps owner signed in.
  const disableViewerBtn = findRowButton(OTHER_EMAIL, 'Matikan kode pengaman');
  assert(disableViewerBtn, 'viewer row must have Nonaktifkan 2FA button');
  disableViewerBtn.onclick();
  assert(!getEl('op-stepup-panel').classList.contains('hidden'), 'stepup panel must open for viewer 2FA disable');
  getEl('op-stepup-password').value = OWNER_PASS;
  getEl('op-stepup-totp').value = totp(rawSecret, SERVER_UNIX + 30);
  await getEl('op-stepup-form').dispatch('submit');
  assert(!getEl('console-view').classList.contains('hidden'), 'disabling viewer 2FA must keep owner in #console-view');
  assert(!getEl('global-alert').classList.contains('error'), 'disabling viewer 2FA must not error: ' + getEl('global-alert').textContent);
}

main().catch((err) => {
  console.error(err && err.stack ? err.stack : String(err));
  process.exit(1);
});
`
	cmd := exec.Command(nodeBin, "-e", script, ts.URL, ownerEmail, ownerPass, otherEmail, strconv.FormatInt(h.now.Unix(), 10))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("UI self-2FA regression check failed:\n%s\nerr: %v", string(out), err)
	}
}
