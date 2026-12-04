#!/usr/bin/env node
// End-to-end check of the first write operation through the dashboard (ADR 0024).
//
//   node dev/e2e-alerts.cjs <totp-code>   # totp: server/totp.exe -secret <BASE32>
//
// Prerequisites are the same two terminals as dev/e2e-login.cjs: an authenticated API on
// localhost:18778 (CENDORYX_ALLOWED_ORIGINS=http://localhost:5173) and `pnpm dev` on 5173.
// It asserts that acknowledging an alert removes its button, shows the confirmation, and
// survives a full reload (the write goes to the server, not the browser).
const { chromium } = require('playwright-core');
const { hasTotpInput, resolveTotpCode } = require('./totp.cjs');

const code = process.argv[2];
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18778';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';

let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

(async () => {
  if (!hasTotpInput(code)) { console.error('usage: node dev/e2e-alerts.cjs <totp-code>   (or set CENDORYX_TOTP_SECRET)'); process.exit(2); }
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  await page.goto(`${dashboard}/?api=${api}#/alerts`, { waitUntil: 'domcontentloaded' });
  await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
  await page.locator('input[autocomplete="username"]').fill(email);
  await page.locator('input[autocomplete="current-password"]').fill(password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByLabel('Authenticator code').fill(resolveTotpCode(code));
  await page.getByRole('button', { name: 'Verify code' }).click();
  await page.getByRole('button', { name: 'Acknowledge', exact: true }).first().waitFor({ timeout: 20000 });

  const openButtons = () => page.getByRole('button', { name: 'Acknowledge', exact: true }).count();
  const before = await openButtons();
  check('at least one open alert', before >= 1, true);

  await page.getByRole('button', { name: 'Acknowledge', exact: true }).first().click();
  await page.waitForTimeout(1500);
  const after = await openButtons();
  check('open alerts decreased by one', after, before - 1);
  check('confirmation shown', await page.getByText('Alert acknowledged', { exact: true }).count() >= 1, true);

  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.getByRole('button', { name: 'Acknowledge', exact: true }).first().waitFor({ timeout: 20000 }).catch(() => {});
  check('acknowledge persisted across reload', await openButtons(), after);
  check('no page errors', pageErrors.length, 0);

  await browser.close();
  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
