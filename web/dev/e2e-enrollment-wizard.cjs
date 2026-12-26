#!/usr/bin/env node
// Self-contained Playwright harness for the 4-step "Add phone" wizard guarantees (stubbed API):
//   1. "Open settings" links land on the server tab and the right panel, never the license tab.
//   2. A Windows PC is not locked out by a missing Android APK.
//   3. Windows and ADB paths keep their warnings and instructions; revoke needs the typed id + Undo.
//   4. Print QR re-checks expiry and server settings at click time.
//   5. A late "check status" answer cannot finish the wizard; step 4 shows the fresh seat count.
//
// Usage (from web/, after `pnpm build`):  node dev/e2e-enrollment-wizard.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright-core');

const distDir = path.resolve(__dirname, '..', 'dist');
const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml', '.woff2': 'font/woff2' };

const GROUP = '00000000-0000-4000-8000-000000000031';
const TOKEN = 'a1b2c3d4-0000-4000-8000-000000000601';
const PIN = Buffer.alloc(32, 0x41).toString('base64');

const apkIssue = { code: 'agent_apk_url_missing', field: 'agent_apk', message: 'apk missing' };
const READY = {
  ready_for_adb_script: true, ready_for_blank_qr: true, agent_public_url: 'https://mdm.example:8443',
  agent_apk_url: 'https://mdm.example/agent.apk', agent_apk_version: '0.3.0', agent_apk_sha256: 'a'.repeat(64),
  has_spki_pins: true, issues: [],
};
const NO_APK = { ...READY, ready_for_adb_script: false, ready_for_blank_qr: false, agent_apk_url: '', agent_apk_version: '', agent_apk_sha256: '', issues: [apkIssue] };

const state = { config: READY, devicesUsed: 1, progressDevices: [], progressDelay: 0, licenseDelay: 0, licenseFails: false, unlicensed: false, revoked: [], scriptDevices: {} };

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

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function tokenRow(id) {
  return { id, group_id: GROUP, status: state.revoked.includes(id) ? 'revoked' : 'active', expires_at: '2099-01-01T00:00:00Z', max_uses: 1, uses_count: 0, created_at: '2026-01-01T00:00:00Z' };
}

async function stub(route) {
  const req = route.request();
  const p = new URL(req.url()).pathname;
  const m = req.method();
  if (p === '/v1/auth/me') return route.fulfill({ json: { admin: { id: 'a1', tenant_id: 't1', role: 'owner', email: 'owner@sinarlogam.example', display_name: 'Owner', instance_admin: true }, expires_at: '2099-01-01T00:00:00Z' } });
  if (p === '/v1/groups') return route.fulfill({ json: { groups: [{ id: GROUP, site_id: 's1', name: 'Warehouse', device_mode: 'dedicated' }], next_page_token: '' } });
  if (p === '/v1/license') {
    if (state.licenseFails) return route.fulfill({ status: 500, json: { status: 'error' } });
    if (state.unlicensed) return route.fulfill({ json: { configured: false, state: 'unlicensed', managed: true } });
    const used = state.devicesUsed;
    await sleep(state.licenseDelay);
    return route.fulfill({ json: { configured: true, state: 'valid', seats: 10, devices_used: used, managed: true } });
  }
  if (p === '/v1/enrollment/config') return route.fulfill({ json: state.config });
  if (p === '/v1/enrollment-tokens' && m === 'GET') return route.fulfill({ json: { tokens: [], next_page_token: '' } });
  if (p === '/v1/enrollment-tokens' && m === 'POST') {
    return route.fulfill({ status: 201, json: { ...tokenRow(TOKEN), token: 'cdx-test-token', server_address: 'https://mdm.example:8443', server_spki_pins: [PIN], agent_apk_url: READY.agent_apk_url, agent_apk_signature_checksum: 'c'.repeat(43) } });
  }
  if (p === `/v1/enrollment-tokens/${TOKEN}/progress`) {
    const devices = state.progressDevices;
    await sleep(state.progressDelay);
    return route.fulfill({ json: { token: tokenRow(TOKEN), active_device_count: devices.length, devices, next_page_token: '' } });
  }
  // A token minted by the USB script carries the devices it enrolled; the QR token does not.
  const scriptProgress = p.match(/^\/v1\/enrollment-tokens\/([^/]+)\/progress$/);
  if (scriptProgress) {
    const devices = state.scriptDevices[scriptProgress[1]] ?? [];
    await sleep(state.progressDelay);
    return route.fulfill({ json: { token: tokenRow(scriptProgress[1]), active_device_count: devices.length, devices, next_page_token: '' } });
  }
  const revoke = p.match(/^\/v1\/enrollment-tokens\/([^/]+)\/revoke$/);
  if (revoke) {
    state.revoked.push(revoke[1]);
    return route.fulfill({ json: tokenRow(revoke[1]) });
  }
  if (p === '/v1/enrollment-scripts') {
    return route.fulfill({ body: '#!/bin/sh\n', headers: { 'Content-Type': 'text/plain', 'Content-Disposition': 'attachment; filename="cendoryx-provision.sh"', 'X-Cendoryx-Token-Ids': 'batch-1,batch-2', 'X-Cendoryx-Device-Count': '2' } });
  }
  if (p === '/v1/instance/health') {
    return route.fulfill({ json: {
      database: { ok: true, latency_ms: 1 }, disk: { path: '/', total_bytes: 100, free_bytes: 50, used_bytes: 50 },
      certificates: { managed_pki: true }, notifications: { queued: 0, sending: 0, failed: 0, sent_24h: 0 },
      devices: { total: 0, online: 0, offline: 0, never_seen: 0 }, agent_versions: [], provisioning: state.config, checked_at: '2026-01-01T00:00:00Z',
    } });
  }
  if (p === '/v1/certificates') return route.fulfill({ json: { live_credentials: 7 } });
  return route.fulfill({ status: 404, json: { status: 'not_found' } });
}

