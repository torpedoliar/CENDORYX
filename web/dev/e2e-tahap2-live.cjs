#!/usr/bin/env node
// Real-server E2E for Tahap 2 (items 2 & 4):
//   - Item 2: Kode Koneksi (CDX1.) paste, invalid rejection, review & consent gate,
//             real POST /v1/instance/license payload, and zero leak into URL/storage/console/errors.
//   - Item 4: Tambah HP 4-step wizard (Cek syarat -> Pilih HP -> Sambungkan -> Selesai)
//             against real Go API + throwaway Postgres.
//
// Usage:
//   node dev/e2e-tahap2-live.cjs --phase=unconfigured
//   node dev/e2e-tahap2-live.cjs --phase=configured
//
// Env:
//   CENDORYX_DASHBOARD, CENDORYX_API, CENDORYX_ADMIN_EMAIL, CENDORYX_ADMIN_PASSWORD,
//   CENDORYX_TOTP_SECRET, SHOT_DIR (optional screenshot output dir),
//   TAHAP2_PG_NAME (throwaway postgres container name, used ONLY in --phase=configured
//                   to insert a real device row linked to the real issued enrollment token).
const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright-core');
const { resolveTotpCode } = require('./totp.cjs');

const phaseArg = process.argv.find((a) => a.startsWith('--phase=')) || '--phase=unconfigured';
const phase = phaseArg.split('=')[1];
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18778';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const shotDir = process.env.SHOT_DIR || '';
const pgName = process.env.TAHAP2_PG_NAME || '';

const encodeB64Url = (obj) =>
  Buffer.from(JSON.stringify(obj), 'utf8').toString('base64url');

const VALID_FP = 'a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90';
const VALID_URL = 'http://127.0.0.1:19999';
const VALID_REG_CODE = 'CDX-REG-TAHAP2-0001';
const VALID_CODE = `CDX1.${encodeB64Url({
  u: VALID_URL,
  k: VALID_REG_CODE,
  f: VALID_FP,
  extra_ignored: 'ok',
})}`;
const BAD_CODE_HTTP = `CDX1.${encodeB64Url({
  u: 'http://license.example',
  k: 'SECRET-HTTP-LEAK-CHECK',
  f: VALID_FP,
})}`;

async function shot(page, name) {
  if (!shotDir) return;
  fs.mkdirSync(shotDir, { recursive: true });
  for (const vp of [
    { width: 1280, height: 800, tag: '1280' },
    { width: 390, height: 844, tag: '390' },
  ]) {
    await page.setViewportSize({ width: vp.width, height: vp.height });
    await page.waitForTimeout(200);
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    );
    assert.ok(overflow <= 1, `${name}-${vp.tag}: horizontal overflow ${overflow}px`);
    await page.screenshot({ path: path.join(shotDir, `${name}-${vp.tag}.png`), fullPage: false });
  }
  await page.setViewportSize({ width: 1280, height: 800 });
}

