#!/usr/bin/env node
// End-to-end proof for the live web-filter panel: a published policy's `web_filter`
// rule is mirrored on the Web filter page.
//
//   node dev/e2e-webfilter-live.cjs <totp-code>
//
// Env (set by server/dev/e2e-webfilter-live.ps1, which owns the fixtures):
//   CENDORYX_WF_POLICY  disposable policy name that carries the web_filter rule
//   CENDORYX_WF_DOMAIN  the domain inside the rule
//   CENDORYX_WF_GROUP   the group the policy targets (shown as the rule's scope)
const { chromium } = require('playwright-core');

const code = process.argv[2] || process.env.CENDORYX_TOTP;
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18778';
const policyName = process.env.CENDORYX_WF_POLICY || '';
const domain = process.env.CENDORYX_WF_DOMAIN || '';
const groupName = process.env.CENDORYX_WF_GROUP || '';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';

let failures = 0;
const check = (label, actual, expectedValue) => {
  const ok = String(actual) === String(expectedValue);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expectedValue})`}`);
  if (!ok) failures++;
};

(async () => {
  if (!code) { console.error('usage: node dev/e2e-webfilter-live.cjs <totp-code>'); process.exit(2); }
  if (!policyName || !domain) { console.error('set CENDORYX_WF_POLICY and CENDORYX_WF_DOMAIN'); process.exit(2); }
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  try {
    await page.goto(`${dashboard}/?api=${api}#/web-filter`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByLabel('Authenticator code').fill(code);
    await page.getByRole('button', { name: 'Verify code' }).click();

    // The live panel only renders for an authenticated API session (devices.read).
    await page.getByText('Active web filter rules', { exact: true }).first().waitFor({ timeout: 20000 });
    check('live panel visible', await page.getByText('Active web filter rules', { exact: true }).count() >= 1, true);

    // The published rule must appear with its mode and scope; the panel re-fetches on load,
    // so poll briefly rather than racing the detail requests.
    let seen = 0;
    for (let i = 0; i < 30 && !seen; i++) {
      seen = await page.getByText(domain, { exact: false }).count();
      if (!seen) await page.waitForTimeout(1000);
    }
    check('published domain mirrored', seen >= 1, true);
    check('blocklist mode labelled', await page.getByText('Blocked', { exact: true }).count() >= 1, true);
    if (groupName) check('scope shows the group', await page.getByText(groupName, { exact: false }).count() >= 1, true);

    // Clean Customer Mode (P4): no mock banner, mock Add rule button, or mock category/bypass panels.
    const banner = await page.getByText('Nothing is enforced on a device until', { exact: false }).count();
    check('stale banner text gone', banner, 0);
    check('mock Add rule button gone', await page.getByRole('button', { name: 'Add rule' }).count(), 0);
    check('mock bypass card gone', await page.getByText('Bypass protection', { exact: true }).count(), 0);

    check('no page errors', pageErrors.length, 0);
  } finally {
    await browser.close();
  }
  console.log(`failures: ${failures}`);
  process.exit(failures > 0 ? 1 : 0);
})();
