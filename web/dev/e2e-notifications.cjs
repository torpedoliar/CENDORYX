#!/usr/bin/env node
// Self-contained Playwright harness for the bell (stubbed API): counts, every kind lands on its
// destination and highlights it, mark-all, keyboard, failure state, 390 px and reduced motion.
//
// Usage (from web/, after `pnpm build`):  node dev/e2e-notifications.cjs
// CENDORYX_SHOTS=<folder> also saves the four review screenshots there.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright-core');

const distDir = path.resolve(__dirname, '..', 'dist');
const shots = process.env.CENDORYX_SHOTS;
const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml', '.woff2': 'font/woff2' };

const SITE = '00000000-0000-4000-8000-000000000011';
const DEVICE = '00000000-0000-4000-8000-000000000101';
const ago = (minutes) => new Date(Date.now() - minutes * 60_000).toISOString().replace('Z', '456Z');
const site = { id: SITE, name: 'Gudang Bekasi' };
const group = (type, severity, minutes, extra = {}) => ({
  key: type.startsWith('device.') ? `${type}:${SITE}` : type, type, severity, count: 1, latest_at: ago(minutes), unread: true, ...extra,
});
const one = { site, subject: { device_id: DEVICE, name: 'HP-GDG-07', retired: false } };

const GROUPS = [
  group('device.offline', 'warning', 3, { site, count: 40, subject: null }),
  group('backup.failed', 'critical', 12),
  group('device.battery_low', 'warning', 25, one),
  group('operator.unknown', 'warning', 40, { ...one, unread: false }),
  group('device.geofence', 'warning', 60 * 25, one),
  group('license.package_expiring', 'warning', 60 * 27),
  group('enrollment_rejection', 'info', 60 * 30, { unread: false }),
  group('remote_task_execution', 'warning', 60 * 50, { expires_at: '2099-01-01T00:00:00Z' }),
  group('something.new', 'info', 60 * 75, { unread: false }),
];
const RESOLVED = [group('device.storage_low', 'warning', 60 * 48, { site, unread: false, subject: { device_id: DEVICE, name: 'HP-GDG-09', retired: true } })];

const state = { groups: GROUPS, fail: false, posts: [], alertQueries: [] };
const OWNER = { id: 'a1', tenant_id: 't1', role: 'owner', email: 'owner@sinarlogam.example', display_name: 'Owner', instance_admin: true };
const reset = () => { state.admin = OWNER; state.groups = GROUPS.map((g) => ({ ...g })); state.fail = false; state.hang = false; state.expired = false; state.posts = []; };

