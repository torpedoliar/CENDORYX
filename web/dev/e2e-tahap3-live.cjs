#!/usr/bin/env node
// Real-server E2E for Tahap 3: home "Needs action", search, error messages, empty states and
// confirmations. Failure and calm states are stubbed per request; everything else is the real API.
//
// Env: CENDORYX_DASHBOARD, CENDORYX_API, CENDORYX_TOTP_SECRET, SHOT_DIR (optional),
//      TAHAP3_PG_NAME (throwaway postgres container, used to add a view-only account and to
//      make the owner an instance admin, who alone may see the backup state).
const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright-core');
const { resolveTotpCode } = require('./totp.cjs');

const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18778';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const viewerEmail = 'viewer-t3@sinarlogam.example';
const shotDir = process.env.SHOT_DIR || '';
const pgName = process.env.TAHAP3_PG_NAME || '';

const url = (hash) => `${dashboard}/?api=${encodeURIComponent(api)}#${hash}`;
const SECRET = 'pq: password=hunter2 relation secret_table';

async function shot(page, name) {
  if (!shotDir) return;
  fs.mkdirSync(shotDir, { recursive: true });
  for (const [width, height] of [[1280, 800], [390, 844]]) {
    await page.setViewportSize({ width, height });
    await page.waitForTimeout(350);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    assert.ok(overflow <= 1, `${name}-${width}: horizontal overflow ${overflow}px`);
    await page.screenshot({ path: path.join(shotDir, `${name}-${width}.png`) });
  }
  await page.setViewportSize({ width: 1280, height: 800 });
}

async function signIn(browser, who) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const page = await context.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(String(e)));
  await page.goto(url('/'), { waitUntil: 'domcontentloaded' });
  await page.locator('input[autocomplete="username"]').fill(who);
  await page.locator('input[autocomplete="current-password"]').fill(password);
  await page.getByRole('button', { name: 'Lanjut' }).click();
  await page.getByLabel('Kode autentikator').fill(resolveTotpCode(''));
  await page.getByRole('button', { name: 'Verifikasi kode' }).click();
  await page.locator('aside nav').waitFor({ state: 'attached', timeout: 20000 });
  return { context, page, errors };
}

const json = (body, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body), headers: { 'access-control-allow-origin': dashboard, 'access-control-allow-credentials': 'true' } });
const on = (page, pathname, handler) => page.route((u) => u.origin === new URL(api).origin && u.pathname === pathname, (route) => route.request().method() === 'GET' ? handler(route) : route.continue());
const goto = async (page, hash) => {
  await page.goto(url('/blank'), { waitUntil: 'domcontentloaded' });
  await page.goto(url(hash), { waitUntil: 'domcontentloaded' });
  await page.reload({ waitUntil: 'domcontentloaded' });
};

async function home(page) {
  const card = page.getByTestId('todo-card');

  // Real data first: the seeded fleet has never sent a heartbeat, so phones are disconnected.
  await goto(page, '/overview');
  await card.getByText(/HP tidak tersambung/).first().waitFor({ timeout: 20000 });
  assert.equal(await page.getByTestId('todo-clear').count(), 0);

  await on(page, '/v1/license', (r) => r.fulfill(json({ state: 'expired', configured: true, writes_blocked: true, devices_used: 5 })));
  await on(page, '/v1/notifications', (r) => r.fulfill(json({ status: 'error', reason: SECRET }, 500)));
  await on(page, '/v1/instance/health', (r) => r.fulfill(json({ database: { ok: true, latency_ms: 1 }, disk: {}, certificates: {}, notifications: {}, devices: {}, agent_versions: [], checked_at: new Date().toISOString(), last_backup: { id: 'b', status: 'failed', trigger: 'schedule', started_at: new Date().toISOString(), destination: '/x', size_bytes: 0 } })));
  await goto(page, '/overview');
  await card.getByText('Lisensi sudah habis').waitFor({ timeout: 20000 });
  await card.getByText('Backup terakhir gagal').waitFor();
  await card.getByText('Peringatan belum bisa diperiksa').waitFor();
  const text = await card.innerText();
  assert.equal(text.includes('hunter2'), false, 'server prose must never reach the screen');
  assert.match(text, /Detail: HTTP 500/);
  assert.equal(await page.getByTestId('todo-clear').count(), 0, 'a failed check is never "all clear"');
  // One button per row.
  for (const row of await card.locator('[data-todo]').all()) assert.equal(await row.getByRole('button').count(), 1);
  await shot(page, 't3-beranda-masalah');
  await page.unrouteAll({ behavior: 'ignoreErrors' });

  await on(page, '/v1/license', (r) => r.fulfill(json({ state: 'valid', configured: true, devices_used: 1, seats: 10 })));
  await on(page, '/v1/notifications', (r) => r.fulfill(json({ generated_at: new Date().toISOString(), unread: 0, truncated: false, groups: [] })));
  await on(page, '/v1/devices', (r) => r.fulfill(json({ devices: [], next_page_token: '' })));
  await on(page, '/v1/policies', (r) => r.fulfill(json({ policies: [] })));
  await on(page, '/v1/overview', (r) => r.fulfill(json({ devices_total: 1, devices_online: 1, devices_offline: 0, alerts_open: 0, alerts_acknowledged: 0, shifts_active: 0, app_releases: 1 })));
  await on(page, '/v1/instance/health', (r) => r.fulfill(json({ database: { ok: true, latency_ms: 1 }, disk: {}, certificates: {}, notifications: {}, devices: {}, agent_versions: [], checked_at: new Date().toISOString() })));
  await goto(page, '/overview');
  await page.getByTestId('todo-clear').waitFor({ timeout: 20000 });
  await shot(page, 't3-beranda-aman');
  await page.unrouteAll({ behavior: 'ignoreErrors' });
  console.log('ok: home shows real problems, unchecked sources, and all-clear only when everything answered');
}

