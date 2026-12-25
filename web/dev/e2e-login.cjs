#!/usr/bin/env node
// End-to-end check of the real sign-in path (ADR 0022).
//
//   pwsh:  node dev/e2e-login.cjs (Get-Content ..\server\totp-code.txt)   # or paste a code
//
// Prerequisites, in two terminals:
//   server: docker compose up -d; go run ./cmd/seed; CENDORYX_AUTH_ENABLED=1 \
//           CENDORYX_LISTEN_ADDR=localhost:18778 \
//           CENDORYX_ALLOWED_ORIGINS=http://localhost:5173 go run ./cmd/cendoryx
//   web:    pnpm dev
// The admin must be instance admin (System health), which the seed does not set:
//   UPDATE admin_user SET instance_admin = true WHERE email = 'owner@sinarlogam.example';
//
// The dashboard and the API must share the host (localhost on both sides) because the
// session cookie is SameSite=Strict, and the API must list the dashboard origin.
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
  if (!hasTotpInput(code)) {
    console.error('usage: node dev/e2e-login.cjs <totp-code>   (or set CENDORYX_TOTP_SECRET)');
    process.exit(2);
  }
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  const signInForm = async (otp) => {
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByLabel('Authenticator code').fill(otp);
    await page.getByRole('button', { name: 'Verify code' }).click();
  };

  await page.goto(`${dashboard}/?api=${api}#/devices`, { waitUntil: 'domcontentloaded' });
  await page.getByText('Masuk ke Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
  check('initial load without localStorage defaults to Indonesian', await page.evaluate(() => document.documentElement.lang), 'id');
  const toggle = page.getByTestId('language-toggle');
  await toggle.waitFor({ timeout: 10000 });
  await toggle.getByRole('radio', { name: 'EN', exact: true }).click();
  await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 10000 });
  check('LanguageToggle switches LoginPage to English', await page.evaluate(() => localStorage.getItem('cendoryx.lang') + ':' + document.documentElement.lang), 'en:en');

  await signInForm('000000');
  // Every wait here is a bounded waitFor on the state being asserted: a fixed sleep plus
  // count() raced the API under CI load (observed once as a one-off failure), the same
  // class as the command-list flake.
  await page.getByText('Email, password, or code is wrong.', { exact: true }).first().waitFor({ timeout: 15000 });
  check('wrong code refused', await page.getByText('Email, password, or code is wrong.', { exact: true }).count(), 1);
  check('still on the sign-in page', await page.getByText('Sign in to Cendoryx', { exact: false }).count() >= 1, true);

  await page.getByLabel('Authenticator code').fill(resolveTotpCode(code));
  await page.getByRole('button', { name: 'Verify code' }).click();
  await page.getByText('Devices', { exact: true }).first().waitFor({ timeout: 15000 });
  check('signed in', await page.getByText('Devices', { exact: true }).count() >= 1, true);
  await page.locator('table tbody tr').first().waitFor({ timeout: 15000 });
  check('live rows', await page.locator('table tbody tr').count(), 5);
  check('devices hides technical session badge', await page.getByText('Authenticated', { exact: true }).count(), 0);
  check('tenant comes from the session', await page.getByText('Organization from session', { exact: true }).count(), 1);
  check('seat meter hidden in session mode', await page.getByText('Seats', { exact: true }).count(), 0);
  check('tenant name from the API', await page.getByText('Demo Tenant A', { exact: true }).count(), 1);
  check('site name resolved', await page.getByText('Cikarang Plant', { exact: true }).count() >= 1, true);
  check('group name resolved', await page.getByText('Warehouse Scanners', { exact: true }).count() >= 1, true);

  await page.getByRole('link', { name: 'Settings' }).first().click();
  await page.getByRole('link', { name: 'System health' }).first().click();
  await page.getByText('Authenticated', { exact: true }).first().waitFor({ timeout: 15000 });
  check('session mode badge shown in System health', await page.getByText('Authenticated', { exact: true }).count(), 1);
  await page.getByRole('link', { name: 'Devices' }).first().click();

  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.locator('table tbody tr').first().waitFor({ timeout: 15000 });
  check('session survives a reload', await page.locator('table tbody tr').count(), 5);

  await page.getByRole('button', { name: 'Sign out' }).click();
  await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 15000 });
  check('sign out returns to the sign-in page', await page.getByText('Sign in to Cendoryx', { exact: false }).count() >= 1, true);
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 15000 });
  check('session stays revoked after reload', await page.getByText('Sign in to Cendoryx', { exact: false }).count() >= 1, true);

  check('no page errors', pageErrors.length, 0);
  await browser.close();
  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