async function stub(route) {
  const req = route.request();
  const url = new URL(req.url());
  const p = url.pathname;
  if (p === '/v1/auth/me') return route.fulfill({ json: { admin: state.admin, expires_at: '2099-01-01T00:00:00Z' } });
  if (p === '/v1/notifications') {
    if (state.hang) { state.hang = false; return; } // never answered: only an abort ends it
    if (state.fail) return route.fulfill({ status: 500, json: { status: 'error' } });
    const groups = url.searchParams.get('scope') === 'resolved' ? RESOLVED : state.groups;
    return route.fulfill({ json: { generated_at: ago(0), unread: groups.filter((g) => g.unread).length, truncated: false, groups } });
  }
  if (p === '/v1/notifications/read') {
    const body = req.postDataJSON();
    state.posts.push(body);
    if (state.expired) return route.fulfill({ status: 403, json: { status: 'forbidden', reason: 'license expired' } });
    for (const g of state.groups) if (body.all_up_to || body.groups.some((x) => x.key === g.key)) g.unread = false;
    return route.fulfill({ status: 204 });
  }
  if (p === '/v1/tenant') return route.fulfill({ json: { id: 't1', name: 'PT Sinar Logam' } });
  if (p === '/v1/sites') return route.fulfill({ json: { sites: [{ ...site, time_zone: 'Asia/Jakarta' }], next_page_token: '' } });
  if (p === '/v1/alerts') {
    state.alertQueries.push(url.search);
    const alert = (n, type) => ({ id: 'al' + n, device_id: DEVICE, device_name: 'HP-GDG-0' + n, site_id: SITE, site_name: site.name, type, severity: 'warning', status: 'open', summary: '', raised_at: ago(n * 3) });
    if (url.searchParams.get('page_token') === 'p2') return route.fulfill({ json: { alerts: [alert(4, 'device.offline')], next_page_token: '' } });
    return route.fulfill({ json: { alerts: [alert(1, 'device.offline'), alert(2, 'device.offline'), alert(3, 'device.battery_low')], next_page_token: 'p2' } });
  }
  if (p === `/v1/devices/${DEVICE}`) {
    return route.fulfill({ json: { id: DEVICE, tenant_id: 't1', site_id: SITE, group_id: 'g1', name: 'HP-GDG-07', platform: 'android', connection_state: 'online', compliance_state: 'compliant', attention_reasons: [], battery_percent: 9, holder_present: false, serial_number: 'SN-0007' } });
  }
  if (p === '/v1/operators') return route.fulfill({ json: { operators: [], next_page_token: '' } });
  // A calm Beranda behind the panel, so the screenshots show a working dashboard.
  if (p === '/v1/license') return route.fulfill({ json: { configured: true, state: 'valid', seats: 100, devices_used: 42, managed: true } });
  if (p === '/v1/devices') return route.fulfill({ json: { devices: [], next_page_token: '' } });
  if (p === '/v1/policies') return route.fulfill({ json: { policies: [], next_page_token: '' } });
  if (p === '/v1/groups') return route.fulfill({ json: { groups: [{ id: 'g1', site_id: SITE, name: 'Gudang', device_mode: 'dedicated' }], next_page_token: '' } });
  if (p === '/v1/overview') return route.fulfill({ json: { devices_total: 42, devices_online: 2, devices_offline: 40, alerts_open: 3, sites: [{ id: SITE, total: 42, online: 2, attention: 40 }] } });
  if (p === '/v1/instance/health') return route.fulfill({ json: { database: { ok: true, latency_ms: 1 }, disk: { path: '/', total_bytes: 100, free_bytes: 50, used_bytes: 50 }, certificates: { managed_pki: true }, notifications: { queued: 0, sending: 0, failed: 0, sent_24h: 0 }, devices: { total: 42, online: 2, offline: 40, never_seen: 0 }, agent_versions: [], provisioning: { issues: [] }, checked_at: '2026-01-01T00:00:00Z' } });
  return route.fulfill({ status: 404, json: { status: 'not_found' } });
}

function startStaticServer() {
  return new Promise((resolve) => {
    const srv = http.createServer((req, res) => {
      const rel = decodeURIComponent(new URL(req.url, 'http://127.0.0.1').pathname).replace(/^\/+/, '');
      const file = path.join(distDir, rel || 'index.html');
      if (!file.startsWith(distDir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) return res.writeHead(404).end();
      res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] || 'application/octet-stream' });
      fs.createReadStream(file).pipe(res);
    });
    srv.listen(0, '127.0.0.1', () => resolve({ server: srv, url: `http://127.0.0.1:${srv.address().port}` }));
  });
}

