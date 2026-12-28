#!/usr/bin/env node
// Self-contained Playwright E2E harness for the LicenseCard (mockups M1/M2, mocked API):
// every status (active, grace, pending, revoked, expired, invalid, not connected, error),
// "Check now" (ok / 429 / 409), the connect wizard (fingerprint contract), the offline
// dialog, and the 60 s pending poll. Set SHOT_DIR to also save a screenshot per status.
//
// Usage (from web/, after `pnpm build`):
//   node dev/e2e-license-card-recovery.cjs   (optional: SHOT_DIR=E:\\path\\to\\shots)
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright-core');

const distDir = path.resolve(__dirname, '..', 'dist');
const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.json': 'application/json',
};

function startStaticServer(dir) {
  return new Promise((resolve, reject) => {
    const srv = http.createServer((req, res) => {
      let pathname = '/';
      try {
        pathname = decodeURIComponent(new URL(req.url, 'http://127.0.0.1').pathname);
      } catch {
        res.writeHead(404).end('bad request');
        return;
      }
      const rel = pathname.replace(/^\/+/, '');
      const file = path.join(dir, rel || 'index.html');
      if (!file.startsWith(dir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
        res.writeHead(404).end('not found');
        return;
      }
      res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] || 'application/octet-stream' });
      fs.createReadStream(file).pipe(res);
    });
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address();
      resolve({ server: srv, url: `http://127.0.0.1:${addr.port}` });
    });
  });
}

const SHOT_DIR = process.env.SHOT_DIR;
const SERVER = 'https://lisensi.cendoryx.example';
const INSTALL_ID = 'inst-c70d3a91e5b24f08a6d19b7c42e092f0';
const iso = (days) => new Date(Date.now() + days * 86400000).toISOString();
const ago = (mins) => new Date(Date.now() - mins * 60000).toISOString();
const lic = (state, extra = {}) => ({ configured: true, managed: true, state, devices_used: 62, ...extra });
const full = { edition: 'professional', term: 'annual', seats: 75, expires_at: iso(45), server_url: SERVER, last_check_in: ago(3), last_check_in_at: ago(3), last_result: 'ok' };

const cases = [
  { name: 'aktif', lang: 'id', body: lic('valid', full), title: 'Lisensi aktif', pill: 'Aktif', text: ['62', '/ 75 perangkat', 'Professional', '13 jatah perangkat tersisa · 83% terpakai'], noText: ['Yang perlu dilakukan'] },
  { name: 'grace', lang: 'id', body: lic('grace', { ...full, expires_at: iso(-3), last_result: 'unreachable' }), title: 'Lisensi aktif (masa tenggang)', pill: 'Masa tenggang' },
  { name: 'menunggu', lang: 'id', body: lic('unlicensed', { devices_used: 0, server_url: SERVER, last_check_in_at: ago(1), last_result: 'pending_license', check_in_interval_seconds: 900 }), title: 'Menunggu lisensi', pill: 'Menunggu lisensi', text: ['Yang perlu dilakukan', 'Belum ada kuota', 'Terhubung — belum ada lisensi diterbitkan', 'inst-c70d…92f0', 'tiap 15 menit'] },
  { name: 'dicabut', lang: 'id', body: lic('revoked', { ...full, last_result: 'revoked', revoked_at: '2026-12-15T00:00:00Z', revoked_reason: 'Salah edisi, lisensi pengganti sedang disiapkan.', check_in_interval_seconds: 900 }), title: 'Lisensi dicabut', pill: 'Dicabut', text: ['hanya-baca', 'Yang perlu dilakukan', 'Lisensi dicabut oleh License Server', 'Alasan dari operator', 'Salah edisi, lisensi pengganti sedang disiapkan.', 'tiap 15 menit', 'Hubungkan ulang / Ganti server…', 'Aktifkan dengan kode'] },
  { name: 'dicabut-en', lang: 'en', body: lic('revoked', { ...full, last_result: 'revoked', revoked_at: '2026-12-15T00:00:00Z', revoked_reason: 'Wrong edition, replacement license being prepared.', check_in_interval_seconds: 900 }), title: 'License revoked', pill: 'Revoked', text: ['Operator reason', 'Wrong edition, replacement license being prepared.', 'every 15 minute(s)', 'Reconnect / Change server…', 'Activate with code'] },
  { name: 'kedaluwarsa', lang: 'id', body: lic('expired', { ...full, expires_at: iso(-12), last_result: 'ok' }), title: 'Lisensi kedaluwarsa', pill: 'Kedaluwarsa', text: ['Yang perlu dilakukan', 'berakhir 12 hari lalu', 'Hubungkan ulang / Ganti server…', 'Aktifkan dengan kode'] },
  { name: 'tidak-valid', lang: 'id', body: lic('invalid', { error_reason: 'instance_mismatch', server_url: SERVER, last_check_in_at: ago(5), last_result: 'ok' }), title: 'Lisensi tidak valid', pill: 'Tidak valid', text: ['ID instansi server ini'] },
  { name: 'belum-terhubung', lang: 'id', body: lic('unlicensed', { devices_used: 0 }), title: 'Hubungkan ke License Server', pill: null, text: ['Belum terhubung', 'Tidak ada jaringan?'] },
  { name: 'offline-aktif', lang: 'id', body: lic('valid', { ...full, server_url: undefined, last_check_in: undefined, last_check_in_at: undefined, last_result: undefined }), title: 'Lisensi aktif', pill: 'Aktif', text: ['Hubungkan ke License Server'], noSel: ['[data-testid=license-check-now]'] },
  { name: 'gagal-500', lang: 'id', status: 500, body: { status: 'error', reason: 'db down' }, title: 'Status lisensi tidak tersedia', pill: 'Tidak tersedia' },
  { name: 'aktif-en', lang: 'en', body: lic('valid', { ...full, legacy_v1: true }), title: 'License active', pill: 'Active', text: ['This installation is using a legacy v1 license.', 'Professional', 'Check now', 'Offline mode…'] },
  { name: 'menunggu-en', lang: 'en', body: lic('unlicensed', { devices_used: 0, server_url: SERVER, last_result: 'pending_license', last_check_in_at: ago(1) }), title: 'Awaiting license', pill: 'Awaiting license', text: ['What to do', 'Copy ID'] },
];

