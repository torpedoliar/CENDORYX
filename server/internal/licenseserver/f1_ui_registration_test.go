package licenseserver

import (
	"context"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

// TestUIRegistrationCodePanel covers the central console side of the registration flow:
// the operator can read and copy the authority fingerprint, mint a one-time registration code
// that is shown exactly once, and the history never renders characters of that code.
func TestUIRegistrationCodePanel(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}

	h := newTestHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)

	// Seed an active customer directly in the store: signing in from Go first would consume
	// the TOTP step the Node flow needs for its own login.
	if _, err := h.store.CreateCustomer(context.Background(), CustomerInput{Name: "UI Reg Customer"}, "", "", h.now); err != nil {
		t.Fatalf("seed customer: %v", err)
	}

	server := httptest.NewServer(h.handler)
	defer server.Close()

	script := uiNodePrelude + registrationPanelScript

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodeBin, "-e", script, server.URL, h.opEmail, h.opPass, h.opTOTP, strconv.FormatInt(h.now.Unix(), 10))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("UI registration panel check failed:\n%s\nerr: %v", string(out), err)
	}
}

// TestUIRegistrationPanelMarkup pins the structural hooks the flow needs without Node.
func TestUIRegistrationPanelMarkup(t *testing.T) {
	html := readEmbeddedFile(t, "ui/index.html")
	for _, needle := range []string{
		`id="authority-fingerprint-display"`,
		`id="authority-fingerprint-value"`,
		`id="copy-authority-fingerprint"`,
		`id="reg-code-form"`,
		`id="reg-code-customer"`,
		`id="reg-code-valid-minutes"`,
		`id="reg-code-result"`,
		`id="reg-code-value"`,
		`id="reg-codes-table"`,
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("index.html missing %s", needle)
		}
	}
	// The new panel lives inside the Instalasi tab and is operator-only.
	tabStart := strings.Index(html, `id="tab-installations"`)
	tabEnd := strings.Index(html[tabStart:], `<!-- TAB: KODE AKTIVASI -->`)
	if tabStart < 0 || tabEnd < 0 {
		t.Fatal("could not locate the Instalasi tab block")
	}
	tab := html[tabStart : tabStart+tabEnd]
	for _, needle := range []string{`id="reg-code-form"`, `id="authority-fingerprint-display"`, "write-op"} {
		if !strings.Contains(tab, needle) {
			t.Fatalf("Instalasi tab missing %s", needle)
		}
	}

	appJS := readEmbeddedFile(t, "ui/app.js")
	for _, needle := range []string{
		"'/v1/registration-codes'",
		"'/v1/authority/info'",
		"registration-codes/' + rc.id + '/revoke'",
		"reg-code-value",
	} {
		if !strings.Contains(appJS, needle) {
			t.Fatalf("app.js missing %s", needle)
		}
	}
	// The history renderer must not use the raw code or code characters as a label.
	if strings.Contains(appJS, "reg-code-value').textContent + '") {
		t.Fatal("app.js renders raw registration code into history")
	}
}

func readEmbeddedFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := uiFiles.ReadFile(name)
	if err != nil {
		t.Fatalf("read embedded %s: %v", name, err)
	}
	return string(raw)
}

var _ = auth.HashPassword