async function loginId(page) {
  await page.goto(`${dashboard}/?api=${encodeURIComponent(api)}#/`, { waitUntil: 'domcontentloaded' });
  await page.getByText('Masuk ke Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
  await page.locator('input[autocomplete="username"]').fill(email);
  await page.locator('input[autocomplete="current-password"]').fill(password);
  await page.getByRole('button', { name: 'Lanjut' }).click();
  await page.getByLabel('Kode autentikator').fill(resolveTotpCode(''));
  await page.getByRole('button', { name: 'Verifikasi kode' }).click();
  await page.locator('aside nav').waitFor({ timeout: 20000 });
}

async function checkNoCodeLeak(page, consoleLogs, secrets) {
  const url = page.url();
  const storage = await page.evaluate(() => ({
    ls: JSON.stringify(localStorage),
    ss: JSON.stringify(sessionStorage),
  }));
  const joinedLogs = consoleLogs.join('\n');
  for (const s of secrets) {
    assert.equal(url.includes(s), false, 'raw code leaked into URL');
    assert.equal(storage.ls.includes(s), false, 'raw code leaked into localStorage');
    assert.equal(storage.ss.includes(s), false, 'raw code leaked into sessionStorage');
    assert.equal(joinedLogs.includes(s), false, 'raw code leaked into console');
  }
}

async function runUnconfigured(browser) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const page = await context.newPage();
  const pageErrors = [];
  const consoleLogs = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('console', (m) => consoleLogs.push(m.text()));

  const licensePosts = [];
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname === '/v1/instance/license') {
      licensePosts.push(req.postData());
    }
  });

  await loginId(page);

  // Item 2: Pengaturan -> Lisensi -> Kode Koneksi
  await page.goto(`${dashboard}/?api=${encodeURIComponent(api)}#/settings?tab=license`, { waitUntil: 'domcontentloaded' });
  await page.getByTestId('connection-code-input').waitFor({ timeout: 15000 }).catch(async (e) => {
    const lic = await page.evaluate(async (a) => {
      const r = await fetch(`${a}/v1/license`, { credentials: 'include' });
      return `${r.status} ${await r.text()}`;
    }, api).catch((err) => String(err));
    throw new Error(`${e.message}\nURL=${page.url()}\n/v1/license=${lic}`);
  });
  await shot(page, 't2-license-paste');

  // Verify "Cara lain" disclosure exists and starts collapsed
  const otherWays = page.getByTestId('license-other-ways');
  assert.equal(await otherWays.getAttribute('open'), null, 'Cara lain should start collapsed');

  // Invalid code: non-loopback HTTP URL (never leaks input/secret)
  const input = page.getByTestId('connection-code-input');
  await input.fill(BAD_CODE_HTTP);
  await page.getByTestId('connection-code-check').click();
  const errBox = page.getByTestId('connection-code-error');
  await errBox.waitFor({ timeout: 5000 });
  const errText = await errBox.innerText();
  assert.equal(errText.includes('SECRET-HTTP-LEAK-CHECK'), false, 'error must not echo secret');
  assert.equal(errText.includes('CDX1.'), false, 'error must not echo code prefix');
  await checkNoCodeLeak(page, consoleLogs, [BAD_CODE_HTTP, 'SECRET-HTTP-LEAK-CHECK']);
  await shot(page, 't2-license-invalid');
  console.log('ok: invalid connection code rejected safely without leaking input');

  // Valid code -> review card + short fp + Detail full fp + consent gate
  await input.fill(VALID_CODE);
  await page.getByTestId('connection-code-check').click();
  const review = page.getByTestId('connection-code-review');
  await review.waitFor({ timeout: 5000 });
  const reviewText = await review.innerText();
  assert.ok(reviewText.includes(VALID_URL), 'review shows License Server URL');
  const submitBtn = page.getByTestId('connection-code-confirm');
  assert.equal(await submitBtn.isDisabled(), true, 'submit must stay disabled before consent');
  await page.getByTestId('connection-code-detail').locator('summary').click();
  const detailText = await page.getByTestId('connection-code-fp-full').innerText();
  assert.ok(detailText.replace(/\s+/g, '').toLowerCase().includes(VALID_FP.toLowerCase()), 'Detail shows full fingerprint');
  await shot(page, 't2-license-check');

  // Consent checked -> real POST /v1/instance/license hits Go API
  await page.getByTestId('connection-code-consent').check();
  assert.equal(await submitBtn.isDisabled(), false, 'submit enabled after consent');
  const respPromise = page.waitForResponse(
    (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/v1/instance/license',
    { timeout: 15000 },
  );
  await submitBtn.click();
  await respPromise;
  assert.equal(licensePosts.length, 1, 'real Go API received POST /v1/instance/license');
  const payload = JSON.parse(licensePosts[0]);
  assert.deepEqual(payload, {
    action: 'register',
    url: VALID_URL,
    code: VALID_REG_CODE,
    expected_authority_fingerprint: VALID_FP,
  });
  await checkNoCodeLeak(page, consoleLogs, [VALID_CODE, VALID_REG_CODE]);
  console.log('ok: valid connection code sent exact register payload to real Go API without leak');

  // Item 4 Step 1 (unconfigured real Go server)
  await page.goto(`${dashboard}/?api=${encodeURIComponent(api)}#/enrollment`, { waitUntil: 'domcontentloaded' });
  await page.getByTestId('enroll-step-1').waitFor({ timeout: 15000 });
  assert.equal(await page.getByTestId('check-server').count(), 1);
  assert.equal(await page.getByTestId('check-agent').count(), 1);
  assert.equal(await page.getByTestId('check-groups').count(), 1);
  assert.equal(await page.getByTestId('check-seats').count(), 1);
  await shot(page, 't2-enroll-step1-missing');

  // Click fix link for server -> verify return link back to /enrollment
  await page.getByTestId('check-server').getByRole('link').click();
  await page.getByTestId('return-to-enrollment').waitFor({ timeout: 10000 });
  await page.getByTestId('return-to-enrollment').click();
  await page.getByTestId('enroll-step-1').waitFor({ timeout: 10000 });
  console.log('ok: Step 1 unconfigured shows real missing rows and round-trips via returnTo link');

  assert.deepEqual(pageErrors, [], 'no uncaught page errors');
  await context.close();
}

