#!/usr/bin/env node
// End-to-end proof of the admin actions added for go-live (Stage 4): searching the live
// device list, cancelling a queued command from the device screen, deactivating and
// deleting an operator, and the retire card on the device screen (shown, not used: the
// retire itself is covered by the server tests and would take a seed device out).
//
//   node dev/e2e-live-admin.cjs [totp-code]
//
// Prerequisites (this script starts no servers): an authenticated API on 18778 with
// CENDORYX_ALLOWED_ORIGINS=http://localhost:5173, `pnpm dev` on 5173, and the dev seed.
// The TOTP code is only needed when the admin has two-factor enabled.
const { chromium } = require('playwright-core');
const code = process.argv[2] || process.env.CENDORYX_TOTP || '';
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18778';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const tag = 'E2E-' + Date.now().toString(36).toUpperCase();
let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};
(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('dialog', (d) => d.accept());
  // In-page fetch with the session cookie: the same origin rules the dashboard follows.
  const call = (method, path, body) => page.evaluate(async ({ base, method, path, body }) => {
    const headers = { Accept: 'application/json' };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    if (method === 'POST' && path.endsWith('/commands')) headers['Idempotency-Key'] = crypto.randomUUID();
    const res = await fetch(base + path, { method, credentials: 'include', headers, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await res.text();
    let json = null;
    try { json = text ? JSON.parse(text) : null } catch { /* not json */ }
    return { status: res.status, json };
  }, { base: api, method, path, body });

  try {
    await page.goto(`${dashboard}/?api=${api}#/devices`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    if (code) {
      await page.getByLabel('Authenticator code').fill(code);
      await page.getByRole('button', { name: 'Verify code' }).click();
    }
    await page.getByText('Live read API', { exact: true }).first().waitFor({ timeout: 20000 });

    // --- device search ------------------------------------------------------------------
    const all = await call('GET', '/v1/devices?page_size=100');
    const target = (all.json.devices || []).find((d) => d.serial_number)
    if (!target) throw new Error('no device with a serial in the dev tenant');
    await page.getByLabel('Search serial, model or ID').fill(target.serial_number);
    await page.waitForTimeout(1200);
    const rows = await page.locator('tbody tr').filter({ hasText: target.serial_number }).count();
    check('search shows the device', rows >= 1, true);
    const others = await page.locator('tbody tr').count();
    check('search narrows the list', others <= 3, true);

    // --- cancel a queued command from the device screen ------------------------------------
    const queued = await call('POST', `/v1/devices/${target.id}/commands`, { type: 'lock' });
    check('a lock was queued for the probe', queued.status, 201);
    await page.goto(`${dashboard}/?api=${api}#/devices/${target.id}`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Send a command', { exact: true }).waitFor({ timeout: 20000 });
    const cancelButton = page.getByRole('button', { name: 'Cancel', exact: true }).first();
    await cancelButton.waitFor({ timeout: 15000 });
    await cancelButton.click();
    await page.getByText('cancelled before the device picked it up', { exact: false }).first().waitFor({ timeout: 15000 });
    const list = await call('GET', `/v1/devices/${target.id}/commands?page_size=20`);
    const row = (list.json.commands || []).find((c) => c.id === queued.json.id);
    check('the queued lock is now cancelled', row && row.status, 'cancelled');
    check('the retire card is offered to the owner', await page.getByText('Retire device', { exact: true }).count() >= 1, true);

    // --- operator deactivate + delete -----------------------------------------------------
    const sites = await call('GET', '/v1/sites');
    const siteId = sites.json.sites[0].id;
    const created = await call('POST', '/v1/operators', { site_id: siteId, employee_id: tag, name: 'E2E Probe ' + tag });
    check('a probe operator was created', created.status, 201);
    await page.goto(`${dashboard}/?api=${api}#/operators`, { waitUntil: 'domcontentloaded' });
    const li = page.locator('li').filter({ hasText: tag });
    await li.waitFor({ timeout: 20000 });
    await li.getByRole('button', { name: 'Deactivate' }).click();
    await page.getByText('can no longer check in', { exact: false }).first().waitFor({ timeout: 15000 });
    const afterDeactivate = await call('GET', '/v1/operators');
    const op = (afterDeactivate.json.operators || []).find((o) => o.employee_id === tag);
    check('the operator is inactive on the server', op && op.active, false);
    await li.getByRole('button', { name: 'Delete E2E Probe ' + tag }).click();
    await page.getByText('E2E Probe ' + tag + ' deleted', { exact: false }).first().waitFor({ timeout: 15000 });
    const afterDelete = await call('GET', '/v1/operators');
    check('the operator is gone on the server', (afterDelete.json.operators || []).some((o) => o.employee_id === tag), false);
  } catch (e) {
    console.error('aborted: ' + (e && e.message ? e.message : e));
    failures++;
  } finally {
    check('no page errors', pageErrors.length, 0);
    await browser.close();
    console.log(`failures: ${failures}`);
    process.exit(failures ? 1 : 0);
  }
})();