// uiNodePrelude defines the fake DOM, real cookie jar, and TOTP helpers shared by the
// embedded-UI Node checks. It matches the harness in TestUISelfTwoFactorRedirectsToLoginWithout401Error.
const uiNodePrelude = `
const vm = require('vm');
const crypto = require('crypto');

const BASE = process.argv[1];
const OP_EMAIL = process.argv[2];
const OP_PASS = process.argv[3];
const OP_TOTP = process.argv[4];
const SERVER_UNIX = Number(process.argv[5]);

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
    if (bits >= 8) { bits -= 8; out.push((val >> bits) & 0xff); }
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
    this.style = {};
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
    const e = Object.assign({ preventDefault() {}, target: this, currentTarget: this }, evObj || {});
    for (const fn of (this.listeners[ev] || [])) await fn(e);
  }
  querySelector(sel) {
    if (sel === 'tbody') {
      if (!this._tbody) { this._tbody = new FakeElement('tbody'); this.appendChild(this._tbody); }
      return this._tbody;
    }
    if (sel === 'button[type="submit"]') {
      if (!this._submit) { this._submit = new FakeElement('button'); this._submit.disabled = false; this.appendChild(this._submit); }
      return this._submit;
    }
    return new FakeElement('div');
  }
  querySelectorAll() { return []; }
}

async function main() {
  const html = await (await fetch(BASE + '/')).text();
  const appJS = await (await fetch(BASE + '/assets/app.js')).text();

  const byId = new Map();
  const tagRe = /<([a-z0-9]+)([^>]*\bid="([^"]+)"[^>]*)>/gi;
  let m;
  while ((m = tagRe.exec(html)) !== null) {
    const [, tag, attrs, id] = m;
    const el = new FakeElement(tag, id);
    const clsM = /\bclass="([^"]*)"/i.exec(attrs);
    if (clsM) el.className = clsM[1];
    const tabM = /\bdata-inst-tab="([^"]*)"/i.exec(attrs);
    if (tabM) el.dataset.instTab = tabM[1];
    byId.set(id, el);
  }
  function getEl(id) {
    if (!byId.has(id)) byId.set(id, new FakeElement('div', id));
    return byId.get(id);
  }

  let cookieHeader = '';
  const realFetch = global.fetch;
  const requestedPaths = [];
  async function wrappedFetch(path, opts) {
    requestedPaths.push(String(path));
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

  const document = {
    body: new FakeElement('body'),
    getElementById: getEl,
    createElement: (tag) => new FakeElement(tag),
    createTextNode: (text) => { const n = new FakeElement('#text'); n.textContent = text; return n; },
    querySelector: () => new FakeElement('div'),
    // Hanya pemilih yang dipakai app.js untuk memasang listener tab server.
    querySelectorAll: (sel) => (sel === '[data-inst-tab]' ? [...byId.values()].filter((e) => e.dataset.instTab) : []),
  };
  const sandbox = {
    window: { location: { origin: BASE, hash: typeof START_HASH === 'string' ? START_HASH : '' }, listeners: {}, addEventListener(ev, fn) { (this.listeners[ev] = this.listeners[ev] || []).push(fn); } },
    document,
    fetch: wrappedFetch,
    prompt: () => '',
    FormData,
    Blob,
    URL,
    URLSearchParams,
    Date,
    setTimeout,
    clearTimeout,
    setInterval: () => 1,
    clearInterval: () => {},
    console,
  };
  vm.runInNewContext(appJS, sandbox, { filename: 'app.js' });
  await new Promise((r) => setTimeout(r, 80));

  getEl('login-email').value = OP_EMAIL;
  getEl('login-password').value = OP_PASS;
  getEl('login-totp').value = totp(OP_TOTP, SERVER_UNIX);
  await getEl('login-form').dispatch('submit');
  assert(!getEl('console-view').classList.contains('hidden'), 'operator login must show #console-view');

  // Expose the fake DOM and helper to an optional follow-up script (Task 7 drill-down tests).
  globalThis.__ui = { getEl, document, byId, window: sandbox.window, requestedPaths };
  if (typeof afterLogin === 'function') await afterLogin(globalThis.__ui);

  // The Instalasi tab is rendered as part of the console data load: fingerprint + history.
  const fp = getEl('authority-fingerprint-value').textContent;
  assert(/^[0-9a-f]{64}$/.test(fp), 'authority fingerprint must be 64-hex, got: ' + fp);
  assert(!getEl('authority-fingerprint-display').classList.contains('hidden'), 'fingerprint banner must be visible for operators');

  // Mint a registration code: result shown once, history label carries no code characters.
  getEl('reg-code-customer').value = String((getEl('reg-code-customer').options || []).map((o) => o.value).filter(Boolean)[0] || 'customer-id');
  getEl('reg-code-valid-minutes').value = '30';
  getEl('reg-code-label').value = 'UI Test';
  await getEl('reg-code-form').dispatch('submit');
  const code = getEl('reg-code-value').textContent;
  assert(/^CDX-REG-[A-Z0-9]{5}-[A-Z0-9]{5}$/.test(code), 'generated code shape, got: ' + code);
  assert(!getEl('reg-code-result').classList.contains('hidden'), 'one-time result must be visible');

  // History rendered after reload must be label-only: no code fragment in any cell.
  const tbody = getEl('reg-codes-table').querySelector('tbody');
  const rows = tbody.children.map((tr) => tr.children.map((td) => td.textContent).join('|'));
  assert(rows.length >= 1, 'history must list the new registration code');
  const middle = code.split('-')[2];
  for (const row of rows) {
    assert(!row.includes(middle), 'history must not contain code characters: ' + row);
    assert(!row.includes(code), 'history must not contain the raw code: ' + row);
  }
  assert(rows.some((r) => r.includes('CDX-REG-')), 'history must show the record label');
  // The status pill is a nested span, so read the cell's children text rather than its own.
  const statusText = tbody.children.map((tr) => {
    const td = tr.children[3];
    if (!td) return '';
    return (td.textContent || '') + td.children.map((c) => c.textContent || '').join('');
  }).join('|');
  assert(statusText.includes('Aktif') || statusText.includes('Terpakai'), 'history must show the code status: ' + statusText);
}
`

const registrationPanelScript = `
main().catch((err) => {
  console.error(String(err && err.message), err && err.stack ? String(err.stack).split('\n').filter((l) => / at /.test(l)).slice(0, 4).join(' | ') : '');
  process.exit(1);
});
`

var _ = httptest.NewServer
