#!/usr/bin/env node
// Self-contained Playwright harness (stubbed API) for the 0.4.0 web test findings:
// #41 confirm before uninstalling from a group, #48 alert counts ignore the status tab,
// #30 no sample apps in live mode, #60 forms and menus follow the role, plus the smaller ones.
//
// Usage (from web/, after `pnpm build`):  node dev/e2e-uji-040.cjs
// PORT (default 21700) and DIST (default web/dist) override the served build.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright-core');

const distDir = path.resolve(process.env.DIST || path.join(__dirname, '..', 'dist'));
const PORT = Number(process.env.PORT || 21700);
const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml', '.woff2': 'font/woff2' };

const GROUP = '00000000-0000-4000-8000-000000000031';
const DEV_A = '00000000-0000-4000-8000-0000000000a1';
const DEV_W = '00000000-0000-4000-8000-0000000000a2';
const DEV_X = '00000000-0000-4000-8000-0000000000a3';
const NOW = '2026-01-01T00:00:00Z';

const state = { role: 'owner', commands: [], setup: false, restore: null, dir: null, tasks: [], deviceQueries: [], paged: false, agentRelease: false, auditQueries: [] };
// The backup folder of the install kind under test, as the server reports it.
const backupDir = () => state.dir ?? ({ windows: 'C:\\ProgramData\\Cendoryx\\data\\backups', linux: '/var/lib/cendoryx/backups' }[state.restore?.install_kind] ?? '/var/lib/cendoryx/data/backups');

// Every text field empty, every number 1, every flag off: enough for the settings card to render.
const SETTINGS = {
  ...Object.fromEntries(['smtp_addr', 'smtp_from', 'smtp_user', 'alert_email_to', 'alert_telegram_chat_id', 'dashboard_url', 'dashboard_internal_url', 'agent_host', 'agent_extra_hosts', 'trusted_proxies', 'agent_apk_ca_pem', 'backup_time', 'backup_dir', 'updates_window_time', 'updates_channel', 'agent_update_channel', 'central_maintenance_window_start', 'central_maintenance_window_end', 'central_maintenance_window_timezone'].map((k) => [k, ''])),
  ...Object.fromEntries(['session_hours', 'login_max_attempts', 'login_lock_seconds', 'login_lock_max_seconds', 'login_ip_burst', 'login_ip_per_minute', 'custody_retention_days', 'enroll_per_token_per_minute', 'enroll_global_per_minute', 'backup_retention_count', 'agent_update_rollout_percent'].map((k) => [k, 1])),
  secrets_writable: true,
};

const device = (id, platform) => ({
  id, tenant_id: 't1', site_id: 's1', group_id: GROUP, name: platform === 'windows' ? 'PC Gudang' : 'HP Gudang', platform,
  connection_state: 'online', compliance_state: 'compliant', attention_reasons: [], last_seen_at: NOW,
});
const release = { id: '00000000-0000-4000-8000-0000000000b1', package: 'id.gudang.scan', version_name: '2.0', version_code: 2, sha256: 'a'.repeat(64), size_bytes: 1000000, channel: 'stable', created_at: NOW };
const alert = (n, status) => ({ id: `al${n}`, type: 'device.offline', severity: 'warning', status, summary: '', raised_at: NOW });
const ALERTS = [alert(1, 'open'), alert(2, 'open'), alert(3, 'acknowledged')];
const policy = { id: 'p1', group_id: GROUP, name: 'Aturan Gudang', revision: 1, has_draft: false, created_at: NOW, updated_at: NOW };

const event = (n, action, extra = {}) => ({ id: `00000000-0000-4000-8000-00000000e00${n}`, actor_type: 'admin', actor_identifier: 'budi@example.test', actor_name: 'Budi', action, details: {}, targets: [], occurred_at: NOW, ...extra });
const GONE = '1a2b3c4d-0000-4000-8000-000000000099';
const AUDIT = [
  event(1, 'device.command.dispatch', { details: { command_type: 'ring' }, targets: [{ type: 'device', id: DEV_A, name: 'TC52-003' }] }),
  event(2, 'device.move_group', { details: { from_group_id: GONE, to_group_id: GROUP, device_id: DEV_A },
    targets: [{ type: 'device', id: DEV_A, name: 'TC52-003' }, { type: 'group', id: GONE }, { type: 'group', id: GROUP, name: 'Gudang Scanner' }] }),
  event(3, 'group.delete', { actor_name: undefined, actor_identifier: 'lama@example.test', details: { group_id: GONE, name: 'Gudang Lama' }, targets: [{ type: 'group', id: GONE }] }),
  event(4, 'future.thing'),
];

