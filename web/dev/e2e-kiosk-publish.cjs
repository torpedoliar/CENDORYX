#!/usr/bin/env node
// End-to-end proof for T13.b: the kiosk builder writes its allowlist into a live policy.
//
//   node dev/e2e-kiosk-publish.cjs <totp-code>
//
// Prerequisites (same as the other dev/e2e-*.cjs scripts):
//   server: authenticated API on 18778 with CENDORYX_ALLOWED_ORIGINS=http://localhost:5173
//   web:    pnpm dev on 5173
// The caller creates a disposable group+policy first (name in CENDORYX_KIOSK_POLICY) so the
// publish can never reach a device-bearing group, and removes it afterwards.
const { chromium } = require('playwright-core');

const code = process.argv[2] || process.env.CENDORYX_TOTP;
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18778';
const policyName = process.env.CENDORYX_KIOSK_POLICY || '';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
// The default profile in the builder (k-wh) pins these catalog packages.
const expected = [
  'com.sli.wms', 'com.sli.wms.putaway', 'com.sli.wms.count', 'com.sli.wms.transfer',
  'com.sli.print', 'com.sli.wms.lookup', 'com.sli.k3',
];

let failures = 0;
const check = (label, actual, expectedValue) => {
  const ok = String(actual) === String(expectedValue);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expectedValue})`}`);
  if (!ok) failures++;
};

(async () => {
  if (!code) { console.error('usage: node dev/e2e-kiosk-publish.cjs <totp-code>'); process.exit(2); }
  if (!policyName) { console.error('set CENDORYX_KIOSK_POLICY to the disposable policy name'); process.exit(2); }
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  // Same-origin fetch from inside the page shares the session cookie.
  const apiFetch = (path, init = {}) => page.evaluate(async ({ p, i }) => {
    const res = await fetch(p, { credentials: 'include', ...i, headers: { Accept: 'application/json', ...(i.headers || {}) } });
    return { status: res.status, body: await res.text() };
  }, { p: api + path, i: init });

  let policyId = '';
  let originalRules = null;

  try {
    await page.goto(`${dashboard}/?api=${api}#/kiosk`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByLabel('Authenticator code').fill(code);
    await page.getByRole('button', { name: 'Verify code' }).click();

    // The live panel only renders for an authenticated API session holding policies.write.
    await page.getByText('Publish to a live policy', { exact: true }).first().waitFor({ timeout: 20000 });
    check('live publish panel visible', await page.getByText('Publish to a live policy', { exact: true }).count() >= 1, true);

    // Pick the disposable policy by its visible name, then snapshot its rules for restore.
    const select = page.getByLabel('Policy', { exact: true });
    await select.waitFor({ timeout: 15000 });
    const options = await select.locator('option').evaluateAll((els) => els.map((e) => ({ value: e.value, label: e.textContent })));
    const target = options.find((o) => o.label === policyName);
    check('disposable policy listed', Boolean(target), true);
    if (!target) return;
    policyId = target.value;
    await select.selectOption(policyId);
    const before = JSON.parse((await apiFetch(`/v1/policies/${policyId}`)).body);
    const draftV = before.versions.find((v) => v.state === 'draft');
    const pubs = before.versions.filter((v) => v.state !== 'draft').sort((a, b) => b.version_number - a.version_number);
    originalRules = (draftV || pubs[0] || {}).rules || {};

    await page.getByRole('button', { name: 'Publish to policy' }).click();
    await page.getByText(/Published policy v\d+\./).first().waitFor({ timeout: 20000 });

    const after = JSON.parse((await apiFetch(`/v1/policies/${policyId}`)).body);
    const newest = after.versions.filter((v) => v.state !== 'draft').sort((a, b) => b.version_number - a.version_number)[0];
    const allow = newest?.rules?.kiosk?.allowlist;
    check('published version carries the kiosk allowlist', JSON.stringify(allow), JSON.stringify(expected));
    check('existing rules preserved', JSON.stringify(newest?.rules?.camera), JSON.stringify({ disabled: true }));
    check('the page reported the new version', await page.getByText(/Live policy version: v\d+/).count(), 1);

    // T13.c: the Reports page renders a fleet chart from the devices API, not a sample.
    const list = JSON.parse((await apiFetch('/v1/devices?page_size=100')).body);
    await page.goto(`${dashboard}/?api=${api}#/reports`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Live fleet snapshot', { exact: true }).first().waitFor({ timeout: 20000 });
    const countText = String(list.devices.length);
    let shown = false;
    for (let i = 0; i < 30; i++) {
      shown = (await page.getByText(new RegExp('^' + countText + '$')).count()) > 0;
      if (shown) break;
      await page.waitForTimeout(500);
    }
    check('fleet chart shows the API device count', shown, true);
    check('fleet chart is not the sample banner', await page.getByText('Live fleet snapshot', { exact: true }).count(), 1);

    // T13.a: the settings card reads and writes the server row.
    await page.goto(`${dashboard}/?api=${api}#/settings`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Server settings (live)', { exact: true }).first().waitFor({ timeout: 20000 });
    const beforeSettings = JSON.parse((await apiFetch('/v1/settings')).body);
    try {
      await page.locator('input[aria-label="Offline threshold (minutes)"]').fill('25');
      await page.getByRole('radiogroup', { name: 'Alert email' }).getByRole('radio', { name: 'Custom' }).click();
      await page.locator('input[aria-label="Alert email"]').fill('ops-e2e@example.test');
      await page.getByRole('button', { name: 'Save to server', exact: true }).click();
      await page.getByText('Settings saved.', { exact: true }).first().waitFor({ timeout: 20000 });
      const afterSettings = JSON.parse((await apiFetch('/v1/settings')).body);
      check('settings persisted the threshold', afterSettings.offline_threshold_minutes, 25);
      check('settings persisted the alert email', afterSettings.alert_email_to, 'ops-e2e@example.test');
    } finally {
      await apiFetch('/v1/settings', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          offline_threshold_minutes: beforeSettings.offline_threshold_minutes,
          alert_email_to: beforeSettings.alert_email_to,
          alert_telegram_chat_id: beforeSettings.alert_telegram_chat_id,
        }),
      });
    }
    check('no page errors', pageErrors.length, 0);
  } finally {
    // Restore the policy's original rules so the dev tenant is left as found.
    if (policyId && originalRules) {
      try {
        const cur = JSON.parse((await apiFetch(`/v1/policies/${policyId}`)).body);
        const saved = await apiFetch(`/v1/policies/${policyId}/draft`, {
          method: 'PUT', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ revision: cur.revision, rules: originalRules }),
        });
        if (saved.status === 200) {
          const s = JSON.parse(saved.body);
          await apiFetch(`/v1/policies/${policyId}/publish`, {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ revision: s.revision }),
          });
        }
      } catch (e) {
        console.log('warning: could not restore the probe policy:', String(e));
      }
    }
    await browser.close();
  }
  console.log(`failures: ${failures}`);
  process.exit(failures > 0 ? 1 : 0);
})();