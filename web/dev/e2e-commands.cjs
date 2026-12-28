#!/usr/bin/env node
// End-to-end proof of device commands (ADR 0028): dispatch a message from the live device
// detail screen, fail the first attempt at the network layer, retry with the SAME
// Idempotency-Key, and read the command back from the device's list. Then exercise the
// server rules directly with the same session cookie: 201 -> 200 replay, 409 for one key
// reused for another command, 400 for a wrong wipe confirmation, 201 for the right one.
//
//   node dev/e2e-commands.cjs <totp-code>
//
// Same prerequisites as dev/e2e-audit.cjs: authenticated API on 18778 with
// CENDORYX_ALLOWED_ORIGINS=http://localhost:5173 and CENDORYX_APK_DIR (file uploads), and `pnpm dev` on 5173. The seed must
// leave at least one device (go run ./cmd/seed does). This script starts no servers.
// Cleanup cancels the commands it queued, so a dev tenant keeps no running probe; rows
// stay as cancelled history because the command API has no delete.
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright-core');
const { hasTotpInput, resolveTotpCode } = require('./totp.cjs');

const code = process.argv[2] || process.env.CENDORYX_TOTP;
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18778';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const tag = process.env.CENDORYX_E2E_TAG || 'e2e-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 6);
const message = 'E2E command probe ' + tag;
// Seed ids are UUIDs but not necessarily v4; the key this UI generates is v4.
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const UUID_V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