async function mount(browser, dashboard, lang, state) {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  await context.addInitScript((l) => localStorage.setItem('cendoryx.lang', l), lang);
  const page = await context.newPage();
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  state.posts = [];
  await page.route('**/v1/**', async (route) => {
    const req = route.request();
    const p = new URL(req.url()).pathname;
    if (p === '/v1/auth/me') {
      return route.fulfill({ json: { admin: { id: '00000000-0000-0000-0000-0000000000a1', tenant_id: '00000000-0000-0000-0000-000000000011', role: 'owner', email: 'budi@nusantara.example', display_name: 'Budi Santoso', instance_admin: true }, expires_at: '2026-12-30T00:00:00Z' } });
    }
    if (p === '/v1/instance/central-tasks' && state.tasks) return route.fulfill({ json: { tasks: state.tasks } });
    if (p === '/v1/license') return route.fulfill({ status: state.status ?? 200, json: state.body });
    if (p === '/v1/instance/health') return route.fulfill({ json: { identity: { instance_id: INSTALL_ID } } });
    if (p === '/v1/instance/license/check-now') { state.posts.push('check-now'); return state.checkNow(route); }
    if (p === '/v1/instance/license' && req.method() === 'POST') { state.posts.push(JSON.parse(req.postData())); return state.update ? state.update(route) : route.fulfill({ status: 204 }); }
    if (p === '/v1/settings') return route.fulfill({ json: { offline_threshold_minutes: 60, default_offline_threshold_minutes: 60, alert_email_to: null, alert_telegram_chat_id: null } });
    return route.fulfill({ status: 404, json: { status: 'not_found', reason: 'stubbed' } });
  });
  await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/settings`, { waitUntil: 'domcontentloaded' });
  return { context, page, pageErrors };
}

(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  if (SHOT_DIR) fs.mkdirSync(SHOT_DIR, { recursive: true });
  const { server, url: dashboard } = await startStaticServer(distDir);
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  try {
    for (const tc of cases) {
      const state = { body: tc.body, status: tc.status };
      const { context, page, pageErrors } = await mount(browser, dashboard, tc.lang, state);
      await page.getByTestId('license-hero-title').waitFor({ timeout: 8000 });
      assert.equal(await page.getByTestId('license-hero-title').innerText(), tc.title, tc.name);
      if (tc.pill) assert.equal(await page.getByTestId('license-pill').innerText(), tc.pill, tc.name);
      const card = page.locator('main').first();
      await page.waitForLoadState("networkidle");
      for (const tid of ['license-other-ways', 'license-other-ways-connected']) {
        const d = page.getByTestId(tid);
        if ((await d.count()) > 0 && (await d.getAttribute('open')) === null) await d.locator('summary').click();
      }
      const bodyText = (await page.locator("body").innerText()).toLowerCase();
      for (const x of tc.text ?? []) assert.ok(bodyText.includes(x.toLowerCase()), `${tc.name}: missing "${x}"`);
      for (const x of tc.noText ?? []) assert.ok(!bodyText.includes(x.toLowerCase()), `${tc.name}: unexpected "${x}"`);
      for (const x of tc.noSel ?? []) assert.equal(await page.locator(x).count(), 0, `${tc.name}: unexpected ${x}`);
      // No horizontal clipping of the card at the mockup width.
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      assert.ok(overflow <= 0, `${tc.name}: horizontal overflow ${overflow}`);
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, `m1-${tc.name}.png`) });
      assert.deepEqual(pageErrors, [], `${tc.name} page errors`);
      void card;
      console.log(`ok: LicenseCard ${tc.name}`);
      await context.close();
    }

    // Check now: success flips the card to active (refetch), 429 cools down, 409 explains.
    {
      const state = { body: cases[2].body };
      state.checkNow = async (route) => { state.body = lic('valid', { ...full, last_result: 'ok' }); return route.fulfill({ json: { result: 'ok', at: new Date().toISOString(), message: 'ok' } }); };
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-hero-title').waitFor();
      await page.getByTestId('license-check-now').click();
      await page.getByText('Lisensi aktif', { exact: true }).waitFor();
      assert.ok(state.posts.includes('check-now'));
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm1-menunggu-setelah-periksa.png') });
      assert.deepEqual(pageErrors, []);
      console.log('ok: Check now installs the license and refreshes the card');
      await context.close();
    }
    {
      const state = { body: cases[2].body };
      state.checkNow = (route) => route.fulfill({ status: 429, headers: { 'Retry-After': '10' }, json: { status: 'rate_limited', reason: 'Tunggu' } });
      const { context, page } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-check-now').click();
      await page.getByText('Tunggu 10 dtk sebelum memeriksa lagi.').waitFor();
      assert.equal(await page.getByTestId('license-check-now').isDisabled(), true);
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm1-periksa-429.png') });
      console.log('ok: Check now 429 shows the wait and disables the button');
      await context.close();
    }
    {
      const state = { body: cases[2].body };
      state.checkNow = (route) => route.fulfill({ status: 409, json: { status: 'not_connected', reason: 'offline' } });
      const { context, page } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-check-now').click();
      await page.getByText('Instalasi ini tidak terhubung ke License Server (mode offline).').waitFor();
      console.log('ok: Check now 409 explains offline mode');
      await context.close();
    }

    // Pending poll: ~60 s while awaiting a license, driven by the fake clock.
    {
      const state = { body: cases[2].body };
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
      await context.addInitScript(() => localStorage.setItem('cendoryx.lang', 'id'));
      const page = await context.newPage();
      await page.clock.install();
      let licenseGets = 0;
      await page.route('**/v1/**', (route) => {
        const p = new URL(route.request().url()).pathname;
        if (p === '/v1/auth/me') return route.fulfill({ json: { admin: { id: 'a', tenant_id: 't', role: 'owner', email: 'o@x.example', display_name: 'O', instance_admin: true }, expires_at: '2026-12-30T00:00:00Z' } });
        if (p === '/v1/license') { licenseGets++; return route.fulfill({ json: state.body }); }
        if (p === '/v1/instance/health') return route.fulfill({ json: { identity: { instance_id: INSTALL_ID } } });
        return route.fulfill({ status: 404, json: { status: 'not_found', reason: 'stubbed' } });
      });
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/settings`, { waitUntil: 'domcontentloaded' });
      await page.getByTestId('license-hero-title').waitFor();
      const before = licenseGets;
      state.body = lic('valid', { ...full });
      await page.clock.fastForward(61000);
      await page.getByText('Lisensi aktif', { exact: true }).waitFor();
      assert.ok(licenseGets > before);
      console.log('ok: pending state polls and picks up the issued license');
      await context.close();
    }

    // Just connected: the first answer still says "never checked in"; the card looks again by
    // itself until the background check-in lands, and gives up if it never does.
    {
      const fresh = lic('valid', { ...full, checkin_never: true, last_check_in: undefined, last_check_in_at: undefined });
      const state = { body: fresh };
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
      await context.addInitScript(() => localStorage.setItem('cendoryx.lang', 'id'));
      const page = await context.newPage();
      await page.clock.install();
      let licenseGets = 0;
      await page.route('**/v1/**', (route) => {
        const p = new URL(route.request().url()).pathname;
        if (p === '/v1/auth/me') return route.fulfill({ json: { admin: { id: 'a', tenant_id: 't', role: 'owner', email: 'o@x.example', display_name: 'O', instance_admin: true }, expires_at: '2026-12-30T00:00:00Z' } });
        if (p === '/v1/license') { licenseGets++; return route.fulfill({ json: state.body }); }
        if (p === '/v1/instance/health') return route.fulfill({ json: { identity: { instance_id: INSTALL_ID } } });
        return route.fulfill({ status: 404, json: { status: 'not_found', reason: 'stubbed' } });
      });
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/settings`, { waitUntil: 'domcontentloaded' });
      const never = page.getByTestId('license-never-checkin');
      await never.waitFor();
      const settle = () => new Promise((r) => setTimeout(r, 100));
      for (let i = 0; i < 20; i++) { await page.clock.fastForward(2000); await settle(); }
      const gaveUp = licenseGets;
      assert.ok(gaveUp >= 10 && gaveUp <= 13, `bounded retries, got ${gaveUp}`);
      await context.close();

      const second = await browser.newContext({ viewport: { width: 1440, height: 900 } });
      await second.addInitScript(() => localStorage.setItem('cendoryx.lang', 'id'));
      const p2 = await second.newPage();
      await p2.clock.install();
      state.body = fresh;
      await p2.route('**/v1/**', (route) => {
        const p = new URL(route.request().url()).pathname;
        if (p === '/v1/auth/me') return route.fulfill({ json: { admin: { id: 'a', tenant_id: 't', role: 'owner', email: 'o@x.example', display_name: 'O', instance_admin: true }, expires_at: '2026-12-30T00:00:00Z' } });
        if (p === '/v1/license') return route.fulfill({ json: state.body });
        if (p === '/v1/instance/health') return route.fulfill({ json: { identity: { instance_id: INSTALL_ID } } });
        return route.fulfill({ status: 404, json: { status: 'not_found', reason: 'stubbed' } });
      });
      await p2.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/settings`, { waitUntil: 'domcontentloaded' });
      await p2.getByTestId('license-never-checkin').waitFor();
      state.body = lic('valid', { ...full });
      await p2.clock.fastForward(2500);
      await p2.getByTestId('license-never-checkin').waitFor({ state: 'detached' });
      console.log('ok: a fresh connection refreshes itself once the first check-in lands');
      await second.close();
    }

    // Connect wizard: opens from "not connected", keeps the fingerprint/consent contract.
    {
      const state = { body: cases.find((c) => c.name === 'belum-terhubung').body };
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-other-ways').locator('summary').click();
      await page.getByRole('button', { name: 'Hubungkan ke License Server' }).click();
      const dlg = page.getByRole('dialog');
      await dlg.getByRole('button', { name: 'Lanjut' }).waitFor();
      assert.equal(await dlg.getByRole('button', { name: 'Lanjut' }).isDisabled(), true);
      await dlg.getByLabel('URL Server Lisensi (HTTPS)').fill(SERVER);
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm2-1.png') });
      await dlg.getByRole('button', { name: 'Lanjut' }).click();
      await dlg.getByLabel('Kode registrasi sekali pakai').fill('REG-CODE-123');
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm2-2.png') });
      await dlg.getByRole('button', { name: 'Lanjut' }).click();
      const submit = dlg.getByRole('button', { name: 'Hubungkan', exact: true });
      assert.equal(await submit.isDisabled(), true);
      await dlg.getByLabel('Sidik jari otoritas (dari operator)').fill('xyz');
      await dlg.getByText('Sidik jari harus tepat 64 karakter heksadesimal.').waitFor();
      const fp = '5339 5E45 A1C7 08B2 9D4F 61E0 7A3C 2B88'.replace(/ /g, '').toLowerCase().padEnd(64, '0');
      await dlg.getByLabel('Sidik jari otoritas (dari operator)').fill(fp.toUpperCase());
      assert.equal(await submit.isDisabled(), true, 'consent is required');
      await dlg.getByRole('checkbox').check();
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm2-3.png') });
      state.update = (route) => route.fulfill({ status: 400, json: { status: 'authority_fingerprint_mismatch', reason: 'mismatch' } });
      await submit.click();
      await dlg.getByText('Registrasi ditolak: sidik jari otoritas server').waitFor();
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm2-3-ditolak.png') });
      assert.deepEqual(state.posts[0], { action: 'register', url: SERVER, code: 'REG-CODE-123', expected_authority_fingerprint: fp });
      state.update = (route) => { state.body = lic('unlicensed', { devices_used: 0, server_url: SERVER, last_result: 'pending_license' }); return route.fulfill({ status: 204 }); };
      await dlg.getByRole('button', { name: 'Kembali' }).click();
      await dlg.getByLabel('Kode registrasi sekali pakai').fill('REG-CODE-456');
      await dlg.getByRole('button', { name: 'Lanjut' }).click();
      await dlg.getByRole('button', { name: 'Hubungkan', exact: true }).click();
      await page.getByTestId('license-hero-title').filter({ hasText: 'Menunggu lisensi' }).waitFor();
      await page.getByRole('dialog').waitFor({ state: 'detached' });
      assert.equal(state.posts[1].code, 'REG-CODE-456');
      assert.deepEqual(pageErrors, []);
      console.log('ok: connect wizard keeps the fingerprint contract and ends in Menunggu lisensi');
      await context.close();
    }

    // Activation code flow & Switch server flow (parity with pre-redesign LicenseCard).
    {
      const state = { body: cases.find((c) => c.name === 'belum-terhubung').body };
      state.update = (route) => { state.body = lic('valid', { ...full }); return route.fulfill({ status: 204 }); };
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-other-ways').locator('summary').click();
      await page.getByRole('button', { name: 'Punya kode aktivasi? Aktifkan dengan kode' }).click();
      const dlg = page.getByRole('dialog');
      await dlg.getByLabel('URL Server Lisensi').fill(SERVER);
      await dlg.getByRole('textbox', { name: /^Kode aktivasi/ }).fill('ACT-CODE-789');
      // A one-time code typed from a message is shown, not masked (4a).
      assert.equal(await dlg.getByRole('textbox', { name: /^Kode aktivasi/ }).getAttribute('type'), 'text');
      await page.waitForTimeout(250);
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm2-activate.png') });
      await dlg.getByRole('button', { name: 'Aktifkan online' }).click();
      await page.getByTestId('license-hero-title').filter({ hasText: 'Lisensi aktif' }).waitFor();
      await page.getByRole('dialog').waitFor({ state: 'detached' });
      assert.deepEqual(state.posts[0], { action: 'activate', url: SERVER, code: 'ACT-CODE-789' });
      assert.deepEqual(pageErrors, []);
      console.log('ok: activate with code posts action=activate and flips to active');
      await context.close();
    }
    {
      const state = { body: cases[0].body };
      const nextUrl = 'https://dr.cendoryx.example';
      state.update = (route) => { state.body = lic('valid', { ...full, server_url: nextUrl }); return route.fulfill({ status: 204 }); };
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-other-ways-connected').locator('summary').click();
      await page.getByRole('button', { name: 'Ganti server…' }).click();
      const dlg = page.getByRole('dialog');
      const urlInput = dlg.getByLabel('URL Server Lisensi');
      assert.equal(await urlInput.inputValue(), SERVER);
      await urlInput.fill(nextUrl);
      await page.waitForTimeout(250);
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm2-switch.png') });
      await dlg.getByRole('button', { name: 'Ganti Server Lisensi', exact: true }).click();
      // Changing the server is confirmed, with the consequence written first.
      await page.getByTestId('confirm-dialog-proceed').click();
      await page.waitForFunction(() => !document.querySelector('[role="dialog"]'));
      assert.deepEqual(state.posts[0], { action: 'switch', url: nextUrl });
      assert.deepEqual(pageErrors, []);
      console.log('ok: change server posts action=switch');
      await context.close();
    }

    // A used code on an already licensed MDM: the licence stayed, and the message says so (4e).
    {
      const state = { body: cases[0].body };
      state.update = (route) => route.fulfill({ status: 409, json: { status: 'downgrade_v2_rejected', reason: 'activation codes only issue v2 licenses' } });
      const { context, page } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-other-ways-connected').locator('summary').click();
      await page.getByRole('button', { name: 'Ganti server…' }).click();
      const dlg = page.getByRole('dialog');
      await dlg.getByRole('textbox', { name: /^Kode aktivasi/ }).fill('CDX-USED-CODE');
      await dlg.getByRole('button', { name: /Aktifkan online|Ganti Server Lisensi/ }).last().click();
      const alert = dlg.getByRole('alert').filter({ hasText: 'Kode aktivasi' });
      await alert.waitFor();
      const text = await alert.innerText();
      assert.match(text, /^Lisensi Anda tidak berubah\./);
      assert.match(text, /sudah dipakai/);
      assert.doesNotMatch(text, /belum terpasang|\bv[23]\b/);
      console.log('ok: a used code on a licensed MDM says the license did not change');
      await context.close();
    }

    // Offline dialog wraps the request download + file upload (and confirms leaving the server).
    {
      const state = { body: cases[0].body };
      const { context, page } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-other-ways-connected').locator('summary').click();
      await page.getByRole('button', { name: 'Mode offline…' }).click();
      const dlg = page.getByRole('dialog');
      await dlg.getByRole('link', { name: 'Unduh permintaan offline' }).waitFor();
      if (SHOT_DIR) await page.screenshot({ path: path.join(SHOT_DIR, 'm2-offline.png') });
      await dlg.getByLabel('Unggah berkas lisensi bertanda tangan digital').setInputFiles({ name: 'license.json', mimeType: 'application/json', buffer: Buffer.from('{"license":{}}') });
      await page.getByTestId('confirm-dialog-proceed').click();
      await page.getByTestId('confirm-dialog-proceed').waitFor({ state: 'detached' });
      assert.deepEqual(state.posts[0], { action: 'import', file: { license: {} }, confirm_offline: true });
      console.log('ok: offline dialog upload asks for confirmation and posts import');
      await context.close();
    }

    // Revoked card: "Hubungkan ulang / Ganti server…" opens register mode with URL prefilled
    // and maps server rejection codes (code_used, customer_mismatch, key_mismatch) to clear Indonesian guidance.
    {
      const state = { body: cases.find((c) => c.name === 'dicabut').body };
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-other-ways-connected').locator('summary').click();
      await page.getByRole('button', { name: 'Hubungkan ulang / Ganti server…' }).click();
      const dlg = page.getByRole('dialog');
      const urlInput = dlg.getByLabel('URL Server Lisensi (HTTPS)');
      assert.equal(await urlInput.inputValue(), SERVER);
      await dlg.getByRole('button', { name: 'Lanjut' }).click();
      await dlg.getByLabel('Kode registrasi sekali pakai').fill('CDX-REG-USED-0001');
      await dlg.getByRole('button', { name: 'Lanjut' }).click();
      const fp = '5339 5E45 A1C7 08B2 9D4F 61E0 7A3C 2B88'.replace(/ /g, '').toLowerCase().padEnd(64, '0');
      await dlg.getByLabel('Sidik jari otoritas (dari operator)').fill(fp);
      await dlg.getByRole('checkbox').check();
      state.update = (route) => route.fulfill({ status: 409, json: { status: 'code_used', reason: 'registration code has already been redeemed' } });
      await dlg.getByRole('button', { name: 'Hubungkan', exact: true }).click();
      await dlg.getByText('Kode sudah pernah dipakai.').waitFor();
      state.update = (route) => route.fulfill({ status: 409, json: { status: 'key_mismatch', reason: 'key mismatch' } });
      await dlg.getByRole('button', { name: 'Kembali' }).click();
      await dlg.getByLabel('Kode registrasi sekali pakai').fill('CDX-REG-KEY0-0002');
      await dlg.getByRole('button', { name: 'Lanjut' }).click();
      await dlg.getByRole('button', { name: 'Hubungkan', exact: true }).click();
      await dlg.getByText('Instalasi ini sudah terdaftar di Server Lisensi dengan kunci identitas berbeda.').waitFor();
      assert.deepEqual(pageErrors, []);
      console.log('ok: revoked card reconnect flow shows clear Indonesian error guidance');
      await context.close();
    }

    // A refused Kode Koneksi shows right under the input, which stays ready for a new one.
    {
      const state = { body: cases.find((c) => c.name === 'belum-terhubung').body };
      state.update = (route) => route.fulfill({ status: 409, json: { status: 'code_used', reason: 'registration code has already been redeemed' } });
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      const input = page.getByTestId('connection-code-input');
      await input.fill('CDX1.' + Buffer.from(JSON.stringify({ u: SERVER, k: 'CDX-REG-USED-0001', f: 'a'.repeat(64) })).toString('base64url'));
      await page.getByTestId('connection-code-check').click();
      await page.getByTestId('connection-code-consent').check();
      await page.getByTestId('connection-code-confirm').click();
      const error = page.getByTestId('connection-code-error');
      await error.getByText('Kode sudah pernah dipakai.').waitFor();
      assert.equal(await error.getAttribute('role'), 'alert');
      assert.ok(!(await error.innerText()).includes('Periksa sekarang'), 'nothing is connected yet: there is no Check now');
      assert.equal(await input.inputValue(), '');
      assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('data-testid')), 'connection-code-input');
      assert.equal(await page.getByText('Kode sudah pernah dipakai.').count(), 1, 'the refusal is shown once');
      await input.fill('CDX1.x');
      assert.equal(await error.count(), 0, 'typing a new code clears the error');
      assert.deepEqual(pageErrors, []);
      console.log('ok: refused connection code shows under the input and keeps it ready');
      await context.close();
    }

    // An offline-licensed install can still paste the Connection Code the seller sends.
    {
      const state = { body: cases.find((c) => c.name === 'offline-aktif').body };
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      await page.getByTestId('license-hero-title').waitFor();
      assert.equal(await page.getByTestId('connection-code-card').count(), 0);
      await page.getByRole('button', { name: 'Hubungkan ke License Server' }).click();
      await page.getByTestId('connection-code-input').waitFor();
      assert.deepEqual(pageErrors, []);
      console.log('ok: an offline license offers the Connection Code box');
      await context.close();
    }

    // A task this build cannot run does not ask the admin for an approval.
    {
      const state = { body: cases[0].body, tasks: [{ id: 't1', action_type: 'backup_local', status: 'pending_customer_approval', proposed_at: ago(5), expires_at: iso(1) }] };
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/settings?tab=server`);
      const panel = page.getByTestId('central-tasks-panel');
      await panel.getByText('Tidak bisa dijalankan di versi ini').waitFor();
      assert.equal(await panel.getByText('Menunggu persetujuan Anda').count(), 0);
      assert.equal(await panel.getByRole('button', { name: 'Setujui & jalankan' }).count(), 0);
      assert.deepEqual(pageErrors, []);
      console.log('ok: a task that cannot run does not wait on the admin');
      await context.close();
    }

    // Check now turns an expired card active: no stale red banner, the ended package stays as a note.
    {
      const ended = { id: 'expired:p1', kind: 'expired', severity: 'danger', package_kind: 'seats', seats: 5, edition: 'professional', expires_at: iso(-1) };
      const state = { body: lic('expired', { ...full, reminders: [ended] }) };
      state.checkNow = (route) => { state.body = lic('valid', { ...full, reminders: [ended] }); return route.fulfill({ json: { result: 'ok', at: new Date().toISOString(), message: 'ok' } }); };
      const { context, page, pageErrors } = await mount(browser, dashboard, 'id', state);
      const note = page.getByTestId('license-reminder-expired');
      await note.waitFor();
      assert.equal(await note.getAttribute('role'), 'alert', 'with nothing active the ended package is an error');
      assert.equal(await page.getByText('Lisensi atau paket berakhir').count(), 1);
      await page.getByTestId('license-check-now').click();
      await page.getByTestId('license-hero-title').filter({ hasText: 'Lisensi aktif' }).waitFor();
      assert.equal(await page.getByText('Lisensi atau paket berakhir').count(), 0, 'stale expired banner');
      assert.equal(await note.getAttribute('role'), 'status', 'with an active package it is information');
      assert.deepEqual(pageErrors, []);
      console.log('ok: an active license shows no expired banner, the ended package is a note');
      await context.close();
    }
  } finally {
    await browser.close();
    server.close();
  }
})();
