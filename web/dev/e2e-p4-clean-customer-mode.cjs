#!/usr/bin/env node
// Self-contained Playwright E2E harness for P4 (Clean Customer Mode) + P3 carryover items:
//   1. Clean Customer Mode (mode === 'api'): no Sample/Live toggles, no mock banners/buttons/tables,
//      no internal nav items (/agent, /design, /partner, /releases) in sidebar or Command Palette,
//      and zero sample company strings (PT Sinar Logam, Rizky Yohanes, Seats).
//   2. Unified Apps + /releases redirect to /apps.
//   3. Groups page (/groups): list with device counts, create, rename, mode change, delete via ConfirmDialog.
//   4. Live 4-step onboarding checklist on Overview (no "bootstrap CLI"), reactive to API state + dismissable.
//   5. Modal keyboard accessibility: initial focus inside dialog, Tab/Shift+Tab focus trap, focus restored on close.
//   6. Localized fallback without raw details for unknown alerts, command failure_reason, email_error, and update errors.
//
// Usage (from web/, after `pnpm build`):
//   node dev/e2e-p4-clean-customer-mode.cjs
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

(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  const { server, url: dashboard } = await startStaticServer(distDir);
  const browser = await chromium.launch({ channel: 'chrome', headless: true });

  const siteId = '00000000-0000-0000-0000-000000000021';
  const groupA = '00000000-0000-0000-0000-000000000031';
  const devId = '00000000-0000-0000-0000-000000000701';
  const polId = '00000000-0000-0000-0000-000000000041';

  const state = {
    sites: [{ id: siteId, name: 'Pabrik Bekasi', time_zone: 'Asia/Jakarta' }],
    groups: [{ id: groupA, site_id: siteId, name: 'Scanner Gudang', device_mode: 'dedicated' }],
    policies: [{ id: polId, group_id: groupA, name: 'Kebijakan Gudang', revision: 1, published_version: null, has_draft: true, created_at: '2026-12-01T00:00:00Z' }],
    devicesTotal: 0,
    devicesOnline: 0,
    seq: 100,
    alerts: [
      {
        id: '00000000-0000-0000-0000-000000000801',
        device_id: devId,
        type: 'internal.unknown_panic',
        severity: 'critical',
        status: 'open',
        summary: 'RAW_SECRET_DB_STACK_TRACE_SQLSTATE_42P01',
        raised_at: '2026-12-04T09:00:00Z',
      },
      // A known type with wording this build cannot translate, and an unknown type with no message.
      { id: '00000000-0000-0000-0000-000000000802', device_id: devId, type: 'device.battery_low', severity: 'warning', status: 'open', summary: 'RAW_KNOWN_TYPE_INTERNALS', raised_at: '2026-12-04T09:00:00Z' },
      { id: '00000000-0000-0000-0000-000000000803', device_id: devId, type: 'internal.other', severity: 'warning', status: 'open', summary: ' ', raised_at: '2026-12-04T09:00:00Z' },
    ],
  };

  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
    const page = await context.newPage();
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    await page.route('**/v1/**', async (route) => {
      const req = route.request();
      const u = new URL(req.url());
      const p = u.pathname;
      const m = req.method();

      if (p === '/v1/auth/me' && m === 'GET') {
        return route.fulfill({
          json: {
            admin: {
              id: '00000000-0000-0000-0000-0000000000a1',
              tenant_id: '00000000-0000-0000-0000-000000000011',
              role: 'owner',
              email: 'owner@pelanggan.example',
              display_name: 'Budi Santoso',
              instance_admin: true,
            },
            expires_at: '2026-12-05T00:00:00Z',
          },
        });
      }
      // The onboarding checklist now leads with the license (revisi pilot Task 1); a valid
      // license keeps this regression's 4-step expectations about groups/policy/enroll/online.
      if (p === '/v1/license' && m === 'GET') {
        return route.fulfill({ json: { configured: true, state: 'valid', writes_blocked: false, devices_used: 0, seats: 5, edition: 'professional', term: 'annual' } });
      }
      if (p === '/v1/tenant' && m === 'GET') {
        return route.fulfill({ json: { id: '00000000-0000-0000-0000-000000000011', name: 'PT Pelanggan Nyata' } });
      }
      if (p === '/v1/sites' && m === 'GET') {
        return route.fulfill({ json: { sites: state.sites, next_page_token: '' } });
      }
      if (p === '/v1/groups' && m === 'GET') {
        return route.fulfill({ json: { groups: state.groups, next_page_token: '' } });
      }
      if (p === '/v1/groups' && m === 'POST') {
        const body = req.postDataJSON();
        state.seq += 1;
        const g = {
          id: `00000000-0000-4000-8000-${String(state.seq).padStart(12, '0')}`,
          site_id: body.site_id,
          name: body.name,
          device_mode: body.device_mode,
        };
        state.groups.push(g);
        return route.fulfill({ status: 201, json: g });
      }
      if (p.startsWith('/v1/groups/') && m === 'PATCH') {
        const id = p.split('/').pop();
        const body = req.postDataJSON();
        const g = state.groups.find((x) => x.id === id);
        if (!g) return route.fulfill({ status: 404, json: { status: 'not_found', reason: 'not found' } });
        if (body.name !== undefined) g.name = body.name;
        if (body.device_mode !== undefined) g.device_mode = body.device_mode;
        return route.fulfill({ json: g });
      }
      if (p.startsWith('/v1/groups/') && m === 'DELETE') {
        const id = p.split('/').pop();
        state.groups = state.groups.filter((x) => x.id !== id);
        return route.fulfill({ status: 204 });
      }
      if (p === '/v1/policies' && m === 'GET') {
        return route.fulfill({ json: { policies: state.policies, next_page_token: '' } });
      }
      if (p.startsWith('/v1/policies/') && m === 'GET') {
        return route.fulfill({
          json: {
            id: polId, group_id: groupA, name: 'Kebijakan Gudang', revision: 1,
            published_version: state.policies[0].published_version, has_draft: true,
            created_at: '2026-12-01T00:00:00Z',
            versions: [{ id: 'v1', version_number: 1, state: 'published', rules: {} }],
          },
        });
      }
      if (p === '/v1/overview' && m === 'GET') {
        return route.fulfill({
          json: {
            devices_total: state.devicesTotal,
            devices_online: state.devicesOnline,
            devices_offline: state.devicesTotal - state.devicesOnline,
            alerts_open: state.alerts.length,
            alerts_acknowledged: 0,
            shifts_active: 0,
            app_releases: 1,
          },
        });
      }
      if (p === '/v1/devices' && m === 'GET') {
        return route.fulfill({
          json: {
            devices: state.devicesTotal > 0 ? [{
              id: devId, tenant_id: '00000000-0000-0000-0000-000000000011', site_id: siteId, group_id: groupA,
              name: 'TC52-01', platform: 'android', connection_state: state.devicesOnline > 0 ? 'online' : 'offline',
              compliance_state: 'compliant', attention_reasons: [], holder_present: false,
            }] : [],
            next_page_token: '',
          },
        });
      }
      if (p === `/v1/devices/${devId}` && m === 'GET') {
        return route.fulfill({
          json: {
            id: devId, tenant_id: '00000000-0000-0000-0000-000000000011', site_id: siteId, group_id: groupA,
            name: 'TC52-01', platform: 'android', serial_number: 'SN-01', connection_state: 'online',
            compliance_state: 'compliant', attention_reasons: [], holder_present: false,
          },
        });
      }
      if (p === `/v1/devices/${devId}/commands` && m === 'GET') {
        return route.fulfill({
          json: {
            commands: [{
              id: '00000000-0000-4000-8000-000000000901',
              device_id: devId,
              type: 'lock',
              payload: {},
              status: 'failed',
              failure_reason: 'RAW_JAVA_STACK_TRACE_AT_AGENT_LINE_99',
              idempotency_key: 'k1',
              created_by: 'Budi Santoso',
              created_by_type: 'admin',
              created_at: '2026-12-04T09:00:00Z',
            }],
            next_page_token: '',
          },
        });
      }
      if (p === '/v1/alerts' && m === 'GET') {
        return route.fulfill({ json: { alerts: state.alerts, next_page_token: '' } });
      }
      if (p === '/v1/audit-events' && m === 'GET') {
        return route.fulfill({ json: { events: [], next_page_token: '' } });
      }
      if (p === '/v1/custody/sessions' && m === 'GET') {
        return route.fulfill({ json: { sessions: [], next_page_token: '' } });
      }
      if (p === '/v1/operators' && m === 'GET') {
        return route.fulfill({ json: { operators: [], next_page_token: '' } });
      }
      if (p === '/v1/apps' && m === 'GET') {
        return route.fulfill({ json: { releases: [], next_page_token: '' } });
      }
      if (p === '/v1/admins' && m === 'GET') {
        return route.fulfill({
          json: {
            admins: [{ id: 'a1', email: 'owner@pelanggan.example', display_name: 'Budi Santoso', role: 'owner', active: true, two_factor: false, instance_admin: true, locked: false }],
          },
        });
      }
      if (p === '/v1/admins' && m === 'POST') {
        return route.fulfill({
          status: 201,
          json: {
            admin: { id: 'a2', email: 'new@pelanggan.example', display_name: 'New Admin', role: 'helpdesk', active: true, two_factor: false, instance_admin: false, locked: false },
            reset_url: 'https://example.invalid/#/reset-password?token=abc',
            emailed: false,
            email_error: 'RAW_SMTP_DIAL_TCP_10_0_0_99_25_CONN_REFUSED',
          },
        });
      }
      if (p === '/v1/instance/license' && m === 'GET') {
        return route.fulfill({ json: { configured: false, state: 'none' } });
      }
      if (p === '/v1/instance/settings' && m === 'GET') {
        return route.fulfill({
          json: {
            smtp_addr: '', smtp_from: '', smtp_user: '', smtp_password_set: false, telegram_bot_token_set: false,
            alert_email_to: '', alert_telegram_chat_id: '', session_hours: 8, login_max_attempts: 5,
            login_lock_seconds: 60, login_lock_max_seconds: 900, login_ip_burst: 10, login_ip_per_minute: 20,
            custody_retention_days: 1825, secrets_writable: true,
            dashboard_url: 'https://mdm.pelanggan.example', dashboard_internal_url: 'http://10.0.0.5:8080',
            agent_host: '10.0.0.5:8443', agent_extra_hosts: '', trusted_proxies: '',
            enroll_per_token_per_minute: 300, enroll_global_per_minute: 1200,
            backup_enabled: false, backup_time: '02:00', backup_dir: '', backup_retention_count: 14, backup_passphrase_set: false,
            updates_window_enabled: false, updates_window_time: '03:00', updates_channel: 'stable',
            agent_update_channel: 'stable', agent_update_rollout_percent: 100,
            agent_apk_ca_pem: '', agent_apk_ca_set: false,
            central_auto_approve_sync_license: false, central_auto_approve_backup: false, central_auto_approve_upgrade: false,
            central_maintenance_window_enabled: false, central_maintenance_window_start: '', central_maintenance_window_end: '',
            central_maintenance_window_timezone: 'Asia/Jakarta',
          },
        });
      }
      if (p === '/v1/instance/network' && m === 'GET') {
        return route.fulfill({
          json: { managed_pki: true, dashboard_listen: '0.0.0.0:8080', agent_listen: '0.0.0.0:8443', agent_public_url: 'https://10.0.0.5:8443', server_spki_pins: ['pin1'], leaf_hosts: ['10.0.0.5'], server_ca_pem: '' },
        });
      }
      if (p === '/v1/instance/updates' && m === 'GET') {
        return route.fulfill({
          json: {
            current_version: '0.9.0',
            updater: { configured: true, reachable: false, error: 'RAW_UPDATER_SOCKET_ERRNO_111' },
            license_server_error: 'RAW_LICENSE_TLS_HANDSHAKE_INTERNAL_IP',
            releases: [],
            // Newest first: a restored failure, a success, then an unrestored failure before it.
            history: [
              { id: 'u3', product: 'cendoryx', from_version: '0.9.0', to_version: '0.9.2', trigger: 'manual', status: 'rolled_back', error_message: 'health check failed', migrations_applied: true, db_restored: true, backup_path: 'pre-update-new.dump', started_at: '2026-12-03T00:00:00Z' },
              { id: 'u2', product: 'cendoryx', from_version: '0.8.0', to_version: '0.9.0', trigger: 'manual', status: 'succeeded', started_at: '2026-12-02T00:00:00Z' },
              { id: 'u1', product: 'cendoryx', from_version: '0.8.0', to_version: '0.9.0', trigger: 'manual', status: 'rolled_back', error_message: 'migration failed (also DB restore failed: x)', migrations_applied: true, backup_path: 'pre-update-old.dump', started_at: '2026-12-01T00:00:00Z' },
            ],
          },
        });
      }
      if (p === '/v1/settings' && m === 'GET') {
        return route.fulfill({ json: { custody_retention_days: 1825 } });
      }
      if (p === '/v1/enrollment-tokens' && m === 'GET') {
        return route.fulfill({ json: { tokens: [], next_page_token: '' } });
      }
      if (p === '/v1/enrollment/config' && m === 'GET') {
        return route.fulfill({ json: { ready_for_adb_script: false, ready_for_blank_qr: false, agent_public_url: 'https://10.0.0.5:8443', agent_apk_url: '', agent_apk_version: '', agent_apk_sha256: '', has_spki_pins: true, issues: [] } });
      }
      if (p === '/v1/reports/pilot' && m === 'GET') {
        return route.fulfill({ json: { from: '2026-11-28', to: '2026-12-04', active_devices: 0, online_devices: 0, command_samples: 0, checkin_samples: 0, manual_resets: 0, manual_reset_status: 'pending', remote_total: 0, remote_connected: 0 } });
      }
      if (p === '/v1/reports/usage' && m === 'GET') {
        return route.fulfill({ json: { days: [], time_zone: 'Asia/Jakarta' } });
      }
      return route.fulfill({ json: {} });
    });

    const apiBase = encodeURIComponent(dashboard);
    const go = (hash) => page.goto(`${dashboard}/?api=${apiBase}${hash}`, { waitUntil: 'domcontentloaded' });

    // 1. Overview: clean customer mode, 4-step live checklist, zero "bootstrap CLI", zero sample tenant, unknown alert masked.
    await go('#/overview');
    await page.getByTestId('live-onboarding-checklist').waitFor({ timeout: 20000 });
    const overviewText = await page.locator('body').innerText();
    assert.equal(/bootstrap\s*cli/i.test(overviewText), false, 'Overview must not mention bootstrap CLI');
    assert.equal(overviewText.includes('PT Sinar Logam'), false, 'Customer DOM must not contain PT Sinar Logam');
    assert.equal(overviewText.includes('Rizky Yohanes'), false, 'Customer DOM must not contain sample admin');
    assert.equal(overviewText.includes('RAW_SECRET_DB_STACK_TRACE'), false, 'Overview alerts must not leak raw summary');
    assert.equal(overviewText.includes('internal.unknown_panic'), false, 'Overview alerts must not leak raw unknown type');
    assert.equal(await page.getByTestId('onboarding-step-1').getAttribute('data-done'), 'true');
    assert.equal(await page.getByTestId('onboarding-step-2').getAttribute('data-done'), 'false');
    assert.equal(await page.getByTestId('onboarding-step-3').getAttribute('data-done'), 'false');
    assert.equal(await page.getByTestId('onboarding-step-4').getAttribute('data-done'), 'false');

    // Sidebar hides internal items + /releases, shows /groups + /apps, hides Seats & Shift.
    const sidebarText = await page.locator('aside').innerText();
    for (const hiddenLabel of ['Agent simulator', 'Design system', 'Partner console', 'APK releases', 'Seats']) {
      assert.equal(sidebarText.includes(hiddenLabel), false, `Sidebar must hide "${hiddenLabel}" in API mode`);
    }
    assert.equal(await page.locator('aside').getByRole('link', { name: 'Groups & Apps', exact: true }).count(), 1, 'Sidebar must show /groups');
    assert.equal(await page.locator('aside').getByRole('link').count(), 5, 'Sidebar must show 5 main links in API mode');
    assert.equal(await page.locator('aside a[href*="/releases"]').count(), 0, 'Sidebar must NOT show /releases');
    assert.equal(await page.locator('header').innerText().then((t) => t.includes('Shift')), false, 'Topbar must hide sample Shift');

    // Command Palette (Ctrl+K) also hides internal routes & /releases.
    await page.keyboard.press('Control+k');
    await page.locator('#cmdk-list').waitFor({ timeout: 5000 });
    await page.getByRole('combobox').fill('partner');
    assert.equal(await page.locator('#cmdk-list').getByText('Partner console').count(), 0, 'Cmd+K must hide Partner console');
    await page.getByRole('combobox').fill('agent');
    assert.equal(await page.locator('#cmdk-list').getByText('Agent simulator').count(), 0, 'Cmd+K must hide Agent simulator');
    await page.getByRole('combobox').fill('design');
    assert.equal(await page.locator('#cmdk-list').getByText('Design system').count(), 0, 'Cmd+K must hide Design system');
    await page.getByRole('combobox').fill('releases');
    assert.equal(await page.locator('#cmdk-list').getByText('APK releases').count(), 0, 'Cmd+K must hide APK releases');
    await page.getByRole('combobox').fill('groups');
    assert.equal(await page.locator('#cmdk-list').getByText('Groups & Apps').count(), 1, 'Cmd+K must include Groups & Apps');
    await page.keyboard.press('Escape');

    // Checklist auto-hides once all 4 steps complete & device is online.
    state.policies[0].published_version = 1;
    state.devicesTotal = 1;
    state.devicesOnline = 1;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByText('Sites', { exact: true }).first().waitFor({ timeout: 10000 });
    assert.equal(await page.getByTestId('live-onboarding-checklist').count(), 0, 'Checklist hides once 4/4 steps complete and device is online');
    state.devicesOnline = 0;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByTestId('live-onboarding-checklist').waitFor({ timeout: 10000 });
    await page.getByTestId('onboarding-checklist-dismiss').click();
    assert.equal(await page.getByTestId('live-onboarding-checklist').count(), 0, 'Dismiss button hides checklist');
    console.log('ok: Overview live checklist, clean sidebar/topbar/Cmd+K, and unknown alert masking verified');

    // 2. Clean pages in API mode (no Sample/Live toggles, no mock banners/buttons/forms).
    await go('#/web-filter');
    await page.getByText('Active web filter rules').waitFor({ timeout: 10000 });
    assert.equal(await page.getByText('Nothing is enforced on a device until').count(), 0, 'WebFilter mockBanner must not render');
    assert.equal(await page.getByRole('button', { name: 'Add rule' }).count(), 0, 'WebFilter mock Add button must not render');

    await go('#/devices');
    await page.getByRole('button', { name: 'Reload' }).first().waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('radiogroup', { name: 'Data source' }).count(), 0, 'DevicesPage must hide Sample/Live toggle');

    await go(`#/devices/${devId}`);
    await page.getByText('Live device detail').waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('radiogroup', { name: 'Data source' }).count(), 0, 'DeviceDetail must hide Sample/Live toggle');
    const cmdText = await page.locator('body').innerText();
    assert.equal(cmdText.includes('RAW_JAVA_STACK_TRACE'), false, 'LiveCommandsPanel must not leak raw failure_reason');
    assert.equal(cmdText.includes('The command failed on the device.'), true, 'LiveCommandsPanel shows safe localized fallback');

    await go('#/enrollment');
    const advEnroll = page.getByTestId('enroll-advanced-from-start');
    await advEnroll.waitFor({ timeout: 10000 });
    await advEnroll.locator('summary').click();
    await page.getByText('Enrollment tokens', { exact: true }).waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('radiogroup', { name: 'Data source' }).count(), 0, 'EnrollmentPage must hide Sample/Live toggle');
    assert.equal(await page.getByRole('button', { name: /StageNow|EZConfig/ }).count(), 0, 'EnrollmentPage must not render mock vendor buttons');

    await go('#/alerts');
    await page.getByText('Alert queue').waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('radiogroup', { name: 'Data source' }).count(), 0, 'AlertsPage must hide Sample/Live toggle');
    const alertsText = await page.locator('body').innerText();
    assert.equal(alertsText.includes('RAW_KNOWN_TYPE_INTERNALS'), false, 'AlertsPage must not leak raw summary of a known type');
    // An unknown type shows the server's own message, or the admin cannot tell what happened.
    assert.equal(alertsText.includes('RAW_SECRET_DB_STACK_TRACE_SQLSTATE_42P01'), true, 'AlertsPage shows the server message of an unknown type');
    assert.equal(alertsText.includes('internal.other'), false, 'AlertsPage must not leak raw alert type');
    assert.equal(alertsText.includes('System alert'), true, 'AlertsPage titles an unknown type safely');
    assert.equal(alertsText.includes('internal.unknown_panic'), false, 'AlertsPage must not leak raw alert type');
    assert.equal(alertsText.includes('System alert recorded'), true, 'AlertsPage renders safe fallback summary');

    await go('#/audit');
    await page.getByText('Cannot be edited', { exact: true }).waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('radiogroup', { name: 'Data source' }).count(), 0, 'AuditLogPage must hide Sample/Live toggle');
    assert.equal(await page.getByRole('button', { name: /Verify|Export/ }).count(), 0, 'AuditLogPage must hide mock Verify/Export buttons');

    await go('#/custody');
    await page.getByText('Live custody (server data)', { exact: true }).waitFor({ timeout: 10000 });
    assert.equal(await page.getByText('Who held it?').count(), 0, 'CustodyPage must not render mock WhoHeld');

    await go('#/operators');
    await page.getByText('Operators', { exact: true }).first().waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('radiogroup', { name: 'Tab' }).count(), 0, 'OperatorsPage must not render sample Operators/Shifts tabs');

    await go('#/reports');
    await page.getByTestId('pilot-report-panel').waitFor({ timeout: 10000 });
    assert.equal(await page.getByText('Sample charts only').count(), 0, 'ReportsPage must not render mock banner');
    assert.equal(await page.getByRole('button', { name: /Schedule/ }).count(), 0, 'ReportsPage must not render mock Schedule button');

    await go('#/settings?tab=server');
    await page.getByText('Installation settings', { exact: true }).waitFor({ timeout: 10000 });
    assert.equal(await page.getByText('LOCAL MOCKUP ONLY').count(), 0, 'SettingsPage must not render local-only sample form');
    assert.equal(await page.locator('body').innerText().then((t) => t.includes('PT Sinar Logam')), false);
    const settingsCard = page.locator('div.mx-auto').filter({ hasText: 'Applies to this whole Cendoryx server' }).last();
    await settingsCard.getByRole('radio', { name: 'Updates' }).click();
    // Contract 0.6.0: the guided update panel shows the history (updateAdvice) and never raw error text.
    await page.getByText('Update history').waitFor({ timeout: 10000 });
    await page.getByText('Could not check for a new version').waitFor({ timeout: 10000 });
    const updatesText = await page.locator('body').innerText();
    assert.equal(updatesText.includes('RAW_UPDATER_SOCKET_ERRNO_111'), false, 'UpdatesPanel must not leak raw updater error');
    assert.equal(updatesText.includes('RAW_LICENSE_TLS_HANDSHAKE_INTERNAL_IP'), false, 'UpdatesPanel must not leak raw license server error');
    assert.equal(updatesText.includes('Manual recovery required'), false, 'A restored or superseded failure must not ask for a restore');
    assert.match(updatesText, /The program and data are back on the previous version\. No action needed\./);
    assert.match(updatesText, /Do not restore pre-update-old\.dump: it holds old data/);
    console.log('ok: all 10 API-mode pages verified clean and raw server error strings masked');

    // 3. Organization email_error masking.
    await go('#/organization');
    await page.getByLabel('Name', { exact: true }).fill('New Admin');
    await page.getByLabel('Email', { exact: true }).fill('new@pelanggan.example');
    await page.getByRole('button', { name: 'Invite administrator' }).click();
    await page.getByTestId('reset-link-box').waitFor({ timeout: 10000 });
    const linkBoxText = await page.getByTestId('reset-link-box').innerText();
    assert.equal(linkBoxText.includes('RAW_SMTP_DIAL_TCP'), false, 'OrganizationPage must not leak raw email_error');
    assert.equal(linkBoxText.includes('The email could not be sent'), true);

    // 4. Unified /apps and /releases -> /apps redirect.
    await go('#/releases');
    await page.waitForFunction(() => window.location.hash === '#/apps', null, { timeout: 10000 });
    await page.getByText('App catalog').first().waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('link', { name: /Upload APK/ }).count(), 0, 'AppsPage must not link back to /releases');
    console.log('ok: /releases redirects cleanly to unified #/apps');

    // 5. Groups page CRUD + Modal keyboard accessibility (initial focus, Tab trap, trigger restore).
    await go('#/groups');
    await page.getByText('Scanner Gudang', { exact: true }).waitFor({ timeout: 10000 });
    await page.getByLabel('New group name').fill('Packing Line');
    await page.getByRole('button', { name: 'Add group' }).click();
    await page.getByText('Packing Line', { exact: true }).waitFor({ timeout: 10000 });
    await page.getByLabel('Device mode of Packing Line').selectOption('shared_login');
    await page.getByText('Saved', { exact: true }).first().waitFor({ timeout: 5000 });

    const deleteTrigger = page.getByRole('button', { name: 'Delete group Packing Line' });
    await deleteTrigger.focus();
    await deleteTrigger.click();
    const dialog = page.getByRole('dialog');
    await dialog.waitFor({ timeout: 5000 });
    assert.equal(
      await page.evaluate(() => Boolean(document.querySelector('[role="dialog"]')?.contains(document.activeElement))),
      true,
      'Modal must move initial focus inside dialog',
    );
    for (let i = 0; i < 6; i++) {
      await page.keyboard.press('Tab');
      const inside = await page.evaluate(() => Boolean(document.querySelector('[role="dialog"]')?.contains(document.activeElement)));
      assert.equal(inside, true, `Modal Tab #${i + 1} must stay trapped inside dialog`);
    }
    await page.keyboard.press('Shift+Tab');
    assert.equal(
      await page.evaluate(() => Boolean(document.querySelector('[role="dialog"]')?.contains(document.activeElement))),
      true,
      'Modal Shift+Tab must stay trapped inside dialog',
    );
    await page.getByTestId('confirm-dialog-cancel').click();
    await dialog.waitFor({ state: 'detached', timeout: 5000 });
    assert.equal(
      await page.evaluate(() => document.activeElement?.getAttribute('aria-label')),
      'Delete group Packing Line',
      'Closing Modal must restore focus to trigger element',
    );
    assert.equal(await page.getByText('Packing Line', { exact: true }).count(), 1, 'Cancelling delete leaves group intact');

    await deleteTrigger.click();
    await page.getByTestId('confirm-dialog-proceed').click();
    await page.getByText('Packing Line deleted', { exact: true }).waitFor({ timeout: 10000 });
    console.log('ok: Groups page CRUD + Modal focus trap and trigger focus restore verified');

    assert.deepEqual(pageErrors, []);
    console.log('p4 clean-customer-mode e2e: all checks passed');
  } finally {
    await browser.close();
    server.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
