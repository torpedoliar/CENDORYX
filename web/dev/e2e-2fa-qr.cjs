#!/usr/bin/env node
// Browser proof (synthetic data, mocked API, no backend/DB) that the MDM dashboard's two
// 2FA enrolment screens render a QR that decodes to the otpauth URI the API returned:
//   1. first-run setup wizard (admin step, "use 2FA" checkbox)
//   2. Settings -> Security -> Enable 2FA
// Also asserts no request leaves the dashboard/mock origins (offline QR).
//
//   node dev/e2e-2fa-qr.cjs            (dashboard dev server at CENDORYX_DASHBOARD, default http://127.0.0.1:5199)
const path = require('node:path');
const fs = require('node:fs');
const { chromium } = require('playwright-core');

const dash = process.env.CENDORYX_DASHBOARD || 'http://127.0.0.1:5199';
const API = 'http://127.0.0.1:19999';
const SECRET = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP';
const uri = (who) => `otpauth://totp/Cendoryx:${who}?secret=${SECRET}&issuer=Cendoryx`;
const jsqrSrc = fs.readFileSync(path.resolve(__dirname, '../../server/dev/vendor/jsQR_test_helper.js'), 'utf8') + '\nwindow.jsQR = jsQR.default || jsQR;';

let failures = 0;
const check = (label, ok, detail) => { console.log(`${ok ? 'ok  ' : 'FAIL'} ${label}${detail ? ' = ' + detail : ''}`); if (!ok) failures++; };

const admin = { id: 'a1', email: 'owner@example.test', display_name: 'Owner', role: 'owner', tenant_id: 't1', instance_admin: true };

async function decode(page, locator) {
  return locator.evaluate(async (svg) => {
    const xml = new XMLSerializer().serializeToString(svg);
    const img = new Image();
    await new Promise((res, rej) => { img.onload = res; img.onerror = rej; img.src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(xml); });
    const px = 400, c = document.createElement('canvas'); c.width = c.height = px;
    const g = c.getContext('2d'); g.drawImage(img, 0, 0, px, px);
    const d = g.getImageData(0, 0, px, px);
    const r = window.jsQR(d.data, px, px);
    return r && r.data;
  });
}

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const external = [];
  const mkPage = async (mode) => {
    const ctx = await browser.newContext({ viewport: { width: 1400, height: 1000 } });
    const page = await ctx.newPage();
    await page.addInitScript({ content: jsqrSrc });
    await page.addInitScript(() => localStorage.setItem('cendoryx.lang', 'en'));
    page.on('request', (r) => { const u = r.url(); if (!u.startsWith(dash) && !u.startsWith(API) && !u.startsWith('data:') && !u.startsWith('blob:') && !u.startsWith('chrome-extension://')) external.push(u); });
    page.on('pageerror', (e) => console.log('pageerror', String(e)));
    await page.route(API + '/**', async (route) => {
      const req = route.request();
      const url = new URL(req.url());
      const cors = { 'access-control-allow-origin': dash, 'access-control-allow-credentials': 'true', 'access-control-allow-headers': 'content-type,accept', 'access-control-allow-methods': 'GET,POST,PUT,DELETE,OPTIONS' };
      const json = (status, body) => route.fulfill({ status, headers: { ...cors, 'content-type': 'application/json' }, body: JSON.stringify(body) });
      if (req.method() === 'OPTIONS') return route.fulfill({ status: 204, headers: cors });
      const p = url.pathname;
      if (p === '/v1/auth/me') return mode === 'setup' ? json(503, { status: 'setup_required' }) : json(200, { admin, expires_at: '2099-01-01T00:00:00Z' });
      if (p === '/v1/setup/verify') return json(200, { status: 'ok' });
      if (p === '/v1/setup/totp') return json(200, { secret: SECRET, otpauth_uri: uri('setup') });
      if (p === '/v1/auth/2fa') return json(200, { two_factor_enabled: false });
      if (p === '/v1/auth/2fa/begin') return json(200, { secret: SECRET, otpauth_uri: uri('settings') });
      return json(404, { status: 'not_found' });
    });
    return page;
  };

  // 1) Setup wizard
  {
    const page = await mkPage('setup');
    await page.goto(`${dash}/?api=${encodeURIComponent(API)}`);
    await page.getByPlaceholder('XXXXX-XXXXX-XXXXX-XXXXX').fill('AAAAA-BBBBB-CCCCC-DDDDD');
    const nextBtn = () => page.locator('form button[type="submit"]');
    await nextBtn().click();
    await page.locator('input[aria-label]').first().waitFor();
    await page.getByRole('textbox', { name: /organi[sz]ation/i }).fill('PT Contoh');
    await page.getByRole('textbox', { name: /site/i }).first().fill('HQ');
    await page.getByRole('textbox', { name: /group/i }).first().fill('Kiosk');
    await nextBtn().click();
    await page.locator('input[autocomplete="name"]').fill('Owner Test');
    await page.locator('input[autocomplete="username"]').fill('owner@example.test');
    await page.locator('input[type="checkbox"]').check();
    await page.locator('[data-testid="setup-totp-secret"]').waitFor({ timeout: 10000 });
    const text = await decode(page, page.locator('svg[aria-label="QR code"]').first());
    check('setup wizard QR decodes to its otpauth URI', text === uri('setup'), text);
    check('setup wizard still shows the manual key', (await page.locator('[data-testid="setup-totp-secret"]').innerText()).trim() === SECRET);
    await page.context().close();
  }

  // 2) Settings -> Security
  {
    const page = await mkPage('signedin');
    await page.goto(`${dash}/?api=${encodeURIComponent(API)}#/organization`);
    await page.getByRole('button', { name: /enable/i }).first().click();
    await page.locator('input[autocomplete="current-password"]').first().fill('synthetic-password-123');
    await page.getByRole('button', { name: /continue|generate|next|show/i }).last().click();
    await page.locator('svg[aria-label="QR code"]').first().waitFor({ timeout: 10000 });
    const text = await decode(page, page.locator('svg[aria-label="QR code"]').first());
    check('Settings > Security QR decodes to its otpauth URI', text === uri('settings'), text);
    check('Settings > Security still shows the manual key', await page.getByText(SECRET).first().isVisible());
    await page.context().close();
  }

  check('no external network requests', external.length === 0, external.join(', '));
  await browser.close();
  console.log(`failures: ${failures}`);
  process.exit(failures ? 1 : 0);
})().catch((e) => { console.error('aborted: ' + (e && e.message ? e.message : e)); process.exit(1); });
