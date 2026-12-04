#!/usr/bin/env node
// End-to-end proof of Task 22 Remote View in headless Chrome against a live server.
// Expects an authenticated admin on dashboard (127.0.0.1:5173) and API (127.0.0.1:18781),
// plus either a live connected device (TC22) or CENDORYX_DEVICE_ID specified.
const { chromium } = require('playwright-core');

const dashboard = process.env.CENDORYX_DASHBOARD || 'http://127.0.0.1:5173';
const api = process.env.CENDORYX_API || 'http://127.0.0.1:18781';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const deviceId = process.env.CENDORYX_DEVICE_ID || 'fb4e3c36-e5dc-4c1f-b485-468146ec63da';
const totp = process.env.CENDORYX_TOTP || '';

let failures = 0;
function check(label, actual, expected) {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
}

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  await page.goto(`${dashboard}/?api=${api}#/devices/${deviceId}`, { waitUntil: 'domcontentloaded' });
  await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
  await page.locator('input[autocomplete="username"]').fill(email);
  await page.locator('input[autocomplete="current-password"]').fill(password);
  await page.getByRole('button', { name: 'Continue' }).click();
  if (totp) {
    await page.getByLabel('Authenticator code').fill(totp);
    await page.getByRole('button', { name: 'Verify code' }).click();
  }

  const remoteBtn = page.getByRole('button', { name: 'Remote view' });
  await remoteBtn.waitFor({ timeout: 20000 });
  check('Remote view button enabled for online device', await remoteBtn.isDisabled(), false);

  await remoteBtn.click();
  const dialog = page.getByRole('dialog');
  await dialog.getByText('Remote session active', { exact: true }).waitFor({ timeout: 10000 });
  check('Remote session active banner visible', await dialog.getByText('Remote session active', { exact: true }).count(), 1);

  // Wait for decoded frames on <canvas> (either H.264 WebCodecs or JPEG fallback).
  await page.waitForFunction(() => {
    const c = document.querySelector('div[role="dialog"] canvas');
    if (!c || c.width === 0 || c.height === 0) return false;
    return c.getAttribute('data-status') === 'live' && Number(c.getAttribute('data-frames') || '0') >= 3;
  }, null, { timeout: 45000 });

  const info = await page.evaluate(() => {
    const dlg = document.querySelector('div[role="dialog"]');
    const canvas = dlg?.querySelector('canvas');
    const ctx = canvas?.getContext('2d');
    let nonZeroPixels = false;
    if (canvas && ctx && canvas.width > 0 && canvas.height > 0) {
      const sample = ctx.getImageData(0, 0, Math.min(canvas.width, 200), Math.min(canvas.height, 200)).data;
      for (let i = 0; i < sample.length; i += 4) {
        if (sample[i] > 5 || sample[i + 1] > 5 || sample[i + 2] > 5) {
          nonZeroPixels = true;
          break;
        }
      }
    }
    return {
      text: dlg?.textContent || '',
      width: canvas?.width || 0,
      height: canvas?.height || 0,
      nonZeroPixels,
    };
  });
  console.log('stream info:', JSON.stringify(info));
  check('canvas dimensions populated', info.width > 0 && info.height > 0, true);
  check('canvas pixels non-blank', info.nonZeroPixels, true);

  await dialog.getByRole('button', { name: 'Stop' }).first().click();
  await dialog.waitFor({ state: 'detached', timeout: 10000 });
  check('modal closed cleanly on Stop', await page.getByRole('dialog').count(), 0);
  check('no page errors', pageErrors.length, 0);

  await browser.close();
  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})().catch((e) => { console.error(e); process.exit(1); });
