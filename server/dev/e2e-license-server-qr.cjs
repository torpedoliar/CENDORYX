#!/usr/bin/env node
// Browser proof that 2FA enrollment QRs really render and encode the right otpauth URI.
// Opens the embedded License Server dashboard in real Chrome, drives the 2FA panels that
// show a secret, reads each rendered <svg> QR, and decodes it with jsQR (test-only helper,
// dev/vendor/jsQR_test_helper.js) before comparing with the URI shown beside it.
//
//   node dev/e2e-license-server-qr.cjs
//
// Starts its own server? No: point it at a running dev License Server.
// Env: CENDORYX_LICENSE_API (default http://127.0.0.1:8910), CENDORYX_OPERATOR_EMAIL,
//      CENDORYX_OPERATOR_PASSWORD, CENDORYX_OPERATOR_TOTP_SECRET.
const path = require('node:path');
const fs = require('node:fs');
const { chromium } = require(path.resolve(__dirname, '../../web/node_modules/playwright-core'));

const api = process.env.CENDORYX_LICENSE_API || 'http://127.0.0.1:8910';
const email = process.env.CENDORYX_OPERATOR_EMAIL;
const password = process.env.CENDORYX_OPERATOR_PASSWORD;
const totpSecret = process.env.CENDORYX_OPERATOR_TOTP_SECRET;
if (!email || !password || !totpSecret) {
  console.error('Missing CENDORYX_OPERATOR_EMAIL / _PASSWORD / _TOTP_SECRET');
  process.exit(2);
}

let failures = 0;
const check = (label, ok, detail) => {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label}${detail ? ' = ' + detail : ''}`);
  if (!ok) failures++;
};

function totp(secret, at = Date.now()) {
  const crypto = require('node:crypto');
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const c of secret.replace(/=+$/, '').toUpperCase()) {
    const idx = alphabet.indexOf(c);
    if (idx >= 0) bits += idx.toString(2).padStart(5, '0');
  }
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(at / 30000)));
  const h = crypto.createHmac('sha1', key).update(counter).digest();
  const o = h[h.length - 1] & 0xf;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1000000).padStart(6, '0');
}

// Decode an <svg> QR in the page: modules come from the path squares, jsQR reads the raster.
const decodeInPage = async (locator) => locator.evaluate((el) => {
  const svg = el.querySelector('svg');
  if (!svg) return { error: 'no svg' };
  const vb = (svg.getAttribute('viewBox') || '').split(/\s+/).map(Number);
  const size = vb[2];
  const dark = new Set();
  const pathEl = svg.querySelector('path');
  const cmds = pathEl.getAttribute('d').match(/M\d+,\d+l\d+,0 0,\d+ -\d+,0 0,-\d+z/g) || [];
  for (const c of cmds) {
    const m = /^M(\d+),(\d+)l(\d+),0 0,(\d+) -(\d+),0 0,-(\d+)z$/.exec(c);
    if (!m) return { error: 'bad path ' + c };
    const x = +m[1], y = +m[2], w = +m[3];
    for (let dy = 0; dy < w; dy++) for (let dx = 0; dx < w; dx++) dark.add((y + dy) + ',' + (x + dx));
  }
  const scale = 4, pad = 8, px = size * scale + pad * 2;
  const data = new Uint8ClampedArray(px * px * 4).fill(255);
  for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) {
    if (!dark.has(y + ',' + x)) continue;
    for (let sy = 0; sy < scale; sy++) for (let sx = 0; sx < scale; sx++) {
      const i = (((y * scale + pad + sy) * px) + (x * scale + pad + sx)) * 4;
      data[i] = 0; data[i + 1] = 0; data[i + 2] = 0;
    }
  }
  const decoded = window.jsQR(data, px, px);
  return { text: decoded && decoded.data, modules: size };
}, { timeout: 10000 });

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1400, height: 1000 } });
  const external = [];
  page.on('request', (r) => { if (!r.url().startsWith(api) && !r.url().startsWith('data:')) external.push(r.url()); });
  const errs = [];
  page.on('pageerror', (e) => errs.push(String(e)));
  try {
    // jsQR is a test helper only; inject it so it never ships in the dashboard.
    await page.addInitScript({ content: fs.readFileSync(path.join(__dirname, 'vendor/jsQR_test_helper.js'), 'utf8') + '\nwindow.jsQR = jsQR.default || jsQR;' });

    await page.goto(api + '/', { waitUntil: 'domcontentloaded' });
    await page.locator('#login-email').fill(email);
    await page.locator('#login-password').fill(password);
    await page.locator('#login-totp').fill(totp(totpSecret));
    await page.locator('#login-form button[type="submit"]').click();
    await page.locator('#console-view:not(.hidden)').waitFor({ timeout: 15000 });
    check('operator signs in', true);

    // Operator tab: create an operator with 2FA → one-time QR.
    await page.locator('.tab[data-tab="settings"]').click();
    await page.locator('#settings-subtabs [data-go="security"]').click();
    const opEmail = `qr-e2e-${Date.now()}@vendor.example`;
    await page.locator('#op-email').fill(opEmail);
    await page.locator('#op-name').fill('QR E2E Operator');
    await page.locator('#op-role').selectOption('operator');
    await page.locator('#op-password').fill('qr-e2e-password-1234');
    await page.locator('#operator-form button[type="submit"]').click();
    await page.locator('#operator-totp-box:not(.hidden)').waitFor({ timeout: 10000 });
    const newUri = (await page.locator('#new-operator-totp').innerText()).match(/otpauth:\/\/[^\s)]+/)[0];
    const newQr = await decodeInPage(page.locator('#new-operator-totp-qr'));
    check('new operator QR decodes to its otpauth URI', newQr.text === newUri, newQr.text);

    // Viewer created without 2FA, then "Aktifkan 2FA" -> the activation QR.
    const vEmail = `qr-e2e-v-${Date.now()}@vendor.example`;
    await page.locator('#op-email').fill(vEmail);
    await page.locator('#op-name').fill('QR E2E Viewer');
    await page.locator('#op-role').selectOption('viewer');
    await page.locator('#op-enable-2fa').uncheck();
    await page.locator('#op-password').fill('qr-e2e-password-1234');
    await page.locator('#operator-form button[type="submit"]').click();
    const row = page.locator('#operators-table tbody tr', { hasText: vEmail });
    await row.getByRole('button', { name: 'Pasang kode pengaman' }).click();
    await page.locator('#op-2fa-panel:not(.hidden)').waitFor({ timeout: 10000 });
    const opUri = (await page.locator('#op-2fa-secret').innerText()).match(/otpauth:\/\/[^\s)]+/)[0];
    const opQr = await decodeInPage(page.locator('#op-2fa-qr'));
    check('operator activation QR decodes to its otpauth URI', opQr.text === opUri, opQr.text);
    check('manual key still shown beside the QR', (await page.locator('#op-2fa-secret').innerText()).includes(opUri.split('secret=')[1].split('&')[0]), true);

    const externalReal = external.filter((u) => !u.startsWith('chrome-extension://'));
    check('no external network requests', externalReal.length === 0, externalReal.join(', '));
    check('no page errors', errs.length === 0, errs.join(' | '));
  } finally {
    await browser.close();
  }
  console.log(`failures: ${failures}`);
  process.exit(failures > 0 ? 1 : 0);
})().catch((e) => { console.error('aborted: ' + (e && e.message ? e.message : e)); process.exit(1); });
