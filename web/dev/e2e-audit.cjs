#!/usr/bin/env node
// End-to-end proof of the audit loop: a write creates a trace, and the trace is readable
// through the dashboard (ADR 0026).
//
//   node dev/e2e-audit.cjs <totp-code>
//
// Same prerequisites as dev/e2e-login.cjs: authenticated API on 18778 with
// CENDORYX_ALLOWED_ORIGINS=http://localhost:5173, and `pnpm dev` on 5173. The seed must
// leave at least one open alert (go run ./cmd/seed does).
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
  if (!hasTotpInput(code)) { console.error('usage: node dev/e2e-audit.cjs <totp-code>   (or set CENDORYX_TOTP_SECRET)'); process.exit(2); }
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

  // 1. A write: acknowledge one open alert, which must leave a trace.
  const ack = page.getByRole('button', { name: 'Acknowledge', exact: true }).first();
  await ack.waitFor({ timeout: 20000 });
  await ack.click();
  await page.waitForTimeout(1500);
  check('acknowledge succeeded', await page.getByText('Alert acknowledged', { exact: true }).count() >= 1, true);

  // 2. The trace: the audit page reads it back from /v1/audit-events.
  await page.goto(`${dashboard}/?api=${api}#/audit`, { waitUntil: 'domcontentloaded' });
  await page.getByText('Cannot be edited', { exact: true }).first().waitFor({ timeout: 20000 });
  const rows = page.getByText(/acknowledged the alert/);
  // The trail list loads async after the page chrome; wait for it like every other read.
  await rows.first().waitFor({ timeout: 20000 }).catch(() => {});
  check('the acknowledge is in the trail', await rows.count() >= 1, true);
  // The raw code and address sit in the collapsed details of each row.
  check('the actor is recorded', (await page.locator('body').textContent()).includes(email), true);
  check('no page errors', pageErrors.length, 0);

  await browser.close();
  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
