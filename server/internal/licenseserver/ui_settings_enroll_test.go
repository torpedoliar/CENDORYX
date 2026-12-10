package licenseserver

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// MDM #225 review follow-up: the Settings self-enrollment form must use its own state
// (not the admin/operator form's pending2FASecret) and, on success, route the owner to
// login instead of showing the raw 401 that the revoked session would produce.
// Runs the real embedded ui/app.js in a fake DOM against a live httptest server.
func TestUISettingsSelfEnrollRedirectsToLogin(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}

	h, code := newUnsetHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)
	if rec := h.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{
		"code": code, "passphrase": "recovery-passphrase-2026",
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("recovery pack = %d %s", rec.Code, rec.Body.String())
	}

	const ownerEmail = "settings-owner@vendor.example"
	const ownerPass = "settings-owner-pass-1234"
	if rec := h.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code": code, "email": ownerEmail, "display_name": "Settings Owner",
		"password": ownerPass, "skip_totp_enrollment": true,
	}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("skip setup complete = %d %s", rec.Code, rec.Body.String())
	}

	ts := httptest.NewServer(h.handler)
	defer ts.Close()

	script := `
const vm = require('vm');
const crypto = require('crypto');

const BASE = process.argv[1];
const OWNER_EMAIL = process.argv[2];
const OWNER_PASS = process.argv[3];
const SERVER_UNIX = Number(process.argv[4]);

function assert(cond, msg) {
  if (!cond) throw new Error('ASSERTION FAILED: ' + msg);
}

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
  constructor() { this.set = new Set(); }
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
    this.classList = new ClassList();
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
  setAttribute() {}
  removeAttribute() {}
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
}

const byId = new Map();
function getEl(id) {
  if (!byId.has(id)) byId.set(id, new FakeElement('div', id));
  return byId.get(id);
}

let cookieHeader = '';
const realFetch = global.fetch;
async function wrappedFetch(path, opts) {
  const url = String(path).startsWith('http') ? path : BASE + path;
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

const document = {
  body: new FakeElement('body'),
  getElementById: getEl,
  createElement: (tag) => new FakeElement(tag),
  querySelector: () => new FakeElement('div'),
  querySelectorAll: () => [],
};
const sandbox = {
  window: { location: { origin: BASE }, addEventListener: () => {} },
  document,
  fetch: wrappedFetch,
  prompt: () => '',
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
const appJS = require('fs').readFileSync(process.argv[5], 'utf8');
vm.runInNewContext(appJS, sandbox, { filename: 'app.js' });

async function main() {
await new Promise((r) => setTimeout(r, 100));
assert(!getEl('login-view').classList.contains('hidden'), 'initial boot must show #login-view');

// Sign in as the deferred owner: no authenticator code is demanded.
getEl('login-email').value = OWNER_EMAIL;
getEl('login-password').value = OWNER_PASS;
getEl('login-totp').value = '';
await getEl('login-form').dispatch('submit');

assert(!getEl('console-view').classList.contains('hidden'), 'deferred owner must reach #console-view');
assert(getEl('login-view').classList.contains('hidden'), 'login view must be hidden after sign-in');
assert(getEl('self-enroll-2fa-panel').classList.contains('hidden'), 'deferred owner must not hit the forced enroll panel');
assert(!getEl('settings-2fa-panel').classList.contains('hidden'), 'deferred owner must see the Settings 2FA panel');
const settingsSecret = getEl('settings-2fa-secret').textContent.split(' ')[0].trim();
assert(settingsSecret.length >= 16, 'Settings 2FA panel must show the generated secret');

// The admin/operator form state must stay untouched by the owner's own enrollment.
getEl('settings-2fa-password').value = OWNER_PASS;
getEl('settings-2fa-code').value = totp(settingsSecret, SERVER_UNIX);
await getEl('settings-2fa-form').dispatch('submit');

assert(!getEl('login-view').classList.contains('hidden'), 'Settings self-enroll must route to #login-view');
assert(getEl('console-view').classList.contains('hidden'), 'Settings self-enroll must hide #console-view');
assert(getEl('login-error').classList.contains('hidden'), 'Settings self-enroll must NOT show #login-error');
assert(!getEl('global-alert').classList.contains('error'), 'Settings self-enroll must NOT error (got: ' + getEl('global-alert').textContent + ')');

const me = await wrappedFetch('/v1/auth/me', { method: 'GET' });
assert(me.status === 401, 'old session after Settings self-enroll must be 401, got ' + me.status);

// Next login requires the new factor.
getEl('login-email').value = OWNER_EMAIL;
getEl('login-password').value = OWNER_PASS;
getEl('login-totp').value = '';
await getEl('login-form').dispatch('submit');
assert(!getEl('login-error').classList.contains('hidden'), 'password-only login after enrollment must fail');

// The successful TOTP re-login is covered by the Go-side TestSetupSkipTOTPDeferral
// (which advances the harness clock); the code consumed by enrollment cannot be
// replayed within the same step, so this script stops at the failure proof above.
console.log('SETTINGS ENROLL UI OK');
}

main().catch((err) => {
  console.error(err && err.stack ? err.stack : String(err));
  process.exit(1);
});
`
	appPath := "ui/app.js"
	cmd := exec.Command(nodeBin, "-e", script, ts.URL, ownerEmail, ownerPass, strconv.FormatInt(h.now.Unix(), 10), appPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Settings self-enroll UI check failed:\n%s\nerr: %v", string(out), err)
	}
}