// type -> [button text on the card, hash after the click, highlighted element]
const DESTINATIONS = {
  'device.offline': ['Lihat 40 HP', /#\/alerts\?type=device\.offline&site=/, '[data-spot="alerts"]'],
  'backup.failed': ['Buka Server', /#\/settings\?tab=server&panel=backup/, '[data-spot="instance"]'],
  'device.battery_low': ['Buka HP', new RegExp('#/devices/' + DEVICE), '[data-spot="device"]'],
  'operator.unknown': ['Buka Operator', /#\/operators/, '[data-spot="operators"]'],
  'device.geofence': ['Buka HP', new RegExp('#/devices/' + DEVICE), '[data-spot="location"]'],
  'license.package_expiring': ['Buka Lisensi', /#\/settings\?tab=license/, '[data-spot="license"]'],
  'enrollment_rejection': ['Buka Tambah HP', /#\/enrollment/, '[data-spot="enrollment"]'],
  'remote_task_execution': ['Buka Server', /#\/settings\?tab=server$/, '[data-spot="tasks"]'],
  'something.new': ['Buka Peringatan', /#\/alerts$/, '[data-spot="alerts"]'],
};

(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  if (shots) fs.mkdirSync(shots, { recursive: true });
  const { server, url } = await startStaticServer();
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const shot = async (page, name) => { if (shots) await page.screenshot({ path: path.join(shots, name) }); };
  try {
    for (const [width, height] of [[1280, 860], [390, 844]]) {
      reset();
      const context = await browser.newContext({ viewport: { width, height }, hasTouch: width < 500, deviceScaleFactor: width < 500 ? 2 : 1 });
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      const pageErrors = [];
      page.on('pageerror', (e) => pageErrors.push(String(e)));
      await page.addInitScript(() => { if (location.protocol.startsWith('http') && !localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'id'); });
      await page.route('**/v1/**', stub);
      const goto = async (hash) => {
        await page.goto('about:blank');
        await page.goto(`${url}/?api=${encodeURIComponent(url)}#${hash}`, { waitUntil: 'domcontentloaded' });
      };
      const bell = page.locator('button[aria-haspopup="dialog"]');
      const panel = page.getByRole('dialog', { name: 'Notifikasi' });
      const cards = panel.getByTestId('notif-card');
      const openPanel = async () => { await bell.click(); await cards.first().waitFor(); };
      const noSideScroll = () => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);

      await goto('/overview');
      await page.getByTestId('bell-badge').waitFor();
      assert.equal(await page.getByTestId('bell-badge').innerText(), '6', 'badge counts unread groups');
      assert.doesNotMatch(await page.locator('header').innerText(), /\d{2}:\d{2}:\d{2}/, 'the ticking clock is gone');

      await openPanel();
      await page.waitForTimeout(350);
      assert.equal(await cards.count(), GROUPS.length);
      assert.match(await panel.getByTestId('notif-subtitle').innerText(), /6 belum dibaca/);
      assert.equal(await panel.getByTestId('notif-box-action').locator('span').first().innerText(), '7');
      assert.equal(await panel.getByTestId('notif-box-device').locator('span').first().innerText(), '5');
      assert.equal(await panel.getByTestId('notif-box-ops').locator('span').first().innerText(), '3');
      for (const [name, n] of [['Semua', 9], ['Perlu tindakan', 7], ['HP', 5], ['Lisensi', 1], ['Server', 2]]) {
        await panel.getByRole('tab', { name: new RegExp(`^${name}\\s*${n}$`) }).waitFor();
      }
      const text = await panel.innerText();
      assert.match(text, /40 HP tidak tersambung/);
      assert.match(text, /Gudang Bekasi/);
      assert.match(text, /HARI INI/);
      assert.match(text, /KEMARIN/);
      assert.equal(state.posts.length, 0, 'opening the panel marks nothing');
      assert.ok(await noSideScroll(), 'no sideways page scroll');
      const box = await panel.boundingBox();
      assert.ok(box.x >= 0 && box.x + box.width <= width && box.y + box.height <= height, 'panel fits the screen');
      await shot(page, width < 500 ? 'panel-390.png' : 'panel-1280.png');
      if (width > 500) assert.ok(await panel.getByRole('tablist').evaluate((el) => el.scrollWidth <= el.clientWidth), 'all tabs visible on a wide screen');

      if (width < 500) {
        const list = panel.getByRole('tablist');
        assert.ok(await list.evaluate((el) => el.scrollWidth > el.clientWidth), 'tabs can be swiped');
      }

      // Search.
      await panel.getByRole('button', { name: 'Cari notifikasi' }).click();
      await page.keyboard.type('backup');
      assert.equal(await cards.count(), 1);
      await panel.getByRole('button', { name: 'Cari notifikasi' }).click();

      // Every kind: click the card, land, highlight, and only that group is marked read.
      for (const [type, [label, hash, spot]] of Object.entries(DESTINATIONS)) {
        reset();
        await goto('/overview');
        await openPanel();
        const card = cards.and(page.locator(`[data-type="${type}"]`));
        assert.match(await card.innerText(), new RegExp(label), type);
        const g = GROUPS.find((x) => x.type === type);
        await card.click();
        await page.waitForURL(hash);
        await page.locator(`${spot}.spot`).first().waitFor();
        await panel.waitFor({ state: 'detached' });
        assert.deepEqual(state.posts, g.unread ? [{ groups: [{ key: g.key, up_to: g.latest_at }] }] : [], type + ': read receipt keeps the exact time');
        if (type === 'device.offline') {
          assert.match(state.alertQueries.at(-1), new RegExp(`type=device\\.offline&site_id=${SITE}`));
          await page.locator('[data-spot="alerts"]').waitFor();
          const main = await page.locator('main').innerText();
          assert.match(main, /HP-GDG-01/);
          assert.match(main, /Gudang Bekasi/);
          assert.doesNotMatch(main, /HP-GDG-03|[0-9a-f]{8}-[0-9a-f]{4}-/, 'only the linked kind, no UUIDs');
          assert.ok(await noSideScroll(), '/alerts has no sideways scroll');
          if (width > 500) await shot(page, 'tujuan-sesudah-klik.png');
          await page.getByRole('button', { name: 'Muat lebih banyak' }).click();
          await page.getByText('HP-GDG-04').waitFor();
        }
      }

      // An expired license refuses the read receipt: no error, and the destination still opens.
      reset();
      state.expired = true;
      await goto('/overview');
      await openPanel();
      await cards.and(page.locator('[data-type="device.battery_low"]')).click();
      await page.waitForURL(new RegExp('#/devices/' + DEVICE));
      await page.locator('[data-spot="device"].spot').waitFor();
      assert.equal(state.posts.length, 1);
      await openPanel();
      assert.equal(await panel.getByRole('alert').count(), 0, 'no error shown');
      assert.equal(await page.getByText(/403|lisensi sudah berakhir/i).count(), 0, 'no error shown');

      // A viewer gets the card but no way into a page that would show them nothing.
      reset();
      state.admin = { ...OWNER, role: 'viewer', instance_admin: false };
      await goto('/overview');
      await openPanel();
      for (const type of ['backup.failed', 'enrollment_rejection', 'remote_task_execution']) {
        assert.doesNotMatch(await cards.and(page.locator(`[data-type="${type}"]`)).innerText(), /Buka/, type);
      }
      assert.match(await cards.and(page.locator('[data-type="license.package_expiring"]')).innerText(), /Buka Lisensi/);
      await cards.and(page.locator('[data-type="backup.failed"]')).click();
      await panel.locator('[data-type="backup.failed"][data-unread="false"]').waitFor();
      assert.match(page.url(), /#\/overview$/, 'no navigation');
      assert.equal(state.posts.length, 1, 'still marked read');

      // A reload cancels the request still in flight.
      reset();
      await page.goto('about:blank'); // leave first: a late request from the old page must not use up the one-off hang
      state.hang = true;
      const aborted =page.waitForEvent('requestfailed', { predicate: (r) => r.url().includes('/v1/notifications?'), timeout: 5000 });
      await goto('/overview');
      await bell.waitFor();
      await page.waitForTimeout(500);
      await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
      await aborted;
      await page.getByTestId('bell-badge').filter({ hasText: '6' }).waitFor();

      // Mark all covers what is on screen.
      reset();
      await goto('/overview');
      await openPanel();
      await panel.getByRole('button', { name: 'Tandai semua dibaca' }).click();
      await page.getByTestId('bell-badge').waitFor({ state: 'detached' });
      assert.equal(state.posts.length, 1);
      assert.ok(state.posts[0].all_up_to);
      assert.equal(await panel.locator('[data-unread="true"]').count(), 0);

      // Keyboard: Enter opens, arrows move the tabs, Escape returns to the bell.
      await page.keyboard.press('Escape');
      assert.ok(await bell.evaluate((el) => el === document.activeElement), 'Escape gives focus back to the bell');
      await page.keyboard.press('Enter');
      await cards.first().waitFor();
      assert.ok(await panel.evaluate((el) => el === document.activeElement), 'focus moves into the panel');
      await panel.getByRole('tab', { name: /^Semua/ }).focus();
      await page.keyboard.press('ArrowRight');
      await page.keyboard.press('ArrowRight');
      assert.equal(await panel.getByRole('tab', { selected: true }).getAttribute('data-tab'), 'device');
      assert.equal(await cards.count(), 5);
      await page.keyboard.press('Tab');
      assert.ok(await panel.evaluate((el) => el.contains(document.activeElement)));
      assert.notEqual(await page.evaluate(() => getComputedStyle(document.activeElement).outlineStyle), 'none', 'focus is visible');
      await page.keyboard.press('Enter');
      await page.waitForURL(/#\/(alerts|devices)/);

      // Finished list: a released phone is readable but not a link.
      await openPanel();
      await panel.getByRole('button', { name: 'Lihat yang sudah selesai (7 hari)' }).click();
      await panel.getByText('HP ini sudah dilepas').waitFor();
      assert.equal(await panel.getByRole('tab', { name: /Perlu tindakan/ }).count(), 0, 'finished work needs no action');
      assert.equal(await panel.locator('button[data-testid="notif-card"]').count(), 0);
      await panel.getByRole('button', { name: 'Kembali ke notifikasi aktif' }).click();
      await page.mouse.click(5, height - 5);
      await panel.waitFor({ state: 'detached' });

      // A failed first load is "could not be checked", never zero.
      state.fail = true;
      await goto('/overview');
      await page.getByRole('button', { name: 'Notifikasi, belum bisa diperiksa' }).click();
      await panel.getByRole('alert').getByText('Belum bisa diperiksa').waitFor();
      assert.doesNotMatch(await panel.getByTestId('notif-box-action').innerText(), /0/);
      state.fail = false;
      await panel.getByRole('button', { name: 'Coba lagi' }).click();
      await cards.first().waitFor();

      // Empty.
      state.groups = [];
      await goto('/overview');
      await bell.click();
      await panel.getByText('Tidak ada notifikasi', { exact: true }).waitFor();

      // Dark theme and reduced motion.
      reset();
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await page.evaluate(() => localStorage.setItem('cendoryx.prefs', JSON.stringify({ theme: 'dark', motion: 'reduced' })));
      await goto('/overview');
      await openPanel();
      assert.equal(await panel.evaluate((el) => el.style.transform || 'none'), 'none', 'no movement under reduced motion');
      await page.waitForTimeout(300);
      if (width > 500) await shot(page, 'gelap-1280.png');
      await cards.and(page.locator('[data-type="device.battery_low"]')).click();
      await page.locator('[data-spot="device"].spot').waitFor();
      assert.notEqual(await page.locator('[data-spot="device"].spot').evaluate((el) => getComputedStyle(el).outlineStyle), 'none', 'highlight stays visible without animation');

      assert.deepEqual(pageErrors, [], 'no page errors');
      await context.close();
      console.log(`ok ${width}px`);
    }
    // Demo mode: sample data, labelled, and its links filter the sample alert list.
    const demo = await browser.newPage({ viewport: { width: 1280, height: 860 } });
    demo.setDefaultTimeout(10000);
    await demo.goto(`${url}/#/overview`, { waitUntil: 'domcontentloaded' });
    await demo.locator('button[aria-haspopup="dialog"]').click();
    const sample = demo.getByRole('dialog', { name: 'Notifikasi' });
    assert.match(await sample.getByTestId('notif-subtitle').innerText(), /data contoh/);
    await sample.locator('button[data-type="device.offline"]').first().click();
    await demo.waitForURL(/#\/(alerts\?type=device\.offline|devices\/)/);
    await demo.locator('[data-spot].spot').first().waitFor();
    await demo.close();
    console.log('ok demo');
  } finally {
    await browser.close();
    server.close();
  }
  console.log('e2e-notifications ok');
})().catch((e) => { console.error(e); process.exit(1); });
