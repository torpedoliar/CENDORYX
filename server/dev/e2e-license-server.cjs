#!/usr/bin/env node
// Live Chrome E2E verification for Task 12 (License Server).
// Verifies mandatory-2FA login, creating customer "PT X", generating a one-time
// activation code, signed installation activation & check-in, license modification &
// revocation, and audit log visibility.
const crypto = require('node:crypto');
const path = require('node:path');
const { chromium } = require(path.resolve(__dirname, '../../web/node_modules/playwright-core'));

const api = process.env.CENDORYX_LICENSE_API;
const email = process.env.CENDORYX_OPERATOR_EMAIL;
const password = process.env.CENDORYX_OPERATOR_PASSWORD;
const totpSecret = process.env.CENDORYX_OPERATOR_TOTP_SECRET;

if (!api || !email || !password || !totpSecret) {
  console.error('Missing required CENDORYX_LICENSE_API / CENDORYX_OPERATOR_* env vars');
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

function generateEd25519Keypair() {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  const spki = publicKey.export({ format: 'der', type: 'spki' });
  const rawPub = spki.subarray(spki.length - 32);
  const pubB64 = rawPub.toString('base64');
  const fp = crypto.createHash('sha256').update(rawPub).digest('hex');
  return { pubB64, fp, privateKey };
}

function signCanonical(obj, privateKey) {
  const canonical = Buffer.from(JSON.stringify(obj), 'utf8');
  return crypto.sign(null, canonical, privateKey).toString('base64');
}

(async () => {
  const hz = await fetch(api + '/healthz');
  check('GET /healthz', hz.status, 200);
  const rz = await fetch(api + '/readyz');
  check('GET /readyz', rz.status, 200);
  const ver = await (await fetch(api + '/v1/version')).json();
  check('GET /v1/version', ver.version, '0.2.0-task12');
  const unauth = await fetch(api + '/v1/customers');
  check('unauthenticated /v1/customers rejected', unauth.status, 401);

  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1366, height: 900 } });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  try {
    await page.goto(api + '/', { waitUntil: 'domcontentloaded' });
    await page.locator('#login-email').waitFor({ timeout: 15000 });

    // 1. Wrong TOTP fails
    await page.locator('#login-email').fill(email);
    await page.locator('#login-password').fill(password);
    await page.locator('#login-totp').fill('000000');
    await page.locator('#login-form button[type="submit"]').click();
    await page.locator('#login-error').waitFor({ state: 'visible', timeout: 10000 });
    check('wrong 2FA rejected in UI', await page.locator('#login-error').isVisible(), true);

    // 2. Valid login with 2FA
    await page.locator('#login-totp').fill(totp(totpSecret));
    await page.locator('#login-form button[type="submit"]').click();
    await page.locator('#console-view').waitFor({ state: 'visible', timeout: 15000 });
    check('signed in to License Server console', await page.locator('#operator-badge').innerText(), `${email} (Pemilik)`);

    // 3. Demo: Create customer "PT X"
    await page.locator('button.tab[data-tab="customers"]').click();
    await page.locator('#customer-add-open').click();
    await page.locator('#cust-name').fill('PT X');
    await page.locator('#cust-contact').fill('Budi Santoso');
    await page.locator('#cust-email').fill('budi@ptx.example');
    await page.locator('#cust-notes').fill('Pilot 4 site');
    await page.locator('#customer-form button[type="submit"]').click();
    await page.locator('#customers-table').getByText('PT X', { exact: true }).waitFor({ timeout: 10000 });
    check('customer PT X visible in table', true, true);

    // 4. Generate one-time activation code for PT X
    await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
    await page.locator('#cpane-codes button[data-go="activate"]').click();
    await page.locator('button[data-method="code"]').click();
    await page.locator('#code-customer').waitFor({ state: 'visible', timeout: 10000 });
    const ptXVal = await page.locator('#code-customer option', { hasText: 'PT X' }).getAttribute('value');
    await page.locator('#code-customer').selectOption(ptXVal);
    await page.locator('#code-label').fill('Site 1 Jakarta');
    await page.locator('#code-seats').fill('100');
    await page.locator('#code-edition').selectOption('enterprise');
    await page.locator('#code-term').selectOption('annual');
    await page.locator('#code-form button[type="submit"]').click();

    await page.locator('[data-testid="generated-activation-code"]').waitFor({ state: 'visible', timeout: 10000 });
    const code = (await page.locator('[data-testid="generated-activation-code"]').innerText()).trim();
    check('one-time activation code generated', /^CDX-[A-Z0-9]{5}-[A-Z0-9]{5}-[A-Z0-9]{5}$/.test(code), true);

    // 5. Simulate installation activating with signed payload
    const { pubB64, fp, privateKey } = generateEd25519Keypair();
    const instanceID = crypto.randomUUID();
    const actPayload = {
      activation_code: code,
      instance_id: instanceID,
      public_key: pubB64,
      key_fingerprint: fp,
      name: 'PT X Primary',
      platform: 'linux',
      region: 'id-jkt',
      server_version: '0.3.0',
      timestamp: new Date().toISOString().replace(/\.\d{3}Z$/, 'Z'),
    };
    const actSig = signCanonical(actPayload, privateKey);
    const actRes = await fetch(api + '/v1/installations/activate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...actPayload, signature: actSig }),
    });
    check('signed installation activation HTTP status', actRes.status, 201);
    const actBody = await actRes.json();
    check('activated v2 license format_version', actBody.license?.license?.format_version, 2);
    check('activated v2 license seats', actBody.license?.license?.seats, 100);
    check('activated v2 license bound to instance_id', actBody.license?.license?.instance_id, instanceID);

    // 6. Second use of same code rejected (409)
    const reuseRes = await fetch(api + '/v1/installations/activate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...actPayload, signature: actSig }),
    });
    check('second activation with same code rejected', reuseRes.status, 409);

    // 7. Signed check-in from installation
    const licenseCaps = (timestamp) => {
      const caps = { instance_id: instanceID, timestamp, license_formats: [3], installed_sequence: 0 };
      return {
        'X-Cendoryx-License-Caps': Buffer.from(JSON.stringify(caps)).toString('base64url'),
        'X-Cendoryx-License-Caps-Sig': signCanonical(caps, privateKey),
      };
    };
    const ciPayload = {
      instance_id: instanceID,
      key_fingerprint: fp,
      server_version: '0.3.0',
      agent_version: '0.2.0-agent',
      device_count: 15,
      seats_used: 15,
      license_state: 'valid',
      timestamp: new Date().toISOString().replace(/\.\d{3}Z$/, 'Z'),
    };
    const ciRes = await fetch(api + '/v1/installations/checkin', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...ciPayload, signature: signCanonical(ciPayload, privateKey) }),
    });
    check('signed check-in HTTP status', ciRes.status, 200);
    const ciBody = await ciRes.json();
    check('check-in not revoked initially', ciBody.revoked, false);
    check('check-in returns active license', Boolean(ciBody.license?.license?.seats === 100), true);

    // Check-in kedua melaporkan dukungan paket (MDM 0.3.0), supaya lisensi bisa diperpanjang.
    const capsPayload = { ...ciPayload, timestamp: new Date(Date.now() + 1000).toISOString().replace(/\.\d{3}Z$/, 'Z') };
    const capsRes = await fetch(api + '/v1/installations/checkin', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', ...licenseCaps(capsPayload.timestamp) },
      body: JSON.stringify({ ...capsPayload, signature: signCanonical(capsPayload, privateKey) }),
    });
    check('check-in with package support', capsRes.status, 200);

    // 8. Halaman pelanggan: server terlihat, jatah dinaikkan -> 150, lalu lisensi dibatalkan
    await page.locator('button.tab[data-tab="customers"]').click();
    await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
    const row = page.locator('#installations-by-customer tbody tr', { hasText: 'PT X Primary' });
    await row.waitFor({ timeout: 10000 });
    check('installation row shows license 100', (await row.innerText()).includes('100 jatah'), true);

    await row.getByRole('button', { name: 'Perpanjang' }).click();
    await page.locator('#lw-body').waitFor({ state: 'visible', timeout: 10000 });
    await page.waitForLoadState('networkidle');
    const seats = page.locator('#lw-body input[type="number"]').first();
    await page.locator('#lw-next').click();
    await seats.fill('150');
    await seats.press('Tab');
    await page.locator('#lw-next').click();
    await page.locator('#lw-password').fill(password);
    await page.locator('#lw-totp').fill(totp(totpSecret, Date.now() + 30000));
    await page.locator('#lw-next').click();
    await page.locator('#lw-done').waitFor({ state: 'visible', timeout: 15000 });
    check('new license issued from wizard', true, true);

    await page.locator('button.tab[data-tab="customers"]').click();
    await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
    await page.locator('#installations-by-customer tbody tr', { hasText: '150 jatah' }).waitFor({ timeout: 10000 });
    check('upgraded seat count visible in UI', true, true);

    await page.locator('#lic-hist-table').getByRole('button', { name: 'Batalkan' }).first().click();
    await page.locator('#void-reason').fill('E2E pembatalan');
    // Kode TOTP tidak boleh dipakai ulang: tunggu jendela waktu berikutnya.
    await page.waitForTimeout(30000 - (Date.now() % 30000) + 500);
    await page.locator('#void-password').fill(password);
    await page.locator('#void-totp').fill(totp(totpSecret, Date.now() + 30000));
    await page.locator('#void-confirm').check();
    await page.locator('#void-submit').click();
    await page.locator('#lic-hist-table').getByText('Dibatalkan').first().waitFor({ timeout: 15000 });
    check('revoked status visible in UI', true, true);

    // 9. Next check-in reflects revocation
    const ci2Payload = {
      ...ciPayload,
      timestamp: new Date().toISOString().replace(/\.\d{3}Z$/, 'Z'),
    };
    const ci2Res = await fetch(api + '/v1/installations/checkin', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...ci2Payload, signature: signCanonical(ci2Payload, privateKey) }),
    });
    const ci2Body = await ci2Res.json();
    check('check-in after revocation reports revoked=true', ci2Body.revoked, true);

    // 10. Riwayat aktivitas records lifecycle (kalimat biasa, kode teknis di Detail)
    await page.locator('button.tab[data-tab="settings"]').click();
    await page.locator('#settings-subtabs [data-go="audit"]').click();
    await page.locator('#refresh-audit').click();
    await page.locator('#audit-table').getByText('membatalkan lisensi').first().waitFor({ timeout: 10000 });
    const auditText = await page.locator('#audit-table').evaluate((t) => t.textContent);
    check('audit log records create/activate/issue/revoke',
      ['customer.create', 'activation_code.create', 'installation.activate', 'license.revoke'].every((a) => auditText.includes(a)),
      true
    );

    // 11. Empat menu, alamat lama, sub-tab Kode, dan tidak ada geseran ke samping
    check('sidebar has 4 menus', (await page.locator('#nav-tabs .tab span:not(.nav-count)').allInnerTexts()).join('|'), 'Beranda|Pelanggan|Lisensi|Pengaturan');
    for (const [hash, panel] of [['overview', 'tab-overview'], ['customers', 'tab-customers'], ['licenses', 'tab-licenses-global'], ['expiring', 'tab-licenses-global'], ['codes', 'tab-codes-all'], ['security', 'tab-keys'], ['releases', 'tab-releases'], ['settings', 'tab-settings'], ['backup', 'tab-settings'], ['updates', 'tab-settings'], ['audit', 'tab-audit'], ['activate', 'tab-licenses']]) {
      for (const width of [390, 1280]) {
        await page.setViewportSize({ width, height: 900 });
        await page.goto(api + '/#' + hash);
        await page.locator('#' + panel).waitFor({ state: 'visible', timeout: 10000 });
        const over = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        check(`#${hash} @${width}px no sideways scroll`, over <= 0, true);
      }
    }
    await page.goto(api + '/#codes');
    await page.locator('#all-codes-table tbody tr').first().waitFor({ timeout: 10000 });
    check('Kode tab lists activation codes of all customers', (await page.locator('#all-codes-table').innerText()).includes('PT X'), true);
    await page.goto(api + '/#expiring');
    await page.locator('#gl-expiring').waitFor({ state: 'visible' });
    check('Segera habis sets the filter', await page.locator('#gl-expiring').inputValue(), '30d');
    await page.locator('#lic-subtabs [data-go="licenses"]').click();
    check('Semua lisensi clears the filter', await page.locator('#gl-expiring').inputValue(), '');

    // 12. Hanya lihat: Pengaturan tampil, bagian khusus Pemilik tidak
    const viewer = { email: 'viewer-e2e@cendoryx.example', display_name: 'Viewer', role: 'viewer', password: 'viewer-e2e-pass-2026', enable_2fa: false };
    const made = await page.evaluate(async (body) => (await fetch('/v1/operators', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })).status, viewer);
    check('viewer operator created', made, 201);
    const ctx = await browser.newContext();
    const vp = await ctx.newPage();
    vp.on('pageerror', (e) => pageErrors.push(String(e)));
    await vp.goto(api + '/#backup');
    await vp.locator('#login-email').fill(viewer.email);
    await vp.locator('#login-password').fill(viewer.password);
    await vp.locator('#login-form button[type="submit"]').click();
    await vp.locator('#settings-subtabs').waitFor({ state: 'visible', timeout: 15000 });
    check('viewer on #backup lands on Keamanan', new URL(vp.url()).hash, '#security');
    check('viewer sees only shared settings sections', (await vp.locator('#settings-subtabs button:visible').allInnerTexts()).join('|'), 'Keamanan|Rilis|Riwayat aktivitas');
    check('viewer does not see owner panels', await vp.locator('#tab-settings').isVisible() || await vp.locator('#tab-operators').isVisible(), false);
    await ctx.close();
  } finally {
    await browser.close();
  }

  check('browser page errors', pageErrors.length, 0);
  if (pageErrors.length > 0) console.error('pageErrors:', pageErrors);
  console.log(`SUMMARY: failures=${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