const forbiddenEdition = { status: 'forbidden', reason: 'the essential edition does not include this feature' };

async function stub(route) {
  const req = route.request();
  const url = new URL(req.url());
  const p = url.pathname;
  const m = req.method();
  const json = (body, status = 200) => route.fulfill({ status, json: body });
  if (p === '/v1/auth/me') {
    if (state.setup) return json({ status: 'setup_required' }, 503);
    return json({ admin: { id: 'a1', tenant_id: 't1', role: state.role, email: 'u@example.test', display_name: 'Uji', instance_admin: state.role === 'owner' }, expires_at: '2099-01-01T00:00:00Z' });
  }
  if (p === '/v1/setup/verify') {
    if (req.postDataJSON().code === 'GOOD') return json({ status: 'valid', suggested_agent_host: '' });
    return json({ status: 'forbidden', reason: 'the setup code is not valid; use the code from the server log or setup-code.txt' }, 403);
  }
  if (p === '/v1/instance/settings') return json(SETTINGS);
  if (p === '/v1/instance/backups') {
    return json({
      runs: [{ id: 'b1', trigger: 'manual', status: 'succeeded', started_at: NOW, file_name: 'cendoryx-manual-1.tar.gz', destination: backupDir(), size_bytes: 1000 }],
      running: false, default_dir: backupDir(), restore: state.restore,
    });
  }
  if (p === '/v1/license') return json({ configured: true, state: 'valid', writes_blocked: false, devices_used: 1, seats: 5, edition: 'professional', term: 'annual' });
  if (p === '/v1/overview') return json({ devices_total: 0, devices_online: 0, devices_offline: 0, alerts_open: 0, alerts_acknowledged: 0, shifts_active: 0, app_releases: 0 });
  if (p === '/v1/instance/central-tasks') return json({ tasks: state.tasks });
  if (p === '/v1/instance/updates') return json({ current_version: '0.4.0', updater: { configured: false, reachable: false, busy: false, mode: 'docker' }, releases: [], history: [] });
  if (p === '/v1/certificates') return json({ live_credentials: 3, expiring_soon: 1, expiring_soon_days: 7 });
  if (p === '/v1/groups') {
    if (m === 'POST') return json({ status: 'conflict', reason: 'a group with this name already exists' }, 409);
    return json({ groups: [{ id: GROUP, site_id: 's1', name: 'Gudang Scanner', device_mode: 'dedicated' }], next_page_token: '' });
  }
  if (p === '/v1/sites') return json({ sites: [{ id: 's1', name: 'Pusat', time_zone: 'Asia/Jakarta' }], next_page_token: '' });
  if (p === '/v1/devices') {
    const q = url.searchParams.get('q');
    state.deviceQueries.push(q);
    const all = [device(DEV_A, 'android'), device(DEV_X, 'android'), device(DEV_W, 'windows')];
    return json({ devices: q ? all.filter((d) => d.id.endsWith(q)) : all, next_page_token: state.paged ? '100' : '' });
  }
  if (p === `/v1/devices/${DEV_A}`) return json({ ...device(DEV_A, 'android'), retire_on_wipe: !!state.history?.some((c) => c.status === 'succeeded') });
  if (p === `/v1/devices/${DEV_W}`) return json(device(DEV_W, 'windows'));
  if (p === `/v1/devices/${DEV_X}`) return json(device(DEV_X, ''));
  if (/\/v1\/devices\/[^/]+\/commands$/.test(p)) {
    if (m === 'POST') {
      state.commands.push(req.postDataJSON());
      return json({ id: 'c1', type: 'uninstall_app', status: 'queued', payload: {}, created_at: NOW }, 201);
    }
    if (state.history) return json({ commands: state.history, next_page_token: '' });
    return json({ commands: [{ id: 'c0', type: 'lock', status: 'queued', payload: {}, created_at: NOW, created_by: 'owner' }], next_page_token: '' });
  }
  if (p === '/v1/apps') return json({ releases: state.agentRelease ? [release, { ...release, id: '00000000-0000-4000-8000-0000000000b2', package: 'id.cendoryx.agent' }] : [release] });
  if (p === `/v1/devices/${DEV_A}/apps`) {
    return json({ count: 2, apps: [{ package: 'id.cendoryx.agent', system: false }, { package: 'id.gudang.scan', label: 'Scan Gudang', system: false }] });
  }
  if (p === `/v1/devices/${DEV_X}/apps`) return json({ count: 0, apps: [] });
  if (p === '/v1/alerts') {
    const status = url.searchParams.get('status');
    return json({ alerts: status ? ALERTS.filter((a) => a.status === status) : ALERTS, next_page_token: '' });
  }
  if (p === '/v1/policies') return json({ policies: [policy], next_page_token: '' });
  if (p === '/v1/policies/p1') return json({ ...policy, versions: [] });
  if (p === '/v1/operators') {
    if (m === 'POST') return json(forbiddenEdition, 403);
    return json({ operators: [{ id: 'o1', site_id: 's1', employee_id: 'EMP001', name: 'Budi', active: true }], next_page_token: '' });
  }
  if (p === '/v1/operators/o1') return json({ status: 'conflict', reason: 'the operator has custody history and cannot be deleted' }, 409);
  if (p === '/v1/audit-events') {
    state.auditQueries.push(Object.fromEntries(url.searchParams));
    return json({ events: url.searchParams.get('actor') === 'nobody@example.test' ? [] : AUDIT, next_page_token: '' });
  }
  if (p === '/v1/admins') return json({ admins: [{ id: 'a1', email: 'u@example.test', display_name: 'Uji', role: 'owner' }, { id: 'a9', email: 'sari@example.test', display_name: 'Sari', role: 'admin' }] });
  return json({ status: 'not_found' }, 404);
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
    srv.listen(PORT, '127.0.0.1', () => resolve({ server: srv, url: `http://127.0.0.1:${PORT}` }));
  });
}