async function search(page, { owner, serial }) {
  const box = page.getByRole('combobox');
  const options = page.getByRole('option');
  await goto(page, '/overview');
  await page.getByTestId('todo-card').waitFor({ timeout: 20000 });
  const trigger = page.getByRole('button', { name: /Cari menu, HP, atau orang/ });
  await trigger.focus();
  await page.keyboard.press('Enter');
  await box.waitFor();
  for (const term of ['seat', 'retire', 'enrollment', 'kebijakan', 'kiosk', 'spki']) {
    await box.fill(term);
    // "Tambah HP" follows the role since #60: view-only must not be offered it.
    if (term === 'enrollment' && !owner) assert.equal(await options.filter({ hasText: 'Tambah HP' }).count(), 0, 'view-only is not offered to add phones');
    else assert.ok(await options.count() > 0, `old term "${term}" finds nothing`);
  }
  await box.fill(serial);
  await options.filter({ hasText: serial }).first().waitFor({ timeout: 10000 });
  if (owner) {
    await box.fill('Sari Tahap');
    await options.filter({ hasText: 'Sari Tahap' }).first().waitFor({ timeout: 10000 });
    await shot(page, 't3-cari-orang');
  } else {
    await box.fill('Sari Tahap');
    assert.equal(await options.filter({ hasText: 'Sari Tahap' }).count(), 0, 'view-only must not find people');
    for (const forbidden of ['operator', 'audit', 'kesehatan']) {
      await box.fill(forbidden);
      const labels = (await options.allInnerTexts()).join('|');
      assert.equal(/Operator & shift|Riwayat aktivitas|Kesehatan sistem/.test(labels), false, `view-only sees a forbidden page for "${forbidden}": ${labels}`);
    }
  }
  await box.fill('enrollment');
  if (owner) await shot(page, 't3-cari');
  await page.keyboard.press('Tab');
  assert.equal(await box.evaluate((el) => el === document.activeElement), true, 'Tab stays in the search box');
  await page.keyboard.press('Escape');
  await box.waitFor({ state: 'detached' });
  assert.equal(await trigger.evaluate((el) => el === document.activeElement), true, 'focus returns to the search button');
  await page.keyboard.press('Control+k');
  await box.fill('katalog');
  await page.keyboard.press('Enter');
  await page.waitForURL(/#\/apps/);
  console.log(`ok: search (${owner ? 'owner' : 'view-only'}): old terms, phones, people by permission, Tab/Enter/Esc`);
}

async function errorsAndEmpty(page) {
  await on(page, '/v1/groups', (r) => r.fulfill(json({ status: 'error', reason: SECRET }, 500)));
  await goto(page, '/groups');
  const alert = page.getByRole('alert').filter({ hasText: 'Detail:' }).first();
  await alert.waitFor({ timeout: 20000 });
  const lines = (await alert.innerText()).split('\n').filter(Boolean);
  assert.equal(lines.length, 3, `what / what to do / detail, got ${JSON.stringify(lines)}`);
  assert.match(lines[2], /^Detail: HTTP 500/);
  assert.equal(lines.join(' ').includes('hunter2'), false);
  await shot(page, 't3-pesan-gagal');
  await page.unrouteAll({ behavior: 'ignoreErrors' });

  await on(page, '/v1/groups', (r) => r.fulfill(json({ groups: [] })));
  await goto(page, '/groups');
  const empty = page.getByTestId('empty-groups');
  await empty.waitFor({ timeout: 20000 });
  await empty.getByRole('button', { name: 'Buat grup pertama' }).click();
  assert.equal(await page.locator('#new-group-name').evaluate((el) => el === document.activeElement), true);
  await shot(page, 't3-halaman-kosong');
  await page.unrouteAll({ behavior: 'ignoreErrors' });

  await on(page, '/v1/devices', (r) => r.fulfill(json({ devices: [], next_page_token: '' })));
  await goto(page, '/devices');
  await page.getByTestId('empty-devices').getByRole('link').waitFor({ timeout: 20000 });
  await shot(page, 't3-halaman-kosong-hp');
  await page.unrouteAll({ behavior: 'ignoreErrors' });
  console.log('ok: one shared three-line error without server prose; empty pages offer the first step');
}

async function confirmations(page, deviceId) {
  const deletes = [];
  page.on('request', (r) => { if (r.method() === 'DELETE' || /\/retire$/.test(r.url())) deletes.push(r.url()); });
  await goto(page, '/groups');
  const del = page.getByRole('button', { name: /^Hapus grup/ }).first();
  await del.waitFor({ timeout: 20000 });
  await del.click();
  const dialog = page.getByRole('dialog');
  await dialog.getByText(/ikut terhapus/).waitFor();
  await shot(page, 't3-konfirmasi-hapus');
  for (let i = 0; i < 4; i++) {
    await page.keyboard.press('Tab');
    assert.equal(await dialog.evaluate((el) => el.contains(document.activeElement)), true, 'Tab stays inside the confirmation');
  }
  await page.keyboard.press('Escape');
  await dialog.waitFor({ state: 'detached' });
  await del.click();
  await page.getByTestId('confirm-dialog-cancel').focus();
  await page.keyboard.press('Enter');
  await dialog.waitFor({ state: 'detached' });

  await goto(page, `/devices/${deviceId}`);
  const release = page.getByRole('button', { name: 'Lepas perangkat' }).first();
  await release.waitFor({ timeout: 20000 });
  await release.click();
  await dialog.waitFor();
  assert.equal(await dialog.evaluate((el) => el.contains(document.activeElement)), true, 'focus moves into the release dialog');
  assert.equal(await dialog.getByRole('button', { name: 'Lepas perangkat' }).isDisabled(), true, 'serial still has to be typed');
  await dialog.getByRole('radio', { name: /Hapus semua data HP/ }).click();
  assert.equal(await dialog.getByRole('button', { name: /Hapus semua data HP & lepas/ }).isDisabled(), true);
  await shot(page, 't3-konfirmasi-hapus-data');
  await page.keyboard.press('Escape');
  await dialog.waitFor({ state: 'detached' });
  assert.deepEqual(deletes, [], 'cancelling must not change anything');
  console.log('ok: consequences first, Tab/Enter/Esc, existing serial check kept');
}

async function main() {
  assert.ok(pgName, 'TAHAP3_PG_NAME is required');
  const sql = (q) => execFileSync('docker', ['exec', pgName, 'psql', '-U', 'cendoryx_migrator', '-d', 'cendoryx', '-qc', q]);
  sql(`UPDATE admin_user SET instance_admin = true WHERE email = '${email}'`);
  const browser = await chromium.launch({ channel: 'chrome' });
  try {
    const owner = await signIn(browser, email);
    const get = async (p) => (await owner.page.request.get(`${api}${p}`)).json();
    const device = (await get('/v1/devices?page_size=1')).devices[0];
    const site = (await get('/v1/sites')).sites[0];
    const created = await owner.page.request.post(`${api}/v1/operators`, { headers: { Origin: dashboard }, data: { site_id: site.id, employee_id: 'T3-001', name: 'Sari Tahap Tiga' } });
    assert.ok(created.ok() || created.status() === 409, `create operator: ${created.status()}`);

    await home(owner.page);
    await search(owner.page, { owner: true, serial: device.serial_number || device.name });
    await errorsAndEmpty(owner.page);
    await confirmations(owner.page, device.id);
    assert.deepEqual(owner.errors, [], 'no page errors');
    await owner.context.close();

    sql(`INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
       SELECT gen_random_uuid(), tenant_id, '${viewerEmail}', 'Lihat Saja', password_hash, totp_secret, 'viewer'
       FROM admin_user WHERE email = '${email}' ON CONFLICT (email) DO NOTHING`);
    const viewer = await signIn(browser, viewerEmail);
    await search(viewer.page, { owner: false, serial: device.serial_number || device.name });
    await goto(viewer.page, '/overview');
    await viewer.page.getByTestId('todo-card').locator('[data-todo]').first().waitFor({ timeout: 20000 });
    assert.equal(await viewer.page.getByText('Atur lisensi').count(), 0, 'view-only gets no manage button');
    await on(viewer.page, '/v1/devices', (r) => r.fulfill(json({ devices: [], next_page_token: '' })));
    await goto(viewer.page, '/devices');
    const empty = viewer.page.getByTestId('empty-devices');
    await empty.getByText('Minta admin menambahkan HP pertama.').waitFor({ timeout: 20000 });
    assert.equal(await empty.getByRole('button').count(), 0);
    assert.equal(await viewer.page.getByRole('button', { name: 'Tambah HP' }).count(), 0, 'view-only is not offered to add phones');
    await shot(viewer.page, 't3-hanya-lihat');
    assert.deepEqual(viewer.errors, [], 'no page errors (view-only)');
    console.log('ok: view-only account');
  } finally {
    await browser.close();
  }
}

main().catch((e) => { console.error(e); process.exit(1); });
