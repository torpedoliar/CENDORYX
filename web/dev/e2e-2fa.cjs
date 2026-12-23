#!/usr/bin/env node
// End-to-end proof for opt-in 2FA (ADR 0051): password-only sign-in, self-service enable
// (password → secret/QR → one code), the forced sign-out, sign-in WITH the code, then
// self-service disable and a password-only sign-in again. Leaves the account with 2FA off.
//
//   node dev/e2e-2fa.cjs <password>
// Env: CENDORYX_DASHBOARD (default http://localhost:8902), CENDORYX_API (http://localhost:18780),
//      CENDORYX_ADMIN_EMAIL (owner@sinarlogam.example)
// NOTE: dashboard and API must share the HOST (localhost), differing only in port — the
// session cookie is SameSite=Strict, so mixing localhost and 127.0.0.1 silently 401s.
const { chromium } = require('playwright-core');
const crypto = require('crypto');

const password = process.argv[2] || process.env.CENDORYX_ADMIN_PASSWORD;
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:8902';
const api = process.env.CENDORYX_API || 'http://localhost:18780';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';

let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

// Standard RFC 6238 TOTP (SHA-1, 6 digits, 30 s) over a base32 secret.
function totp(b32) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const c of b32.replace(/=+$/, '').toUpperCase()) {
    const idx = alphabet.indexOf(c);
    if (idx < 0) continue;
    bits += idx.toString(2).padStart(5, '0');
  }
  const key = Buffer.from(Array.from({ length: Math.floor(bits.length / 8) }, (_, i) => parseInt(bits.slice(i * 8, i * 8 + 8), 2)));
  const buf = Buffer.alloc(8);
  buf.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 1000 / 30)));
  const h = crypto.createHmac('sha1', key).update(buf).digest();
  const off = h[h.length - 1] & 0xf;
  const code = (((h[off] & 0x7f) << 24) | (h[off + 1] << 16) | (h[off + 2] << 8) | h[off + 3]) % 1_000_000;
  return String(code).padStart(6, '0');
}

(async () => {
  if (!password) { console.error('usage: node dev/e2e-2fa.cjs <password>'); process.exit(2); }
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1280, height: 950 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const errs = []; page.on('pageerror', (e) => errs.push(String(e)));

  const signIn = async (code) => {
    await page.locator('input[autocomplete="username"]').first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    if (code) {
      await page.locator('input[autocomplete="one-time-code"]').fill(code);
      await page.getByRole('button', { name: 'Verify code' }).click();
    }
    await page.waitForTimeout(3500);
  };

  try {
    // 1. Password-only sign-in (2FA off).
    await page.goto(`${dashboard}/?api=${api}#/organization`, { waitUntil: 'domcontentloaded' });
    await signIn();
    check('password-only sign-in reaches settings', await page.getByText('Two-factor authentication', { exact: true }).count(), 1);
    check('2FA starts disabled', await page.getByText('Disabled', { exact: true }).count(), 1);

    // 2. Enable: password → secret → one code from the secret.
    await page.getByRole('button', { name: 'Enable 2FA' }).click();
    await page.locator('input[type="password"][autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Next' }).click();
    const secretText = await page.getByRole('dialog').locator('p.font-mono').first().innerText();
    const secret = secretText.trim();
    check('begin returned a secret', secret.length >= 16, true);
    // The password field is cleared after the first step, so confirming asks for it again.
    await page.getByRole('dialog').locator('input[autocomplete="current-password"]').fill(password);
    await page.locator('input[autocomplete="one-time-code"]').fill(totp(secret));
    await page.getByRole('button', { name: 'Enable 2FA' }).last().click();
    await page.waitForTimeout(3500);
    check('enable signs the session out', await page.getByText('Sign in to Cendoryx', { exact: false }).count() >= 1, true);

    // 3. Sign-in now asks for a code, and the right code works.
    await signIn(totp(secret));
    check('code sign-in reaches settings', await page.getByText('Two-factor authentication', { exact: true }).count(), 1);
    check('2FA reports enabled', await page.getByText('Enabled', { exact: true }).count(), 1);

    // 4. Disable: password only (a current code is not demanded — possession of the
    //    authenticator is already not required to de-escalate with the password in hand).
    await page.getByRole('button', { name: 'Disable 2FA' }).click();
    await page.locator('input[type="password"][autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Disable 2FA' }).last().click();
    await page.waitForTimeout(3500);
    check('disable signs the session out', await page.getByText('Sign in to Cendoryx', { exact: false }).count() >= 1, true);

    // 5. Back to password-only.
    await signIn();
    check('password-only again reaches settings', await page.getByText('Two-factor authentication', { exact: true }).count(), 1);
    check('2FA disabled again', await page.getByText('Disabled', { exact: true }).count(), 1);

    check('no page errors', errs.length, 0);
  } finally {
    await browser.close();
  }
  console.log(`failures: ${failures}`);
  process.exit(failures > 0 ? 1 : 0);
})();