(async () => {
  if (!hasTotpInput(code)) { console.error('usage: node dev/e2e-commands.cjs <totp-code>   (or set CENDORYX_TOTP_SECRET)'); process.exit(2); }
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  // Fail the first dispatch POST so the screen takes its retry path. The retry must reuse
  // the key the first attempt generated; capture both keys to prove it.
  const keys = [];
  let abortedFirst = false;
  await page.route('**/v1/devices/*/commands', async (route) => {
    const req = route.request();
    if (req.method() === 'POST') {
      keys.push(req.headers()['idempotency-key'] || '');
      if (!abortedFirst) { abortedFirst = true; await route.abort('failed'); return; }
    }
    await route.continue();
  });

  await page.goto(`${dashboard}/?api=${api}#/devices`, { waitUntil: 'domcontentloaded' });
  await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
  await page.locator('input[autocomplete="username"]').fill(email);
  await page.locator('input[autocomplete="current-password"]').fill(password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByLabel('Authenticator code').fill(resolveTotpCode(code));
  await page.getByRole('button', { name: 'Verify code' }).click();

  // The live device list is the way into a real UUID; fall back to the API if the panel
  // renders no link (still no server started by this script).
  await page.getByRole('button', { name: 'Reload' }).first().waitFor({ timeout: 20000 });
  let deviceId = '';
  const firstDevice = page.locator('tbody a[href*="/devices/"]').first();
  try {
    await firstDevice.waitFor({ timeout: 15000 });
    await firstDevice.click();
    deviceId = decodeURIComponent(new URL(page.url()).hash.split('/').filter(Boolean).pop() || '');
  } catch {
    deviceId = await page.evaluate(async (base) => {
      const res = await fetch(base + '/v1/devices?page_size=1', { credentials: 'include', headers: { Accept: 'application/json' } });
      if (!res.ok) return '';
      const body = await res.json();
      return body.devices && body.devices[0] ? body.devices[0].id : '';
    }, api);
    if (deviceId) await page.goto(`${dashboard}/?api=${api}#/devices/${deviceId}`, { waitUntil: 'domcontentloaded' });
  }
  if (!UUID.test(deviceId)) { console.error('no live device id available: ' + deviceId); process.exit(1); }
  console.log('device ' + deviceId);

  await page.getByText('Send a command', { exact: true }).waitFor({ timeout: 20000 });

  // Dispatch a message through the UI. The first POST is aborted by the route above.
  // B: the live detail uses the single-device endpoint, and the summary widget is tenant-wide.
  await page.getByText('Live device detail', { exact: true }).waitFor({ timeout: 20000 });
  await page.getByText('Policy seen', { exact: false }).waitFor({ timeout: 20000 });
  await page.getByText('Total', { exact: true }).first().waitFor({ timeout: 20000 });
  check('single-device policy-version field is shown', await page.getByText('Policy seen', { exact: false }).count() >= 1, true);
  check('tenant-wide command summary is shown', await page.getByText('Total', { exact: true }).count() >= 1, true);

  await page.getByRole('button', { name: 'Send message' }).click();
  await page.getByLabel('Message text').fill(message);
  await page.getByRole('button', { name: 'Queue command' }).click();
  await page.getByText('The command was not queued.', { exact: true }).waitFor({ timeout: 15000 });
  check('first attempt was aborted at the network layer', abortedFirst, true);
  check('the screen offers a retry with the same key', await page.getByRole('button', { name: 'Retry (will not send twice)' }).count(), 1);

  await page.getByRole('button', { name: 'Retry (will not send twice)' }).click();
  await page.getByText('Created — a new command was queued.', { exact: false }).waitFor({ timeout: 15000 });
  check('two dispatch requests were sent', keys.length, 2);
  check('retry reused the same Idempotency-Key', keys.length === 2 && keys[0] === keys[1], true);
  check('the key is a v4 UUID', UUID_V4.test(keys[0] || ''), true);
  // The list refetch runs after the dispatch resolves; an immediate count races it
  // (observed as a one-off CI failure). Wait for the row like every other async step.
  await page.getByText(message, { exact: true }).first().waitFor({ timeout: 15000 });
  check('the message is in the command list', await page.getByText(message, { exact: true }).count() >= 1, true);

  // Send a file: upload, then the push_file command that names it.
  const fileName = tag + '.txt';
  await page.getByRole('button', { name: 'Send a file' }).click();
  const chooser = page.getByLabel('Choose file');
  const send = page.getByRole('button', { name: 'Queue command' });
  await chooser.setInputFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from('e2e ' + tag) });
  await send.click();
  await page.getByText(fileName, { exact: true }).first().waitFor({ timeout: 15000 });
  check('the file is in the command list', await page.getByText(fileName, { exact: true }).count() >= 1, true);

  // One byte over 100 MiB is refused in the browser, before any upload. Sparse file: Playwright caps buffers at 50 MB.
  const big = path.join(os.tmpdir(), tag + '.bin');
  fs.writeFileSync(big, '');
  fs.truncateSync(big, 100 * 1024 * 1024 + 1);
  let uploads = 0;
  page.on('request', (r) => { if (r.method() === 'POST' && r.url().endsWith('/v1/files')) uploads++; });
  await chooser.setInputFiles(big);
  await page.getByText('This file is larger than 100 MB.', { exact: false }).waitFor({ timeout: 15000 });
  check('a file over the limit keeps send disabled', await send.isDisabled(), true);
  check('nothing was uploaded', uploads, 0);
  fs.rmSync(big);

  // An edition without file_push shows the lock. Only the license answer is stubbed (a dev
  // API has no license installed); the rest is the real API.
  await page.route('**/v1/license', (route) => route.fulfill({
    headers: { 'Access-Control-Allow-Origin': dashboard, 'Access-Control-Allow-Credentials': 'true' },
    json: { state: 'valid', locked_features: ['file_push'] },
  }));
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.getByRole('button', { name: 'Send a file' }).click();
  await page.getByTestId('edition-lock-file_push').waitFor({ timeout: 15000 });
  check('a locked edition disables the file chooser', await chooser.isDisabled(), true);
  check('a locked edition keeps send disabled', await send.isDisabled(), true);
  await page.unroute('**/v1/license');

  // The UI guards a mismatched wipe confirm client-side inside ReleaseDeviceModal (the submit
  // button stays disabled), so the server rule itself is exercised directly in the replay block below (wipeWrong).
  // Here we assert the guard: a wrong confirm must not enable dispatch.
  await page.getByRole('button', { name: 'Release device' }).first().click();
  await page.getByRole('radio', { name: /Lost \/ Stolen/i }).click();
  await page.getByRole('dialog').locator('input').fill('not-the-device');
  const queueBtn = page.getByRole('button', { name: 'Start factory wipe & release' });
  check('a mismatched wipe confirm keeps dispatch disabled', await queueBtn.isDisabled(), true);
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).last().click();

  // Server rules, same session cookie, no UI involved: 201 -> 200 replay, 409 for a key
  // reused for a different command, 400/201 for the wipe confirmation.
  const result = await page.evaluate(async ({ api, deviceId, tag, message }) => {
    const json = { 'Content-Type': 'application/json', Accept: 'application/json' };
    const dispatchTo = async (device, body, key) => {
      const res = await fetch(api + '/v1/devices/' + device + '/commands', {
        method: 'POST', credentials: 'include', headers: { ...json, 'Idempotency-Key': key }, body: JSON.stringify(body),
      });
      let payload = null;
      try { payload = await res.json(); } catch { /* status is the assertion */ }
      return { status: res.status, payload };
    };
    const dispatch = (body, key) => dispatchTo(deviceId, body, key);
    const key = 'e2e-idem-' + tag;
    const first = await dispatch({ type: 'message', text: message }, key);
    const replay = await dispatch({ type: 'message', text: message }, key);
    const conflict = await dispatch({ type: 'lock' }, key);
    const wipeWrong = await dispatch({ type: 'wipe', confirm: 'not-the-device' }, 'e2e-wipe-bad-' + tag);
    const wipeRight = await dispatch({ type: 'wipe', confirm: deviceId }, 'e2e-wipe-ok-' + tag);
    const missing = await dispatchTo('11111111-1111-4111-8111-111111111111', { type: 'lock' }, 'e2e-missing-' + tag);

    const listRes = await fetch(api + '/v1/devices/' + deviceId + '/commands?page_size=100', { credentials: 'include', headers: { Accept: 'application/json' } });
    const list = await listRes.json();
    const ours = (list.commands || []).filter((c) =>
      c.status === 'queued' && (
        (c.payload && typeof c.payload.text === 'string' && c.payload.text.includes(tag)) ||
        (c.payload && typeof c.payload.name === 'string' && c.payload.name.includes(tag)) ||
        (wipeRight.payload && c.id === wipeRight.payload.id)
      ));
    const cancelStatuses = [];
    for (const command of ours) {
      const res = await fetch(api + '/v1/commands/' + command.id + '/cancel', { method: 'POST', credentials: 'include', headers: { Accept: 'application/json' } });
      cancelStatuses.push(res.status);
    }
    return { first, replay, conflict, wipeWrong, wipeRight, missing, cancelStatuses, listed: (list.commands || []).length };
  }, { api, deviceId, tag, message });

  check('new message = 201', result.first.status, 201);
  check('identical replay = 200', result.replay.status, 200);
  check('replay returns the original command', result.replay.payload && result.replay.payload.id, result.first.payload && result.first.payload.id);
  check('same key for another command = 409', result.conflict.status, 409);
  check('wipe with the wrong confirm = 400', result.wipeWrong.status, 400);
  check('wipe with the device id = 201', result.wipeRight.status, 201);
  check('an unknown device = 404', result.missing.status, 404);
  check('cleanup cancelled every queued probe', result.cancelStatuses.length > 0 && result.cancelStatuses.every((s) => s === 200), true);
  check('no page errors', pageErrors.length, 0);

  await browser.close();
  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})().catch((e) => { console.error(e); process.exit(1); });
