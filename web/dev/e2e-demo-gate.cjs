#!/usr/bin/env node
// End-to-end check of the demonstration gate in the standalone build.
//
//   pnpm build:file ; node dev/e2e-demo-gate.cjs
//
// No server and no API base: opening the single-file build must start signed in with
// sample data, and signing out must return to the sign-in page **with the demo notice**
// (not the one that promises a real API call).
const { pathToFileURL } = require('node:url');
const path = require('node:path');
const { chromium } = require('playwright-core');

let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

(async () => {
  const mockup = pathToFileURL(path.resolve(__dirname, '../dist-file/index.html')).href;
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  await page.goto(mockup + '#/devices', { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(1500);
  check('starts signed in (Indonesian default)', await page.getByRole('button', { name: 'Keluar (demo)' }).count(), 1);
  check('initial document lang is id', await page.evaluate(() => document.documentElement.lang), 'id');
  check('sample rows render', await page.locator('[role="row"]').count() > 0, true);

  await page.getByRole('button', { name: 'Keluar (demo)' }).click();
  await page.waitForTimeout(900);
  check('sign out shows the sign-in page (id)', await page.getByText('Masuk ke Cendoryx', { exact: false }).count() >= 1, true);
  await page.getByTestId('language-toggle').getByRole('radio', { name: 'EN', exact: true }).click();
  await page.waitForTimeout(300);
  check('LanguageToggle switches to English', await page.getByText('Sign in to Cendoryx', { exact: false }).count() >= 1, true);
  check('demo notice', await page.getByText('Interactive frontend demo only', { exact: false }).count(), 1);
  check('no live notice', await page.getByText('This form posts to the API', { exact: false }).count(), 0);

  await page.locator('input[autocomplete="username"]').fill('demo@example.com');
  await page.locator('input[autocomplete="current-password"]').fill('demo-password');
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByLabel('Authenticator code').fill('123456');
  await page.getByRole('button', { name: 'Verify code' }).click();
  await page.waitForTimeout(1200);
  check('demo sign-in returns to the app', await page.getByRole('button', { name: 'Sign out (demo)' }).count(), 1);
  check('no page errors', pageErrors.length, 0);

  await browser.close();
  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
