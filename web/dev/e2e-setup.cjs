#!/usr/bin/env node
// End-to-end proof of the first-run setup (pilot plan Task 5): from an EMPTY database the
// dashboard shows the setup wizard, refuses a wrong code, creates the organization, site,
// group and an owner with two-factor from the right code, then closes setup for good; the
// new admin signs in (password + authenticator code) and issues an enrollment token.
//
//   node dev/e2e-setup.cjs <path to setup-code.txt>
//
// Prerequisites: an API started from a bootstrap file on an empty database
// (server/dev/fresh-db.ps1), dashboard listener on 18791, CENDORYX_ALLOWED_ORIGINS
// containing http://localhost:5173; `pnpm dev` on 5173. A dev build also needs some
// CENDORYX_LICENSE_PUBLIC_KEY, or the license reads unavailable and no token can be issued.
const fs = require('node:fs');
const { chromium } = require('playwright-core');
const { totp } = require('./totp.cjs');
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18791';
const codeFile = process.argv[2];
const email = 'it.admin@sinarlogam.example';
const password = 'setup-e2e-password-123';
let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

(async () => {
  const code = fs.readFileSync(codeFile, 'utf8').trim();
  check('setup code file has a code', /^[A-Z2-7]{5}(-[A-Z2-7]{5}){3}$/.test(code), true);
  const status = await (await fetch(api + '/v1/setup')).json();
  check('server reports setup required', status.required, true);
  check('GET /v1/setup returns only {required:true}', Object.keys(status).join(','), 'required');
  const gated = await fetch(api + '/v1/devices');
  check('the API is gated before setup', gated.status, 503);

  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1280, height: 1000 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  const next = () => page.getByRole('button', { name: /^(Next|Finish setup)$/ }).click();
  try {
    await page.goto(`${dashboard}/?api=${api}`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: 'Setup code' }).waitFor({ timeout: 20000 });
    check('the dashboard opens the setup wizard', true, true);

    await page.getByLabel('Setup code').fill('AAAAA-BBBBB-CCCCC-DDDDD');
    const [badVerifyResp] = await Promise.all([
      page.waitForResponse((r) => r.url().endsWith('/v1/setup/verify') && r.request().method() === 'POST'),
      next(),
    ]);
    const badVerifyBody = await badVerifyResp.text();
    check('wrong code verify returns 403 without host/port', badVerifyResp.status() === 403 && !badVerifyBody.includes('suggested_agent_host'), true);
    await page.getByRole('alert').filter({ hasText: 'not valid' }).waitFor({ timeout: 10000 });
    check('a wrong code is refused', true, true);
    await page.getByLabel('Setup code').fill(code.toLowerCase().replace(/-/g, ' '));
    const [verifyResp] = await Promise.all([
      page.waitForResponse((r) => r.url().endsWith('/v1/setup/verify') && r.request().method() === 'POST'),
      next(),
    ]);
    const verified = await verifyResp.json();
    check('POST /v1/setup/verify returns agent_port after valid code', typeof verified.agent_port === 'number' && verified.agent_port > 0, true);
    check('POST /v1/setup/verify suggested_agent_host is never localhost', !(verified.suggested_agent_host || '').toLowerCase().includes('localhost'), true);

    await page.getByLabel('Organization name').fill('PT Sinar Logam E2E');
    await page.getByLabel('First site').fill('Cikarang');
    await page.getByLabel('Site time zone').fill('Asia/Jakarta');
    await page.getByLabel('First device group').fill('Gudang Scanner');
    await next();

    await page.getByLabel('Your name').fill('IT Admin');
    await page.getByLabel('Email (sign-in)').fill(email);
    await page.getByLabel('Password', { exact: true }).fill(password);
    await page.getByLabel('Repeat the password').fill(password);
    await page.getByLabel('Turn on two-factor sign-in now').check();
    const secret = (await page.getByTestId('setup-totp-secret').innerText({ timeout: 10000 })).trim();
    // A code from five minutes ago is refused here, on the admin step.
    await page.getByLabel('Current 6-digit code').fill(totp(secret, Date.now() - 300000));
    await next();
    await page.getByRole('alert').filter({ hasText: 'does not match' }).waitFor({ timeout: 10000 });
    check('a wrong authenticator code stays on the admin step', await page.getByLabel('Your name').inputValue(), 'IT Admin');
    await page.getByLabel('Current 6-digit code').fill(totp(secret));
    await next();

    check('dashboard URL prefilled', await page.getByLabel('Dashboard URL').inputValue(), dashboard);
    const prefilledAgentHost = await page.getByLabel('Device address (host:port)').inputValue();
    check('agent host prefilled from POST /v1/setup/verify (never localhost)', prefilledAgentHost, verified.suggested_agent_host || '');
    await page.getByLabel('Device address (host:port)').fill('localhost:8443');
    await next();
    await page.getByRole('alert').filter({ hasText: /localhost|127\.0\.0\.1/i }).waitFor({ timeout: 5000 });
    check('wizard rejects localhost agent_host', true, true);
    await page.getByLabel('Device address (host:port)').fill('127.0.0.1:8443');
    await next();
    await page.getByRole('alert').filter({ hasText: /localhost|127\.0\.0\.1/i }).waitFor({ timeout: 5000 });
    check('wizard rejects 127.0.0.1 agent_host', true, true);
    await page.getByLabel('Dashboard URL').fill('https://mdm.sinarlogam.example');
    await page.getByLabel('Device address (host:port)').fill('mdm-agent.sinarlogam.example:8443');
    await next();
    await page.getByText('PT Sinar Logam E2E').waitFor({ timeout: 10000 });
    // The code runs out before Finish: send a stale one once, the way a slow reader would.
    await page.route('**/v1/setup/complete', (route) => route.continue({
      postData: JSON.stringify({ ...route.request().postDataJSON(), totp_code: totp(secret, Date.now() - 300000) }),
    }), { times: 1 });
    await next(); // Finish setup
    await page.getByRole('alert').filter({ hasText: 'does not match' }).waitFor({ timeout: 10000 });
    check('an expired code keeps the other answers', await page.getByText('PT Sinar Logam E2E').isVisible(), true);
    await page.getByLabel('Current 6-digit code').fill(totp(secret));
    await next();
    await page.getByText('Setup is complete and closed', { exact: false }).waitFor({ timeout: 30000 });
    check('setup completed', true, true);

    // --- closed for good ---------------------------------------------------------------------
    const after = await (await fetch(api + '/v1/setup')).json();
    check('setup no longer required', after.required, false);
    check('setup hides suggested_agent_host and ports once complete', 'suggested_agent_host' in after || 'agent_port' in after || 'dashboard_port' in after, false);
    const again = await fetch(api + '/v1/setup/complete', {
      method: 'POST', headers: { 'Content-Type': 'application/json', Origin: dashboard },
      body: JSON.stringify({ code, organization: 'X', site_name: 'X', time_zone: 'Asia/Jakarta', group_name: 'X', admin_name: 'X', admin_email: 'x@example.com', password: 'another-password-1' }),
    });
    check('setup cannot run twice', again.status, 410);
    // With a copy of a remote server's file (CENDORYX_SETUP_CODE_COPY=1) the caller checks
    // the original on that server instead.
    if (!process.env.CENDORYX_SETUP_CODE_COPY) check('the setup code file is removed', fs.existsSync(codeFile), false);

    // --- sign in as the new owner and issue a token ------------------------------------------
    await page.getByRole('button', { name: 'Go to sign-in' }).click();
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    check('sign-in email prefilled', await page.locator('input[autocomplete="username"]').inputValue(), email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByLabel('Authenticator code').fill(totp(secret));
    await page.getByRole('button', { name: 'Verify code' }).click();
    await page.waitForTimeout(1500);
    await page.goto(`${dashboard}/?api=${api}#/enrollment`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('enroll-advanced-from-start').locator('summary').first().click();
    await page.getByRole('button', { name: 'Issue token' }).click({ timeout: 20000 });
    await page.getByTestId('qr-not-ready-badge').waitFor({ timeout: 10000 });
    await page.getByTestId('qr-not-ready-warning').waitFor({ timeout: 10000 });
    await page.getByTestId('enrollment-qr-blocked').waitFor({ timeout: 10000 });
    check('QR svg not rendered before APK upload', await page.getByRole('img', { name: 'QR code' }).count(), 0);
    check('print sheet not rendered before APK upload', await page.locator('#enrollment-print-sheet').count(), 0);
    check('no ready banner alongside warning', await page.getByText('This QR provisions a factory-reset device', { exact: false }).count(), 0);
    check('copy payload disabled while QR not ready', await page.getByRole('button', { name: 'Copy provisioning payload' }).isDisabled(), true);
    check('print button hidden while QR not ready', await page.getByRole('button', { name: 'Print enrollment QR sheet' }).count(), 0);
    await page.getByText('QR payload (JSON)').waitFor({ timeout: 20000 });
    await page.getByText('QR payload (JSON)').click();
    const payload = JSON.parse(await page.locator('details pre').last().innerText());
    const extras = payload['android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE'];
    check('token issued for the new group', (extras.token || '').length > 30, true);
    check('the token names the device address from setup', extras.server, 'https://mdm-agent.sinarlogam.example:8443');
    check('the token carries the managed pin', (extras.server_spki_pins || '').length > 40, true);
    const me = await page.evaluate(async (base) => (await fetch(base + '/v1/auth/me', { credentials: 'include' })).json(), api);
    check('the new admin is owner', me.admin.role, 'owner');
    check('the new admin is instance admin', me.admin.instance_admin, true);
  } catch (e) {
    console.error('aborted: ' + (e && e.message ? e.message : e));
    if (process.env.CENDORYX_E2E_SHOT) await page.screenshot({ path: process.env.CENDORYX_E2E_SHOT, fullPage: true }).catch(() => {});
    failures++;
  } finally {
    check('no page errors', pageErrors.length, 0);
    await browser.close();
    console.log(`failures: ${failures}`);
    process.exit(failures ? 1 : 0);
  }
})();
