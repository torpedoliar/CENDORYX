#!/usr/bin/env node
// Self-contained Playwright E2E harness for P5 (Move group, Release device, Resume kiosk):
//   1. MoveGroupModal: same-site groups enabled, cross-site disabled with hint,
//      missing-published-policy warning, PATCH /v1/devices/{id}/group updates placement.
//   2. ReleaseDeviceModal:
//      - Option 3 (Lock & Track): 1-click lock command.
//      - Option 2 (Lost/Stolen wipe & release): serial confirmation, 5s countdown + Undo
//        aborts dispatch; completing countdown dispatches { type: 'wipe', confirm: serial, retire_on_wipe: true };
//        retire_on_wipe banner + fallback "Release now without waiting for wipe".
//      - Option 1 (Retire): serial confirmation -> DELETE /v1/devices/{id}.
//   3. Kiosk Pause + Resume Kiosk:
//      - LiveDevicesPanel shows Kiosk paused badge & quick Resume kiosk action.
//      - DeviceDetail shows Kiosk paused banner + Resume kiosk button, dispatches
//        { type: 'resume_kiosk' }, and disables button ("Resuming kiosk…") while queued/sent.
//   4. LiveCommandsPanel no longer renders Factory reset & wipe in routine commands.
//
// Usage (from web/, after `pnpm build`):
//   node dev/e2e-p5-device-lifecycle.cjs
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

  const tenantId = '00000000-0000-4000-8000-000000000011';
  const siteA = '00000000-0000-4000-8000-000000000021';
  const siteB = '00000000-0000-4000-8000-000000000022';
  const group1 = '00000000-0000-4000-8000-000000000031';
  const group2 = '00000000-0000-4000-8000-000000000032';
  const group3 = '00000000-0000-4000-8000-000000000033';
  const groupOtherSite = '00000000-0000-4000-8000-000000000034';
  const dev1Id = '00000000-0000-4000-8000-000000000701';
  const dev2Id = '00000000-0000-4000-8000-000000000702';
  const dev3Id = '00000000-0000-4000-8000-000000000703';

  const pauseDeadline = new Date(Date.now() + 12 * 60_000).toISOString();

  const devices = {
    [dev1Id]: {
      id: dev1Id,
      tenant_id: tenantId,
      site_id: siteA,
      group_id: group1,
      name: 'SN-P5-001',
      serial_number: 'SN-P5-001',
      platform: 'android',
      connection_state: 'online',
      compliance_state: 'unspecified',
      attention_reasons: [],
      holder_present: true,
      current_shift: { employee_id: 'E-101', name: 'Rizky', started_at: '2026-12-04T01:00:00Z' },
      kiosk_paused_until: pauseDeadline,
      policy_apply_state: 'applied',
      policy_rule_status: [{ rule: 'kiosk', state: 'applied' }],
      retire_on_wipe: false,
      // The wire marker for "no policy": the screen must say "No policy", never v2147483647 or v0.
      policy_version_seen: 2147483647,
      applied_policy_version: 0,
      last_seen_at: new Date().toISOString(),
    },
    [dev2Id]: {
      id: dev2Id,
      tenant_id: tenantId,
      site_id: siteA,
      group_id: group1,
      name: 'SN-P5-002',
      serial_number: 'SN-P5-002',
      platform: 'android',
      connection_state: 'online',
      compliance_state: 'unspecified',
      attention_reasons: [],
      holder_present: false,
      retire_on_wipe: false,
      last_seen_at: new Date().toISOString(),
    },
  };
  devices[dev3Id] = { ...devices[dev2Id], id: dev3Id, name: 'PC-P5-003', serial_number: 'PC-P5-003', platform: 'windows' };
  // A device still waiting on its policy (5-14) whose last report failed (6-2).
  Object.assign(devices[dev3Id], { policy_version_seen: 11, applied_policy_version: 0, policy_apply_state: 'failed' });
  // dev4: released in two stages (ADR 0067), the phone has not lifted its restrictions yet.
  const dev4Id = '00000000-0000-4000-8000-000000000704';
  const dev4Deadline = new Date(Date.now() + 20 * 24 * 3600_000).toISOString();
  devices[dev4Id] = {
    ...devices[dev2Id], id: dev4Id, name: 'SN-P5-004', serial_number: 'SN-P5-004',
    retired_at: new Date().toISOString(), release_state: 'pending', release_deadline: dev4Deadline,
  };
  const commandsByDevice = { [dev1Id]: [], [dev2Id]: [], [dev3Id]: [] };
  const dispatched = [];
  const retiredIds = [];
  const movedPayloads = [];

  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
    const page = await context.newPage();
    await page.addInitScript(() => {
      localStorage.setItem('cendoryx.lang', 'en');
    });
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
              id: '00000000-0000-4000-8000-0000000000a1',
              tenant_id: tenantId,
              role: 'owner',
              email: 'owner@sinarlogam.example',
              display_name: 'Owner',
              instance_admin: true,
            },
            expires_at: '2027-01-01T00:00:00Z',
          },
        });
      }
      if (p === '/v1/tenant' && m === 'GET') {
        return route.fulfill({ json: { id: tenantId, name: 'Sinar Logam' } });
      }
      if (p === '/v1/sites' && m === 'GET') {
        return route.fulfill({
          json: {
            sites: [
              { id: siteA, name: 'Cikarang', time_zone: 'Asia/Jakarta' },
              { id: siteB, name: 'Surabaya', time_zone: 'Asia/Jakarta' },
            ],
            next_page_token: '',
          },
        });
      }
      if (p === '/v1/groups' && m === 'GET') {
        return route.fulfill({
          json: {
            groups: [
              { id: group1, site_id: siteA, name: 'Gudang Shared', device_mode: 'shared_login' },
              { id: group2, site_id: siteA, name: 'QC Dedicated', device_mode: 'dedicated' },
              { id: group3, site_id: siteA, name: 'Staging Draft Only', device_mode: 'dedicated' },
              { id: groupOtherSite, site_id: siteB, name: 'Surabaya Floor', device_mode: 'dedicated' },
            ],
            next_page_token: '',
          },
        });
      }
      if (p === '/v1/policies' && m === 'GET') {
        return route.fulfill({
          json: {
            policies: [
              { id: 'pol-1', group_id: group1, name: 'Pol 1', revision: 1, published_version: 1, has_draft: false, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
              { id: 'pol-2', group_id: group2, name: 'Pol 2', revision: 2, published_version: 2, has_draft: false, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
              { id: 'pol-3', group_id: group3, name: 'Pol 3', revision: 1, has_draft: true, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
            ],
            next_page_token: '',
          },
        });
      }
      if (p === '/v1/devices' && m === 'GET') {
        // ?releasing=true lists only the phones still waiting to lift their restrictions.
        const list = u.searchParams.get('releasing') === 'true'
          ? Object.values(devices).filter((d) => d.retired_at && d.release_state === 'pending')
          : Object.values(devices).filter((d) => !d.retired_at);
        return route.fulfill({ json: { devices: list, next_page_token: '' } });
      }
      if (p === '/v1/certificates' && m === 'GET') {
        return route.fulfill({ json: {} });
      }
      if (p === '/v1/commands/summary' && m === 'GET') {
        return route.fulfill({ json: { total: 0, queued: 0, sent: 0, acknowledged: 0, succeeded: 0, failed: 0, cancelled: 0, expired: 0 } });
      }
      const devMatch = /^\/v1\/devices\/([^/]+)$/.exec(p);
      if (devMatch && m === 'GET') {
        const dev = devices[devMatch[1]];
        return dev ? route.fulfill({ json: dev }) : route.fulfill({ status: 404, json: { status: 'not_found' } });
      }
      if (devMatch && m === 'DELETE') {
        const id = devMatch[1];
        retiredIds.push(id);
        devices[id].retired_at = new Date().toISOString();
        devices[id].retire_on_wipe = false;
        devices[id].release_state = devices[id].platform === 'android' ? 'pending' : 'done';
        if (devices[id].release_state === 'pending') devices[id].release_deadline = new Date(Date.now() + 20 * 24 * 3600_000).toISOString();
        delete devices[id].kiosk_paused_until;
        return route.fulfill({
          json: { device_id: id, retired_at: devices[id].retired_at, credentials_revoked: 1, shifts_closed: 0, commands_cancelled: 1, alerts_resolved: 0, release_state: 'pending' },
        });
      }
      const moveMatch = /^\/v1\/devices\/([^/]+)\/group$/.exec(p);
      if (moveMatch && m === 'PATCH') {
        const id = moveMatch[1];
        const body = JSON.parse(req.postData() || '{}');
        movedPayloads.push({ id, group_id: body.group_id });
        devices[id].group_id = body.group_id;
        devices[id].holder_present = false;
        delete devices[id].current_shift;
        return route.fulfill({ json: devices[id] });
      }
      const appsMatch = /^\/v1\/devices\/([^/]+)\/apps$/.exec(p);
      if (appsMatch && m === 'GET') {
        return route.fulfill({ json: { apps: [] } });
      }
      const locMatch = /^\/v1\/devices\/([^/]+)\/locations$/.exec(p);
      if (locMatch && m === 'GET') {
        return route.fulfill({ json: { locations: [] } });
      }
      const cmdMatch = /^\/v1\/devices\/([^/]+)\/commands$/.exec(p);
      if (cmdMatch && m === 'GET') {
        return route.fulfill({ json: { commands: commandsByDevice[cmdMatch[1]] || [], next_page_token: '' } });
      }
      if (cmdMatch && m === 'POST') {
        const id = cmdMatch[1];
        const body = JSON.parse(req.postData() || '{}');
        dispatched.push({ id, body });
        if (body.type === 'wipe' && body.retire_on_wipe) {
          devices[id].retire_on_wipe = true;
        }
        const cmd = {
          id: 'cmd-' + dispatched.length,
          device_id: id,
          type: body.type,
          payload: body.type === 'wipe' && body.retire_on_wipe ? { retire_on_wipe: true } : {},
          status: 'queued',
          idempotency_key: req.headers()['idempotency-key'] || 'k',
          created_at: new Date().toISOString(),
          expires_at: new Date(Date.now() + 86400_000).toISOString(),
          created_by_type: 'admin',
          created_by: 'owner@sinarlogam.example',
        };
        commandsByDevice[id].unshift(cmd);
        return route.fulfill({ status: 201, json: cmd });
      }
      return route.fulfill({ status: 404, json: { status: 'not_found' } });
    });

    // 1. Device list shows Kiosk paused badge + quick Resume kiosk button.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Kiosk paused', { exact: true }).filter({ visible: true }).first().waitFor({ timeout: 15000 });
    await page.getByRole('button', { name: 'Resume kiosk' }).waitFor({ timeout: 15000 });
    console.log('ok: LiveDevicesPanel renders kiosk paused badge and quick Resume kiosk button');
    // The phone released in two stages is listed under "Being released", not among active phones.
    await page.getByTestId('releasing-devices').waitFor({ timeout: 15000 });
    assert.match(await page.getByTestId('releasing-devices').innerText(), /being released[\s\S]*SN-P5-004/i);
    console.log('ok: devices list separates phones still being released');

    // 2. Device detail shows Kiosk paused banner + Resume kiosk button, dispatches resume_kiosk, and disables while queued.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${dev1Id}`, { waitUntil: 'domcontentloaded' });
    const banner = page.getByTestId('kiosk-paused-banner');
    await banner.waitFor({ timeout: 15000 });
    assert.match(await banner.innerText(), /Kiosk paused/i);
    // The marker and 0 both read "No policy": the raw version number never reaches the screen.
    assert.equal(await page.getByText('No policy', { exact: true }).count(), 2);
    assert.equal(await page.getByText('2147483647', { exact: false }).count(), 0);
    // While the PIN pause runs, the kiosk reads paused: neither "Applied" nor "All rules applied".
    const ruleList = page.getByRole('list', { name: 'Policy rules that did not apply' });
    assert.match(await ruleList.innerText(), /kiosk\s+Paused/i);
    assert.doesNotMatch(await ruleList.innerText(), /Applied/);
    assert.equal(await page.getByText('All rules applied', { exact: true }).count(), 0);
    // LiveCommandsPanel must not offer wipe in routine commands.
    assert.equal(await page.getByRole('button', { name: 'Factory reset & wipe' }).count(), 0);
    await page.getByRole('button', { name: 'Resume kiosk' }).click();
    await page.getByRole('button', { name: 'Resuming kiosk…' }).waitFor({ timeout: 15000 });
    assert.ok(dispatched.some((d) => d.id === dev1Id && d.body.type === 'resume_kiosk'));
    console.log('ok: DeviceDetail kiosk pause banner + resume_kiosk dispatch + queued disabled state');

    // 3. MoveGroupModal: cross-site option disabled, no-policy warning, same-site move succeeds.
    await page.getByRole('button', { name: 'Move group' }).click();
    const otherOpt = page.locator(`option[value="${groupOtherSite}"]`);
    await otherOpt.waitFor({ state: 'attached', timeout: 15000 });
    assert.equal(await otherOpt.evaluate((el) => el.disabled), true);
    const select = page.getByLabel('Target group (same site only)');
    await select.selectOption(group3);
    await page.getByTestId('move-group-no-policy-warn').waitFor({ timeout: 15000 });
    await select.selectOption(group2);
    await page.getByRole('dialog').getByRole('button', { name: 'Move group' }).click();
    await page.getByTestId('live-device-placement').filter({ hasText: 'QC Dedicated' }).waitFor({ timeout: 15000 });
    assert.match(await page.getByTestId('live-device-placement').innerText(), /QC Dedicated/);
    assert.deepEqual(movedPayloads, [{ id: dev1Id, group_id: group2 }]);
    console.log('ok: MoveGroupModal cross-site guard + no-policy warning + same-site move');

    // 4. ReleaseDeviceModal: Lock & Track -> Wipe countdown + Undo -> Wipe dispatch -> retire_on_wipe fallback.
    await page.getByRole('button', { name: 'Release device' }).first().click();
    await page.getByRole('radio', { name: /Lock & Track/i }).click();
    await page.getByRole('button', { name: 'Lock device now' }).click();
    assert.ok(dispatched.some((d) => d.id === dev1Id && d.body.type === 'lock'));
    console.log('ok: ReleaseDeviceModal Lock & Track dispatches lock command');

    // Open again for Wipe: wrong serial keeps disabled, Undo cancels countdown, full countdown dispatches wipe + retire_on_wipe.
    await page.getByRole('button', { name: 'Release device' }).first().click();
    await page.getByRole('radio', { name: /Lost \/ Stolen/i }).click();
    const wipeSubmit = page.getByRole('button', { name: 'Start factory wipe & release' });
    const wipeInput = page.getByRole('dialog').locator('input');
    await wipeInput.fill('WRONG');
    assert.equal(await wipeSubmit.isDisabled(), true);
    await wipeInput.fill('SN-P5-001');
    assert.equal(await wipeSubmit.isDisabled(), false);

    await wipeSubmit.click();
    await page.getByRole('button', { name: 'Undo' }).click();
    assert.equal(dispatched.filter((d) => d.body.type === 'wipe').length, 0);
    console.log('ok: ReleaseDeviceModal Wipe 5s countdown + Undo cancels dispatch');

    await wipeSubmit.click();
    await page.getByTestId('retire-on-wipe-banner').waitFor({ timeout: 10000 });
    assert.ok(dispatched.some((d) => d.id === dev1Id && d.body.type === 'wipe' && d.body.confirm === 'SN-P5-001' && d.body.retire_on_wipe === true));
    console.log('ok: ReleaseDeviceModal Wipe dispatches retire_on_wipe=true and shows fallback banner');

    await page.getByRole('button', { name: 'Release now without waiting for wipe' }).click();
    // Releasing early is confirmed, with the consequence written first.
    assert.deepEqual(retiredIds, []);
    await page.getByTestId('confirm-dialog-proceed').click();
    await page.getByTestId('retired-reprovision-hint').waitFor({ timeout: 15000 });
    assert.deepEqual(retiredIds, [dev1Id]);
    console.log('ok: Fallback Release now without waiting for wipe retires device');

    // 5. Option 1 (Returned / Release from management) with serial confirm on dev2.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${dev2Id}`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('button', { name: 'Release device' }).first().click();
    await page.getByRole('radio', { name: /Returned \/ Release/i }).click();
    // An Android phone says its old restrictions stay until it connects again.
    const phoneNote = page.getByTestId('modal-retire-phone-note');
    assert.match(await phoneNote.innerText(), /restrictions|lost/i);
    const retireSubmit = page.getByRole('button', { name: 'Release from fleet' });
    assert.equal(await retireSubmit.isDisabled(), true);
    await page.getByRole('dialog').locator('input').fill('SN-P5-002');
    assert.equal(await retireSubmit.isDisabled(), false);
    await retireSubmit.click();
    await page.getByTestId('retired-reprovision-hint').waitFor({ timeout: 15000 });
    assert.deepEqual(retiredIds, [dev1Id, dev2Id]);
    // A phone released in two stages shows "Waiting for the phone…" instead of Online.
    await page.getByTestId('release-state').waitFor({ timeout: 15000 });
    assert.match(await page.getByTestId('release-state').innerText(), /Waiting for the phone/i);
    await page.getByTestId('release-pending-note').waitFor({ timeout: 15000 });
    console.log('ok: ReleaseDeviceModal Retire with serial confirmation retires device; pending release is shown');

    // 6. A Windows PC is offered neither wipe nor the Android re-enrollment steps.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${dev3Id}`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Failed to apply', { exact: true }).waitFor({ timeout: 15000 });
    await page.getByText('Not applied yet', { exact: true }).waitFor();
    assert.equal(await page.getByText('No policy', { exact: true }).count(), 0);
    const androidOnly = /factory|ADB|QR|handset/i;
    assert.doesNotMatch(await page.getByTestId('retire-reprovision-guidance').innerText(), androidOnly);
    await page.getByRole('button', { name: 'Release device' }).first().click();
    const dialog = page.getByRole('dialog');
    assert.match(await dialog.getByTestId('modal-retire-reprovision-guidance').innerText(), /agent-state\.json/);
    assert.doesNotMatch(await dialog.innerText(), androidOnly);
    assert.equal(await dialog.getByRole('radio').count(), 2);
    console.log('ok: Windows release dialog has no wipe, factory reset, QR or ADB');

    assert.deepEqual(pageErrors, []);
    console.log('p5-device-lifecycle e2e: all checks passed');
  } finally {
    await browser.close();
    server.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
