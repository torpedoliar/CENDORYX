package licenseserver

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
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

// Regression test for Bug #3: executes the real embedded License Server UI (ui/app.js)
// against a live httptest server to verify self-2FA enable and disable cleanly redirect
// to #login-view without displaying a 401 error, while wrong-password proof stays blocked
// (401 in-console) and managing another operator's 2FA keeps the owner signed in.
func TestUISelfTwoFactorRedirectsToLoginWithout401Error(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}

	h, code := newUnsetHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)

	// Complete initial setup without 2FA so the owner starts with password-only login.
	if rec := h.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{
		"code": code, "passphrase": "recovery-passphrase-2026",
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("recovery pack = %d %s", rec.Code, rec.Body.String())
	}
	const ownerEmail = "ui-owner@vendor.example"
	const ownerPass = "owner-password-1234"
	if rec := h.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code": code, "email": ownerEmail, "display_name": "UI Owner", "password": ownerPass,
	}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("setup complete = %d %s", rec.Code, rec.Body.String())
	}

	// Create a second operator so we can verify owner enabling 2FA on another operator keeps the owner in #console-view.
	ownerCookie := cookieOf(t, h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": ownerEmail, "password": ownerPass,
	}, nil))
	const otherEmail = "ui-other@vendor.example"
	if rec := h.do(http.MethodPost, "/v1/operators", map[string]string{
		"email": otherEmail, "display_name": "Other Op", "role": RoleOperator, "password": "other-password-1234",
	}, ownerCookie); rec.Code != http.StatusCreated {
		t.Fatalf("create second operator = %d %s", rec.Code, rec.Body.String())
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

  // 1. Login as owner without 2FA -> #console-view visible, operators table populated.
  await loginViaUI(OWNER_EMAIL, OWNER_PASS, '');
  assert(!getEl('console-view').classList.contains('hidden'), 'login must show #console-view');
  assert(getEl('login-view').classList.contains('hidden'), 'login must hide #login-view');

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

  // 2. Click "Aktifkan 2FA" on owner's OWN row.
  const enableSelfBtn = findRowButton(OWNER_EMAIL, 'Aktifkan 2FA');
  assert(enableSelfBtn, 'owner row must have Aktifkan 2FA button');
  await enableSelfBtn.onclick();
  assert(!getEl('op-2fa-panel').classList.contains('hidden'), '#op-2fa-panel must open');
  const rawSecret = getEl('op-2fa-secret').textContent.split(' ')[0].trim();
  assert(rawSecret.length >= 16, 'totp secret must be populated');

  // 2a. Wrong password proof must stay 401 in-console and NOT redirect or weaken auth.
  getEl('op-2fa-password').value = 'wrong-password';
  getEl('op-2fa-code').value = totp(rawSecret, SERVER_UNIX);
  await getEl('op-2fa-enable-form').dispatch('submit');
  assert(getEl('login-view').classList.contains('hidden'), 'wrong password must NOT leave console');
  assert(!getEl('console-view').classList.contains('hidden'), 'wrong password must keep #console-view visible');
  assert(getEl('global-alert').classList.contains('error'), 'wrong password must show error alert');

  // 2b. Correct password + valid TOTP on SELF -> must redirect cleanly to #login-view with NO 401 error!
  getEl('op-2fa-password').value = OWNER_PASS;
  getEl('op-2fa-code').value = totp(rawSecret, SERVER_UNIX);
  await getEl('op-2fa-enable-form').dispatch('submit');

  assert(!getEl('login-view').classList.contains('hidden'), 'self-2FA enable must show #login-view');
  assert(getEl('console-view').classList.contains('hidden'), 'self-2FA enable must hide #console-view');
  assert(getEl('login-error').classList.contains('hidden'), 'self-2FA enable must NOT show #login-error');
  assert(!getEl('global-alert').classList.contains('error'), 'self-2FA enable must NOT set error on #global-alert (got: ' + getEl('global-alert').textContent + ')');

  // Confirm old session cookie really was revoked on the backend (auth not weakened).
  const meAfterEnable = await wrappedFetch('/v1/auth/me', { method: 'GET' });
  assert(meAfterEnable.status === 401, 'old session after self-2FA enable must return 401, got ' + meAfterEnable.status);

  // 2c. Re-login without TOTP must be rejected; with TOTP must succeed.
  await loginViaUI(OWNER_EMAIL, OWNER_PASS, '');
  assert(!getEl('login-error').classList.contains('hidden'), 'login without TOTP after 2FA enabled must fail');
  assert(!getEl('login-view').classList.contains('hidden'), 'failed login must remain on #login-view');

  await loginViaUI(OWNER_EMAIL, OWNER_PASS, totp(rawSecret, SERVER_UNIX));
  assert(!getEl('console-view').classList.contains('hidden'), 'login with valid TOTP must enter #console-view');

  // 3. Owner enabling 2FA for ANOTHER operator must keep owner in #console-view (no false redirect).
  const enableOtherBtn = findRowButton(OTHER_EMAIL, 'Aktifkan 2FA');
  assert(enableOtherBtn, 'other operator row must have Aktifkan 2FA button');
  await enableOtherBtn.onclick();
  const otherSecret = getEl('op-2fa-secret').textContent.split(' ')[0].trim();
  getEl('op-2fa-password').value = OWNER_PASS;
  getEl('op-2fa-code').value = totp(otherSecret, SERVER_UNIX);
  await getEl('op-2fa-enable-form').dispatch('submit');
  assert(!getEl('console-view').classList.contains('hidden'), 'enabling 2FA for another operator must keep owner in #console-view');
  assert(getEl('login-view').classList.contains('hidden'), 'enabling 2FA for another operator must NOT show #login-view');
  assert(!getEl('global-alert').classList.contains('error'), 'enabling 2FA for another operator must not error: ' + getEl('global-alert').textContent);

  // 4. Self-2FA disable must ALSO redirect cleanly to #login-view without a 401 error.
  const disableSelfBtn = findRowButton(OWNER_EMAIL, 'Nonaktifkan 2FA');
  assert(disableSelfBtn, 'owner row must have Nonaktifkan 2FA button');
  nextPrompt = OWNER_PASS;
  await disableSelfBtn.onclick();
  assert(!getEl('login-view').classList.contains('hidden'), 'self-2FA disable must show #login-view');
  assert(getEl('console-view').classList.contains('hidden'), 'self-2FA disable must hide #console-view');
  assert(getEl('login-error').classList.contains('hidden'), 'self-2FA disable must NOT show #login-error');
  assert(!getEl('global-alert').classList.contains('error'), 'self-2FA disable must NOT set error on #global-alert (got: ' + getEl('global-alert').textContent + ')');

  const meAfterDisable = await wrappedFetch('/v1/auth/me', { method: 'GET' });
  assert(meAfterDisable.status === 401, 'old session after self-2FA disable must return 401, got ' + meAfterDisable.status);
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
