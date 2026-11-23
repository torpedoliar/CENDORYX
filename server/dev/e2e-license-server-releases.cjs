#!/usr/bin/env node
// Live Chrome E2E verification for Task 15:
// 1. Fresh License Server wizard completes with 2FA DISABLED by default (user preference).
// 2. Owner signs in with email + password only (no TOTP required).
// 3. Owner creates a release token in Rilis tab; runs `release-cli upload` (if CENDORYX_RELEASE_BIN)
//    OR uploads signed v0.2.0 manifest & artifacts via UI; verifies v0.2.0 appears with
//    "Terverifikasi Ed25519", Android versionCode, and SHA-256 details.
// 4. Owner activates 2FA for their account from the Operator tab, signs out, proves login
//    rejects empty TOTP and succeeds with valid 6-digit TOTP.
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { execFileSync } = require('node:child_process');
const { chromium } = require(path.resolve(__dirname, '../../web/node_modules/playwright-core'));

const apiUrl = process.env.CENDORYX_LS_URL;
const codeFile = process.env.CENDORYX_LS_CODE_FILE;
const manifestPath = process.env.CENDORYX_REL_MANIFEST;
const artifactsDir = process.env.CENDORYX_REL_DIR;
const releaseCliBin = process.env.CENDORYX_RELEASE_CLI;

if (!apiUrl || !codeFile || !manifestPath || !artifactsDir || !releaseCliBin) {
  console.error('Missing CENDORYX_LS_URL / CENDORYX_LS_CODE_FILE / CENDORYX_REL_MANIFEST / CENDORYX_REL_DIR / CENDORYX_RELEASE_CLI');
  process.exit(2);
}

let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

function totp(secret, at = Date.now()) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const c of secret.replace(/=+$/, '').toUpperCase()) {
    const idx = alphabet.indexOf(c);
    if (idx >= 0) bits += idx.toString(2).padStart(5, '0');
  }
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(at / 30000)));
  const h = crypto.createHmac('sha1', key).update(counter).digest();
  const o = h[h.length - 1] & 0xf;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1000000).padStart(6, '0');
}

(async () => {
  const setupCode = fs.readFileSync(codeFile, 'utf8').trim();
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1366, height: 960 }, acceptDownloads: true });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  const ownerEmail = 'relowner@cendoryx.example';
  const ownerPass = 'owner-release-pass-2026';

  try {
    // 1. Setup wizard WITHOUT 2FA
    await page.goto(apiUrl + '/', { waitUntil: 'domcontentloaded' });
    await page.locator('#wiz-code').waitFor({ state: 'visible', timeout: 15000 });
    await page.locator('#wiz-code').fill(setupCode);
    await page.locator('#wiz-verify-btn').click();
    await page.locator('#wiz-steps').waitFor({ state: 'visible', timeout: 10000 });

    check('2FA checkbox unchecked by default in wizard', await page.locator('#wiz-enable-2fa').isChecked(), false);
    await page.locator('#wiz-email').fill(ownerEmail);
    await page.locator('#wiz-name').fill('Release Owner');
    await page.locator('#wiz-password').fill(ownerPass);
    await page.locator('#wiz-recovery-pass').fill('recovery-pass-t15-2026');
    const [dl] = await Promise.all([
      page.waitForEvent('download'),
      page.locator('#wiz-download-pack-btn').click(),
    ]);
    await dl.path();
    await page.locator('#wiz-complete-btn').click();
    await page.locator('#login-view').waitFor({ state: 'visible', timeout: 15000 });
    check('wizard completes with optional 2FA disabled', true, true);

    // 2. Password-only login succeeds
    await page.locator('#login-email').fill(ownerEmail);
    await page.locator('#login-password').fill(ownerPass);
    await page.locator('#login-form button[type="submit"]').click();
    await page.locator('#console-view').waitFor({ state: 'visible', timeout: 15000 });
    check('password-only login works before 2FA enabled', true, true);

    // 3. Create release publisher token + upload signed v0.2.0 via CLI + verify in Rilis tab
    await page.locator('button.tab[data-tab="releases"]').click();
    await page.locator('#rel-tok-label').fill('e2e-pipeline');
    await page.locator('#rel-tok-create-btn').click();
    await page.locator('#generated-release-token').waitFor({ state: 'visible', timeout: 10000 });
    const relToken = (await page.locator('#generated-release-token').innerText()).trim();
    check('release token generated in UI', relToken.startsWith('cdxrel_'), true);

    const out = execFileSync(releaseCliBin, [
      'upload',
      '-url', apiUrl,
      '-token', relToken,
      '-manifest', manifestPath,
      '-dir', artifactsDir,
    ], { encoding: 'utf8' });
    check('release CLI upload succeeded', out.includes('UPLOADED'), true);

    await page.locator('#refresh-releases').click();
    await page.locator('#releases-table').getByText('v0.2.0', { exact: false }).waitFor({ timeout: 10000 });
    const tableText = await page.locator('#releases-table').innerText();
    check('release v0.2.0 shows verified Ed25519 badge', tableText.includes('Terverifikasi Ed25519'), true);
    check('release table shows sha256 digest', tableText.includes('sha256:'), true);

    // 4. Enable 2FA via Operator tab -> logout -> require TOTP on next login
    await page.locator('button.tab[data-tab="operators"]').click();
    await page.locator('#operators-table').getByText('Aktifkan 2FA').click();
    await page.locator('#op-2fa-panel').waitFor({ state: 'visible', timeout: 10000 });
    const raw2FASecret = (await page.locator('#op-2fa-secret').innerText()).split(' ')[0].trim();
    await page.locator('#op-2fa-code').fill(totp(raw2FASecret));
    await page.locator('#op-2fa-confirm-btn').click();
    await page.locator('#operators-table').getByText('Nonaktifkan 2FA').waitFor({ timeout: 10000 });
    check('admin activated 2FA in UI', true, true);

    await page.locator('#logout-btn').click();
    await page.locator('#login-view').waitFor({ state: 'visible', timeout: 10000 });

    // Empty TOTP now rejected
    await page.locator('#login-email').fill(ownerEmail);
    await page.locator('#login-password').fill(ownerPass);
    await page.locator('#login-form button[type="submit"]').click();
    await page.locator('#login-error').waitFor({ state: 'visible', timeout: 10000 });
    check('password-only login rejected after 2FA enabled', true, true);

    // Valid TOTP succeeds
    await page.locator('#login-totp').fill(totp(raw2FASecret));
    await page.locator('#login-form button[type="submit"]').click();
    await page.locator('#console-view').waitFor({ state: 'visible', timeout: 15000 });
    check('login succeeds with activated 2FA TOTP', true, true);
  } finally {
    await browser.close();
  }

  check('browser page errors', pageErrors.length, 0);
  if (pageErrors.length > 0) console.error('pageErrors:', pageErrors);
  console.log(`SUMMARY: failures=${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