(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  const { server, url } = await startStaticServer();
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const failures = [];
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    const page = await context.newPage();
    page.setDefaultTimeout(5000);
    await page.addInitScript(() => {
      if (location.protocol.startsWith('http')) localStorage.setItem('cendoryx.lang', 'en');
    });
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));
    await page.route('**/v1/**', stub);

    const goto = async (hash, role = 'owner') => {
      state.role = role;
      await page.goto('about:blank');
      await page.goto(`${url}/?api=${encodeURIComponent(url)}#${hash}`, { waitUntil: 'networkidle' });
    };
    const visible = (text) => page.getByText(text).first().isVisible();
    const check = async (name, fn) => {
      state.commands = [];
      state.setup = false;
      try {
        await fn();
        console.log('ok   ' + name);
      } catch (e) {
        failures.push(name);
        console.log('FAIL ' + name + ' — ' + e.message.split('\n')[0]);
      }
    };

    await check('#41 uninstall to a group asks first, naming app, group and device count', async () => {
      await goto('/apps');
      await page.getByRole('radio', { name: 'Device group' }).check();
      await page.getByRole('combobox', { name: 'Device group' }).selectOption(GROUP);
      await page.getByRole('button', { name: 'Uninstall app' }).click();
      const dialog = page.getByRole('dialog');
      await dialog.waitFor();
      const text = await dialog.innerText();
      for (const part of ['id.gudang.scan', 'Gudang Scanner', 'Devices affected: 2', 'Windows PCs skipped: 1']) assert.ok(text.includes(part), `dialog lacks "${part}": ${text}`);
      assert.equal(state.commands.length, 0, 'sent before confirmation');
      await page.getByTestId('confirm-dialog-cancel').click();
      await dialog.waitFor({ state: 'detached' });
      assert.equal(state.commands.length, 0, 'sent after cancel');
      await page.getByRole('button', { name: 'Uninstall app' }).click();
      await page.getByTestId('confirm-dialog-proceed').click();
      await page.getByText('Queued for 2 of 2').waitFor();
      await dialog.waitFor({ state: 'detached' });
      await page.getByText('Windows PCs skipped: 1').waitFor();
      assert.equal(state.commands.length, 2);
    });

    await check('2-11 5-18 the phone to install on is picked from a searchable list that loads when opened', async () => {
      state.paged = true;
      state.deviceQueries = [];
      try {
        await goto('/apps');
        await page.getByText('id.gudang.scan').first().waitFor();
        await page.waitForTimeout(500);
        assert.equal(state.deviceQueries.length, 1, `${state.deviceQueries.length} device requests on page open`);
        assert.equal(await page.getByPlaceholder('00000000-0000-0000-0000-000000000000').count(), 0);
        await page.getByRole('button', { name: 'Install app' }).click();
        await page.getByRole('alert').filter({ hasText: 'Pick the target phone' }).waitFor();
        const search = page.getByRole('searchbox', { name: 'Search serial number or model' });
        await search.focus();
        const phone = page.getByRole('listbox', { name: 'Target phone' });
        await phone.locator('option').first().waitFor({ state: 'attached' });
        const offered = await phone.locator('option').allInnerTexts();
        assert.equal(offered.length, 2, offered.join('|'));
        assert.ok(!offered.some((o) => o.startsWith('PC Gudang')), 'a PC is offered for an APK');
        await page.getByText('More phones match').waitFor();
        await search.fill('a3');
        await page.waitForFunction(() => document.querySelectorAll('select[size] option').length === 1);
        assert.equal(state.deviceQueries.at(-1), 'a3', 'the server was not asked to search');
        await phone.selectOption(DEV_X);
        await search.fill('a1');
        await phone.locator(`option[value="${DEV_A}"]`).waitFor({ state: 'attached' });
        assert.equal(await phone.inputValue(), DEV_X, 'the pick was lost by searching again');
        await phone.selectOption(DEV_A);
        const sent = page.waitForRequest((r) => r.method() === 'POST' && r.url().includes(`/v1/devices/${DEV_A}/commands`));
        await page.getByRole('button', { name: 'Install app' }).click();
        await sent;
        assert.equal(state.commands.length, 1);
      } finally {
        state.paged = false;
      }
    });

    await check('agent adoption says when it only counted the first 100 phones', async () => {
      state.paged = state.agentRelease = true;
      try {
        await goto('/apps');
        const row = page.getByRole('row').filter({ hasText: 'id.cendoryx.agent' });
        await row.waitFor();
        assert.match(await row.innerText(), /0 \/ 3 agents, first 3 phones only/);
      } finally {
        state.paged = state.agentRelease = false;
      }
    });

    await check('2-12 clear app data: app picked from the phone, then confirmed', async () => {
      await goto(`/devices/${DEV_A}`);
      await page.getByRole('button', { name: 'Clear app data' }).click();
      const app = page.getByRole('combobox', { name: 'Application' });
      await app.locator('option', { hasText: 'Scan Gudang' }).waitFor({ state: 'attached' });
      assert.equal(await app.locator('option', { hasText: 'id.cendoryx.agent' }).count(), 0, 'agent offered');
      await app.selectOption('id.gudang.scan');
      await page.getByRole('button', { name: 'Queue command' }).click();
      const dialog = page.getByRole('dialog');
      await dialog.waitFor();
      assert.match(await dialog.innerText(), /Scan Gudang/);
      await page.getByTestId('confirm-dialog-cancel').click();
      await dialog.waitFor({ state: 'detached' });
      assert.equal(state.commands.length, 0, 'sent after cancel');
      await page.getByRole('button', { name: 'Queue command' }).click();
      const sent = page.waitForRequest((r) => r.method() === 'POST' && r.url().includes('/commands'));
      await page.getByTestId('confirm-dialog-proceed').click();
      await sent;
      assert.deepEqual(state.commands.map((c) => [c.type, c.package]), [['clear_app_data', 'id.gudang.scan']]);
      await goto(`/devices/${DEV_X}`);
      await page.getByRole('button', { name: 'Clear app data' }).click();
      await page.getByText('has not reported its apps yet').waitFor();
    });

    for (const [name, over, label, sentence] of [
      ['received', { status: 'succeeded' }, 'Received by the phone', 'if the phone does not contact the server again within 45 minutes, it is released'],
      ['not confirmed', { status: 'failed', failure_reason: 'not confirmed: boom' }, 'Not confirmed', 'not certain'],
      ['survived', { status: 'failed', failure_reason: 'the handset contacted the server again: the factory reset did not happen' }, 'Failed', 'still on'],
    ]) {
      await check(`K2 wipe ${name}: the history says only what is known`, async () => {
        state.history = [{ id: 'w1', type: 'wipe', payload: { retire_on_wipe: true }, created_at: NOW, created_by: 'owner', ...over }];
        try {
          await goto(`/devices/${DEV_A}`);
          const row = page.getByRole('row').filter({ hasText: 'Factory reset & wipe' });
          await row.getByText(label, { exact: true }).waitFor();
          assert.match(await row.innerText(), new RegExp(sentence, 'i'));
          assert.doesNotMatch(await row.innerText(), /Succeeded|erased/i);
          if (name === 'received') assert.match(await page.getByTestId('retire-on-wipe-banner').innerText(), new RegExp(sentence, 'i'));
        } finally {
          state.history = null;
        }
      });
    }

    await check('3-19 the activity history reads as sentences, the code stays in the details', async () => {
      await goto('/audit');
      const rows = page.getByTestId('audit-row');
      await rows.first().waitFor();
      const text = await rows.allInnerTexts();
      assert.match(text[0], /Budi sent the Ring \(find device\) command to phone TC52-003/);
      assert.match(text[1], /Budi moved phone TC52-003 from group 1a2b3c4d \(deleted\) to group Gudang Scanner/);
      assert.match(text[2], /lama@example\.test \(account deleted\) deleted group Gudang Lama \(deleted, 1a2b3c4d\)/);
      assert.match(text[3], /Budi: future\.thing/);
      assert.doesNotMatch(text.slice(0, 3).join(' '), /device\.|group\.delete|command_type/, 'raw code in a sentence');
      await rows.first().getByText('Details', { exact: true }).click();
      assert.match(await rows.first().innerText(), /device\.command\.dispatch[\s\S]*command_type=ring/);
    });

    await check('3-19 the history filters by person, phone and the viewer\'s own days', async () => {
      await goto('/audit');
      await page.getByTestId('audit-row').first().waitFor();
      const asked = () => page.waitForResponse((r) => r.url().includes('/v1/audit-events'));
      let request = asked();
      await page.getByRole('combobox', { name: 'Person' }).selectOption('sari@example.test');
      await request;
      assert.equal(state.auditQueries.at(-1).actor, 'sari@example.test');
      await page.getByRole('searchbox', { name: 'Search serial number or model' }).focus();
      const phone = page.getByRole('listbox', { name: 'Phone' });
      await phone.locator(`option[value="${DEV_A}"]`).waitFor({ state: 'attached' });
      request = asked();
      await phone.selectOption(DEV_A);
      await request;
      assert.equal(state.auditQueries.at(-1).target, DEV_A);
      await page.getByLabel('From').fill('2026-12-01');
      await page.getByLabel('To').fill('2026-12-02');
      await page.waitForTimeout(500);
      const [from, to] = await page.evaluate(() => [new Date('2026-12-01T00:00:00').toISOString(), new Date('2026-12-03T00:00:00').toISOString()]);
      assert.equal(state.auditQueries.at(-1).from, from);
      assert.equal(state.auditQueries.at(-1).to, to);
      request = asked();
      await page.getByRole('button', { name: 'Clear filters' }).click();
      await request;
      assert.deepEqual(Object.keys(state.auditQueries.at(-1)), ['page_size']);
    });

    await check('#48 alert counts do not follow the status tab', async () => {
      await goto('/alerts');
      const counts = () => page.locator('div.grid.gap-3.p-5 span.tnum').allInnerTexts();
      await page.getByText('2 open alerts').waitFor();
      const filtered = page.waitForResponse(/status=acknowledged/);
      await page.getByRole('button', { name: 'Acknowledged', exact: true }).click();
      await filtered;
      await page.waitForTimeout(500);
      await page.getByText(/open alerts/).waitFor();
      assert.deepEqual(await counts(), ['2', '1', '0']);
      assert.ok(await visible('2 open alerts'));
      assert.equal(await page.getByRole('button', { name: 'Acknowledge', exact: true }).count(), 0, 'list is not filtered');
    });

    await check('#30 live kiosk builder offers no sample apps', async () => {
      await goto(`/groups/${GROUP}?tab=kiosk`);
      await page.getByText('Camera', { exact: true }).first().waitFor();
      for (const name of ['WMS Scanner', 'Stock Lookup', 'MES Operator']) {
        assert.equal(await page.getByRole('button', { name }).count(), 0, `sample app "${name}" offered`);
      }
    });

    for (const role of ['viewer', 'operator_manager']) {
      await check(`#60 ${role}: no command form, no menus the role cannot open`, async () => {
        await goto(`/devices/${DEV_A}`, role);
        await page.getByText('Server commands', { exact: false }).or(page.getByText('Commands', { exact: true })).first().waitFor();
        assert.equal(await page.getByRole('button', { name: 'Queue command' }).count(), 0, 'command form shown');
        assert.equal(await page.getByRole('button', { name: 'Cancel', exact: true }).count(), 0, 'cancel shown');
        await goto('/reports', role);
        assert.equal(await page.getByRole('tab', { name: 'Activity history' }).or(page.getByRole('link', { name: 'Activity history' })).count(), 0, 'audit tab shown');
        await page.keyboard.press('Control+k');
        const palette = page.getByRole('dialog');
        await palette.waitFor();
        assert.equal(await palette.getByText('Add phone', { exact: true }).count(), 0, 'Add phone in search');
        assert.equal(await palette.getByText('Activity history', { exact: true }).count(), 0, 'audit in search');
      });
    }

    await check('#60 viewer: no acknowledge button, no uninstall button', async () => {
      await goto('/alerts', 'viewer');
      await page.getByText('2 open alerts').waitFor();
      assert.equal(await page.getByRole('button', { name: 'Acknowledge', exact: true }).count(), 0);
      await goto('/apps', 'viewer');
      await page.getByText('id.gudang.scan').first().waitFor();
      assert.equal(await page.getByRole('button', { name: 'Uninstall app' }).count(), 0);
    });

    await check('#60 helpdesk keeps the command form', async () => {
      await goto(`/devices/${DEV_A}`, 'helpdesk');
      await page.getByRole('button', { name: 'Queue command' }).waitFor();
    });

    await check('#90 Zebra recovery only for Android', async () => {
      await goto(`/devices/${DEV_A}`);
      await page.getByRole('button', { name: /Zebra/ }).waitFor();
      await goto(`/devices/${DEV_W}`);
      await page.getByRole('button', { name: 'Queue command' }).waitFor();
      await page.getByText('PC Gudang').first().waitFor();
      assert.equal(await page.getByRole('button', { name: /Zebra/ }).count(), 0);
      assert.equal(await page.getByRole('button', { name: 'Clear app data' }).count(), 0, 'app command offered for a PC');
      await goto(`/devices/${DEV_X}`);
      await page.getByRole('button', { name: 'Queue command' }).waitFor();
      assert.equal(await page.getByRole('button', { name: /Zebra/ }).count(), 0, 'Zebra offered with no platform');
    });

    await check('roles that cannot enroll get no way into "Add phone"', async () => {
      const links = page.locator('a[href*="/enrollment"]');
      await goto('/overview', 'owner');
      await page.getByTestId('live-onboarding-checklist').waitFor();
      assert.ok(await links.count() > 0, 'the owner lost the link');
      for (const role of ['viewer', 'helpdesk', 'operator_manager']) {
        await goto('/overview', role);
        await page.getByTestId('live-onboarding-checklist').waitFor();
        assert.equal(await links.count(), 0, `${role}: link on the overview`);
        assert.equal(await page.getByText('Enroll your first device').count(), 0, `${role}: step listed`);
        await goto('/enrollment', role);
        await page.getByTestId('enroll-no-access').waitFor();
        assert.doesNotMatch(await page.locator('main').innerText(), /QR|Windows/i, `${role}: wizard shown`);
      }
    });

    await check('certificates: only the ones that did not renew are counted', async () => {
      await goto('/devices');
      await page.getByText('1 certificate(s) did not renew and end within 7 days').waitFor();
    });

    for (const [kind, included, expected] of [
      ['docker', false, ['NOT enough', 'Back up now', 'Maps are not', 'cp \'api:/var/lib/cendoryx/data/backups/cendoryx-manual-1.tar.gz\' .', 'bash restore.sh \'cendoryx-manual-1.tar.gz\'']],
      ['linux', true, ['master key are included', 'Maps are not', 'sudo bash install.sh restore \'/var/lib/cendoryx/backups/cendoryx-manual-1.tar.gz\'']],
      ['windows', true, ['-File "C:\\Program Files\\Cendoryx\\setup.ps1" -Mode restore -Backup \'C:\\ProgramData\\Cendoryx\\data\\backups\\cendoryx-manual-1.tar.gz\'']],
    ]) {
      await check(`restore guide on ${kind}`, async () => {
        state.restore = { install_kind: kind, bootstrap_included: included, maps_included: false };
        await goto('/settings?tab=server');
        await page.getByRole('radio', { name: 'Backups' }).click();
        await page.getByText(expected[0], { exact: false }).first().waitFor();
        const text = await page.locator('main').innerText();
        for (const part of expected) assert.ok(text.includes(part), `missing "${part}"`);
        if (kind !== 'docker') assert.doesNotMatch(text, /restore\.sh |NOT enough/);
        if (kind === 'windows') assert.doesNotMatch(text, /install\.sh/);
      });
    }

    // A folder name with every character a shell would act on, plus a double space.
    const posix = `/srv/it's  "a" $HOME \`id\``;
    const posixQuoted = `/srv/it'\\''s  "a" $HOME \`id\``;
    for (const [kind, dir, expected] of [
      ['docker', posix, `cp 'api:${posixQuoted}/cendoryx-manual-1.tar.gz' .`],
      ['linux', posix, `sudo bash install.sh restore '${posixQuoted}/cendoryx-manual-1.tar.gz'`],
      ['windows', `D:\\it's  \u2019b $env:TEMP \`n`, `-Backup 'D:\\it''s  \u2019\u2019b $env:TEMP \`n\\cendoryx-manual-1.tar.gz' -Passphrase`],
    ]) {
      await check(`restore guide quotes a hard folder on ${kind}`, async () => {
        state.restore = { install_kind: kind, bootstrap_included: true, maps_included: true };
        state.dir = dir;
        await goto('/devices');
        await goto('/settings?tab=server');
        await page.getByRole('radio', { name: 'Backups' }).click();
        await page.getByText('cendoryx-manual-1.tar.gz', { exact: false }).first().waitFor();
        const text = await page.locator('main').innerText();
        assert.ok(text.includes(expected), `missing "${expected}" in\n${text}`);
      });
    }
    state.dir = null;

    await check('Docker updates are explained, not reported as a failure', async () => {
      await goto('/settings?tab=server');
      await page.getByRole('radio', { name: 'Updates' }).click();
      // Contract 0.6.0 (5.5): Docker only informs; updates are installed by the service provider.
      await page.getByText('Updates to this server are installed by your service provider').waitFor();
      const text = await page.locator('main').innerText();
      assert.doesNotMatch(text, /unconfigured|unreachable|failed/i);
      assert.equal(await page.getByRole('button', { name: /Upload|Update|Check|Rollback/ }).count(), 0);
    });

    await check('#94 an edition refusal talks about the edition, not permission', async () => {
      await goto('/operators');
      await page.getByPlaceholder('Employee ID', { exact: true }).fill('EMP002');
      await page.getByPlaceholder('Name', { exact: true }).fill('Sari');
      await page.getByRole('combobox', { name: 'Site' }).selectOption('s1');
      await page.getByRole('button', { name: 'Add operator' }).click();
      const alertText = await page.getByRole('alert').first().innerText();
      assert.match(alertText, /edition/i);
      assert.doesNotMatch(alertText, /permission|administrator who/i);
    });

    await check('#44 a refused operator delete stays on screen', async () => {
      await goto('/operators');
      await page.getByRole('button', { name: 'Delete Budi' }).click();
      await page.getByTestId('confirm-dialog-proceed').click();
      await page.getByRole('alert').filter({ hasText: 'cannot be deleted' }).waitFor();
    });

    await check('K11 simulator and style tile are closed in the release build', async () => {
      for (const hash of ['/agent', '/design']) {
        await goto(hash);
        await page.waitForURL(/#\/overview/);
      }
    });

    await check('K12 dialog close button is translated', async () => {
      await page.addInitScript(() => { if (location.protocol.startsWith('http')) localStorage.setItem('cendoryx.lang', 'id'); });
      await goto('/operators');
      await page.getByRole('button', { name: /Budi/ }).last().click();
      await page.getByRole('dialog').waitFor();
      assert.equal(await page.getByRole('button', { name: 'Close', exact: true }).count(), 0);
    });

    await check('K1 K2 setup wizard: wrong code and unknown time zone', async () => {
      state.setup = true;
      await page.addInitScript(() => { if (location.protocol.startsWith('http')) localStorage.setItem('cendoryx.lang', 'en'); });
      await page.goto('about:blank');
      await page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'networkidle' });
      await page.getByRole('textbox').first().fill('WRONG');
      await page.getByRole('button', { name: 'Next' }).click();
      const alertText = await page.getByRole('alert').innerText();
      assert.doesNotMatch(alertText, /administrator/i);
      await page.getByRole('textbox').first().fill('GOOD');
      await page.getByRole('button', { name: 'Next' }).click();
      await page.getByRole('textbox', { name: 'Organization name' }).fill('PT Contoh');
      await page.getByRole('textbox', { name: 'First site' }).fill('Pusat');
      await page.getByRole('combobox', { name: 'Site time zone' }).fill('Asia/Salah');
      await page.getByRole('textbox', { name: 'First device group' }).fill('Gudang');
      await page.getByRole('button', { name: 'Next' }).click();
      assert.match(await page.getByRole('alert').innerText(), /time zone is not recognised/i);
      assert.equal(await page.getByRole('textbox', { name: 'Your name' }).count(), 0, 'left the organization step');
      await page.getByRole('combobox', { name: 'Site time zone' }).fill('asia/jakarta');
      await page.getByRole('button', { name: 'Next' }).click();
      await page.getByRole('textbox', { name: 'Your name' }).waitFor();
    });

    const task = (id, action_type, error_message) => ({ id, installation_id: 'i1', action_type, params: {}, status: 'failed', proposed_at: NOW, expires_at: NOW, error_message });
    for (const [lang, tabName, backupWords, causes] of [
      ['en', 'Backups', ['Manual', 'Succeeded'], ['could not be downloaded or was refused', 'Another backup was still running', 'Contact your provider and mention']],
      ['id', 'Backup', ['Manual', 'Berhasil'], ['tidak bisa diunduh atau ditolak', 'Backup lain masih berjalan', 'sebutkan kapan terjadinya']],
    ]) {
      await check(`backup history and failed central tasks read plainly (${lang})`, async () => {
        await page.addInitScript((l) => { if (location.protocol.startsWith('http')) localStorage.setItem('cendoryx.lang', l); }, lang);
        state.restore = null;
        state.tasks = [
          task('t1', 'upgrade_official', 'apply official upgrade: bundle download refused: 403 RAW-ONE'),
          task('t2', 'backup_local', 'local backup: a backup is already running'),
          task('t3', 'refresh_status', 'something new RAW-TWO'),
          task('t4', 'sync_license'),
        ];
        await goto('/settings?tab=server');
        const panel = page.getByTestId('central-tasks-panel');
        for (const cause of causes) await panel.getByText(cause, { exact: false }).waitFor();
        assert.doesNotMatch(await panel.innerText(), /RAW-|apply official|local backup:/);
        assert.equal(await panel.getByRole('row').filter({ hasText: /Sync license|Sinkronkan lisensi/ }).locator('td').last().innerText(), '', 'a cause was invented');
        await page.getByRole('radio', { name: tabName, exact: true }).click();
        const row = page.getByRole('row').filter({ hasText: 'cendoryx-manual-1.tar.gz' });
        await row.waitFor();
        const cells = await row.locator('td').allInnerTexts();
        assert.deepEqual(cells.slice(1, 3).map((c) => c.trim()), backupWords);
      });
    }

    assert.deepEqual(pageErrors, [], 'page errors');
  } finally {
    await browser.close();
    server.close();
  }
  if (failures.length) {
    console.log(`${failures.length} failed`);
    process.exit(1);
  }
})().catch((e) => { console.error(e); process.exit(1); });
