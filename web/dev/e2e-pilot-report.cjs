#!/usr/bin/env node
// End-to-end verification of Task 26: Pilot Report & Phase Gate checklist on /reports.
//   node dev/e2e-pilot-report.cjs
const { chromium } = require('playwright-core');

const dashboard = process.env.CENDORYX_DASHBOARD || 'http://127.0.0.1:18781';
const api = process.env.CENDORYX_API || dashboard;
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';

let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1100 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  try {
    await page.goto(`${dashboard}/?api=${encodeURIComponent(api)}#/reports`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();

    const panel = page.getByTestId('pilot-report-panel');
    await panel.waitFor({ timeout: 20000 });
    await page.getByTestId('pilot-online').waitFor({ timeout: 20000 });

    const today = new Date().toISOString().slice(0, 10);
    const weekAgo = new Date(Date.now() - 6 * 86_400_000).toISOString().slice(0, 10);
    const apiData = await page.evaluate(async ({ base, from, to }) => {
      const r = await fetch(`${base}/v1/reports/pilot?from=${from}&to=${to}`, { credentials: 'include' });
      return { status: r.status, json: await r.json() };
    }, { base: api, from: weekAgo, to: today });

    check('pilot endpoint status', apiData.status, 200);
    check('active devices card has live count',
      (await page.getByTestId('pilot-online').innerText()).includes(`${apiData.json.online_devices} / ${apiData.json.active_devices}`),
      true);
    check('command p95 card shows sample count',
      (await page.getByTestId('pilot-command-p95').innerText()).includes(`${apiData.json.command_samples}`),
      true);
    check('checkin card shows sample count',
      (await page.getByTestId('pilot-checkin').innerText()).includes(`${apiData.json.checkin_samples}`),
      true);
    check('manual resets card matches DB',
      (await page.getByTestId('pilot-resets').innerText()).includes(String(apiData.json.manual_resets)),
      true);
    check('remote card matches DB',
      (await page.getByTestId('pilot-remote').innerText()).includes(`${apiData.json.remote_connected} / ${apiData.json.remote_total}`),
      true);

    const checklist = page.getByTestId('pilot-gate-checklist');
    check('phase gate shows 4 stages',
      (await checklist.getByText('Phase 0', { exact: false }).count()) >= 1 &&
      (await checklist.getByText('Phase 3', { exact: false }).count()) >= 1,
      true);

    const cb = checklist.locator('input[type="checkbox"]');
    await cb.check();
    check('restore confirmation checkbox checked', await cb.isChecked(), true);
    check('no page errors', pageErrors.length, 0);
  } finally {
    await browser.close();
  }

  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