async function runConfigured(browser) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const page = await context.newPage();
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  await loginId(page);

  await page.goto(`${dashboard}/?api=${encodeURIComponent(api)}#/enrollment`, { waitUntil: 'domcontentloaded' });
  await page.getByTestId('enroll-step-1').waitFor({ timeout: 15000 });
  const serverRowText = await page.getByTestId('check-server').innerText();
  const agentRowText = await page.getByTestId('check-agent').innerText();
  assert.match(serverRowText, /Siap/);
  assert.match(agentRowText, /Siap/);
  await shot(page, 't2-enroll-step1-ready');

  // Advance to Step 2: Pilih HP
  await page.getByTestId('enroll-next-step').click();
  await page.getByTestId('enroll-step-2').waitFor({ timeout: 10000 });
  await shot(page, 't2-enroll-step2');

  // Submit real POST /v1/enrollment-tokens -> Step 3: Sambungkan
  const tokRespPromise = page.waitForResponse(
    (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/v1/enrollment-tokens',
    { timeout: 15000 },
  );
  await page.getByTestId('enroll-show-instructions').click();
  const tokResp = await tokRespPromise;
  assert.equal(tokResp.status(), 201, `expected 201 from real /v1/enrollment-tokens, got ${tokResp.status()}`);
  const tok = await tokResp.json();
  assert.ok(tok.id, 'real token id returned');

  await page.getByTestId('enroll-step-3').waitFor({ timeout: 10000 });
  await page.locator('[data-testid="enroll-step-3"] svg[aria-label="QR code"]').waitFor({ timeout: 10000 });
  // Step 4 MUST NOT be visible while no device is enrolled on the server
  assert.equal(await page.getByTestId('enroll-step-4').count(), 0, 'Step 4 must not show before device enrolls');
  await shot(page, 't2-enroll-step3');
  console.log('ok: Step 2 -> Step 3 issued real token & rendered QR; Step 4 stays gated');

  // Insert a real device row linked to this real token in the throwaway Postgres DB
  assert.ok(pgName, 'TAHAP2_PG_NAME must be set to verify real server-side Step 4');
  const sql = `
    INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, device_key, enrolled_via_token_id)
    SELECT gen_random_uuid(), t.tenant_id, (SELECT id FROM site WHERE tenant_id = t.tenant_id LIMIT 1),
           t.group_id, 'android', 'SN-TAHAP2-LIVE-01', now(), now(), 'dk-tahap2-live-01', t.id
    FROM enrollment_token t WHERE t.id = '${tok.id.replace(/[^0-9a-f-]/gi, '')}'::uuid;
  `;
  execFileSync('docker', ['exec', '-i', pgName, 'psql', '-v', 'ON_ERROR_STOP=1', '-U', 'cendoryx_migrator', '-d', 'cendoryx'], {
    input: sql,
    stdio: ['pipe', 'inherit', 'inherit'],
  });

  // Trigger real server check -> Step 4 MUST appear with real serial number
  await page.getByTestId('enroll-check-status').click();
  await page.getByTestId('enroll-step-4').waitFor({ timeout: 15000 });
  const step4Text = await page.getByTestId('enroll-step-4').innerText();
  assert.ok(step4Text.includes('SN-TAHAP2-LIVE-01'), 'Step 4 displays real enrolled device serial');
  await shot(page, 't2-enroll-step4');
  console.log('ok: Step 4 appeared after real server reported enrolled device SN-TAHAP2-LIVE-01');

  assert.deepEqual(pageErrors, [], 'no uncaught page errors');
  await context.close();
}

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  try {
    if (phase === 'unconfigured') await runUnconfigured(browser);
    else if (phase === 'configured') await runConfigured(browser);
    else throw new Error(`Unknown phase: ${phase}`);
  } finally {
    await browser.close();
  }
})();