(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  const { server, url } = await startStaticServer();
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  try {
    const context = await browser.newContext({ acceptDownloads: true, viewport: { width: 1280, height: 900 } });
    const page = await context.newPage();
    await page.addInitScript(() => {
      window.__prints = 0;
      window.print = () => { window.__prints += 1; };
      if (location.protocol.startsWith('http')) localStorage.setItem('cendoryx.lang', 'en'); // about:blank has no storage
    });
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));
    await page.route('**/v1/**', stub);

    const goto = async (hash) => {
      await page.goto('about:blank');
      await page.goto(`${url}/?api=${encodeURIComponent(url)}#${hash}`, { waitUntil: 'domcontentloaded' });
    };
    const settingsHref = async (scope) => scope.locator('a[href*="settings"]').first().getAttribute('href');
    const assertServerTab = (href, panel) => {
      assert.match(href, /tab=server/, href);
      assert.match(href, new RegExp(`panel=${panel}`), href);
    };
    const next = () => page.getByTestId('enroll-next-step');
    const toStep3 = async (platform) => {
      await goto('/enrollment');
      await page.getByTestId('check-groups').waitFor();
      if (platform === 'windows') await page.getByTestId('enroll-platform-windows').click();
      await next().click();
      await page.getByTestId('enroll-show-instructions').click();
      await page.getByTestId('enroll-step-3').waitFor();
    };

    // 1. Settings links, plus an issue code this dashboard does not know.
    state.config = { ...NO_APK, issues: [apkIssue, { code: 'future_server_check', field: 'x', message: 'x' }] };
    await goto('/enrollment');
    await page.getByTestId('check-server').getByText('future_server_check').waitFor();
    await page.getByTestId('enroll-advanced-from-start').locator('summary').first().click();
    const banner = page.getByTestId('provisioning-config-banner');
    await banner.waitFor();
    assertServerTab(await settingsHref(banner), 'agent');
    state.config = { ...READY, agent_public_url: 'https://localhost', ready_for_blank_qr: false, issues: [{ code: 'agent_public_url_localhost', field: 'agent_host', message: 'x' }] };
    await goto('/enrollment');
    assertServerTab(await settingsHref(page.getByTestId('check-server')), 'network');
    await page.getByTestId('enroll-advanced-from-start').locator('summary').first().click();
    assertServerTab(await settingsHref(page.getByTestId('provisioning-config-banner')), 'network');
    await page.getByRole('radio', { name: 'Windows', exact: true }).click();
    assertServerTab(await settingsHref(page.getByTestId('windows-readiness-banner')), 'network');
    await goto('/health');
    const provisioning = page.getByTestId('health-provisioning-issues');
    await provisioning.waitFor();
    assertServerTab(await settingsHref(provisioning.locator('..')), 'network');
    assert.match(await page.getByTestId('health-live-credentials').innerText(), /7/);
    console.log('ok: settings links open the server tab and matching panel; unknown issue codes stay visible');

    // 2. Missing Android APK locks Android only.
    state.config = NO_APK;
    await goto('/enrollment');
    await page.getByTestId('check-agent').waitFor();
    assert.equal(await next().isDisabled(), true);
    await page.getByTestId('enroll-platform-windows').click();
    assert.equal(await page.getByTestId('check-agent').count(), 0);
    assert.equal(await next().isDisabled(), false);
    console.log('ok: Windows proceeds without an Android APK');

    // 3a. Windows step 3 warnings, then revoke through the hazard zone.
    await toStep3('windows');
    for (const id of ['windows-msi-blocker-banner', 'windows-enroll-commands', 'windows-ps1-delete-warning']) await page.getByTestId(id).waitFor();
    await page.getByTestId('enroll-step-3').getByText('This token is kept in memory only', { exact: false }).waitFor();
    await page.getByTestId('enroll-step3-advanced').locator('summary').first().click();
    await page.getByTestId('enroll-revoke-token').click();
    const zone = page.getByTestId('revoke-zone');
    const zoneRevoke = zone.getByRole('button', { name: 'Revoke' });
    assert.equal(await zoneRevoke.isDisabled(), true);
    await zone.locator('input').fill(TOKEN.slice(0, 8));
    await zoneRevoke.click();
    await zone.getByRole('button', { name: 'Undo' }).click();
    await page.waitForTimeout(6000);
    assert.deepEqual(state.revoked, [], 'Undo must stop the revoke');
    await page.getByTestId('enroll-revoke-token').click();
    await zone.locator('input').fill(TOKEN.slice(0, 8));
    await zoneRevoke.click();
    await page.getByTestId('windows-revoked-notice').waitFor({ timeout: 10000 });
    assert.deepEqual(state.revoked, [TOKEN]);
    console.log('ok: Windows path keeps its warnings; revoke needs the typed id and allows Undo');

    // 3b. ADB script: how to run it, what to delete, revoke the whole batch.
    state.config = READY;
    state.revoked = [];
    await toStep3('android');
    await page.getByTestId('enroll-step3-advanced').locator('summary').first().click();
    await page.getByRole('button', { name: /Download/ }).click();
    const how = page.getByTestId('adb-script-instructions');
    await how.waitFor();
    const howText = await how.innerText();
    assert.match(howText, /chmod 600 \.\/cendoryx-provision\.sh/);
    assert.match(howText, /USB/);
    assert.match(howText, /delete/i);
    await page.getByTestId('adb-script-revoke-batch').click();
    await page.getByTestId('confirm-dialog-proceed').click();
    await page.getByTestId('adb-script-revoke-batch').waitFor({ state: 'detached' });
    assert.deepEqual(state.revoked, ['batch-1', 'batch-2']);
    console.log('ok: ADB path shows run/delete instructions and revokes the batch');

    // 4. Print re-checks the server at click time.
    await toStep3('android');
    state.config = { ...READY, ready_for_blank_qr: false };
    await page.getByTestId('enroll-print-qr').click();
    await page.getByTestId('qr-not-ready-warning').waitFor();
    assert.equal(await page.getByTestId('confirm-dialog-proceed').count(), 0);
    assert.equal(await page.evaluate(() => window.__prints), 0);
    state.config = READY;
    await toStep3('android');
    await page.getByTestId('enroll-print-qr').click();
    await page.getByTestId('confirm-dialog-proceed').click();
    assert.equal(await page.evaluate(() => window.__prints), 1);
    console.log('ok: print QR is refused after the server settings change');

    // 5a. A slow status answer for an abandoned token does not finish the wizard.
    state.progressDevices = [{ id: 'd1', serial_number: 'SN-LATE' }];
    state.progressDelay = 1500;
    await page.getByTestId('enroll-check-status').click();
    await page.getByRole('button', { name: 'Change device / options' }).click();
    await page.getByTestId('enroll-step-2').waitFor();
    await page.waitForTimeout(2500);
    assert.equal(await page.getByTestId('enroll-step-4').count(), 0);
    console.log('ok: a late status answer is ignored');

    // 5b. Step 4 shows the seat count read after enrollment.
    state.progressDevices = [];
    state.progressDelay = 0;
    await toStep3('android');
    state.devicesUsed = 2;
    state.licenseDelay = 800;
    state.progressDevices = [{ id: 'd2', serial_number: 'SN-NEW' }];
    await page.getByTestId('enroll-check-status').click();
    await page.getByTestId('enroll-step-4').getByText(/2\b.*10|10\b.*2/).waitFor({ timeout: 5000 });
    console.log('ok: step 4 shows the fresh seat count');
    state.licenseDelay = 0;

    // 6. A phone enrolled through the USB script (its own token, not the QR token) is found.
    //    Two script tokens hold a device each: step 4 names one and reports the count.
    state.progressDevices = [];
    state.devicesUsed = 3;
    state.scriptDevices = { 'batch-1': [{ id: 'd3', serial_number: 'SN-USB-1' }], 'batch-2': [{ id: 'd4', serial_number: 'SN-USB-2' }] };
    await toStep3('android');
    await page.getByTestId('enroll-step3-advanced').locator('summary').first().click();
    await page.getByRole('button', { name: /Download/ }).click();
    await page.getByTestId('adb-script-instructions').waitFor();
    await page.getByTestId('enroll-check-status').click();
    await page.getByTestId('enroll-step-4').waitFor({ timeout: 8000 });
    const doneText = await page.getByTestId('enroll-step-4').innerText();
    assert.match(doneText, /SN-USB-1|SN-USB-2/);
    assert.match(await page.getByTestId('enroll-done-count').innerText(), /2 devices/);
    console.log('ok: a script-enrolled phone finishes the wizard and the batch count is shown');
    state.scriptDevices = {};

    // 7. A full quota refuses the script under "Advanced" too, with the wizard's own reason.
    state.devicesUsed = 10;
    await goto('/enrollment');
    await page.getByTestId('enroll-advanced-from-start').locator('summary').first().click();
    await page.getByTestId('adb-script-download').waitFor();
    await page.getByTestId('adb-script-seats-full').getByText('10 of 10', { exact: false }).waitFor();
    assert.equal(await page.getByTestId('adb-script-download').isDisabled(), true);
    // No seat left: no token either (6-13).
    assert.equal(await page.getByTestId('enrollment-issue-card').getByRole('button', { name: 'Issue token' }).isDisabled(), true);
    await page.getByRole('radio', { name: 'Windows', exact: true }).click();
    assert.equal(await page.getByTestId('windows-issue-button').isDisabled(), true);
    await page.getByTestId('windows-issue-card').getByText('10 of 10', { exact: false }).waitFor();
    console.log('ok: a full quota blocks the script download under Advanced');
    state.devicesUsed = 1;

    // A bad License Server address says why the button is disabled.
    state.unlicensed = true;
    await goto('/settings?tab=license');
    await page.getByTestId('license-other-ways').locator('summary').click();
    await page.getByTestId('license-other-ways').getByRole('button').first().click();
    const dialog = page.getByRole('dialog');
    await dialog.locator('input[type="url"]').fill('license.example');
    await dialog.getByRole('alert').getByText('https://host', { exact: false }).waitFor();
    console.log('ok: a bad License Server address is explained');
    state.unlicensed = false;
    state.licenseFails = true;
    await goto('/');
    await page.getByTestId('onboarding-license-unknown').getByText(/HTTP 500/).waitFor();
    console.log('ok: the home page says why the license could not be checked');

    assert.deepEqual(pageErrors, []);
    console.log('enrollment-wizard e2e: all checks passed');
  } finally {
    await browser.close();
    server.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
