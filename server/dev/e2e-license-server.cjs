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
    check('signed in to License Server console', await page.locator('#operator-badge').innerText(), `${email} (owner)`);

    // 3. Demo: Create customer "PT X"
    await page.locator('button.tab[data-tab="customers"]').click();
    await page.locator('#cust-name').fill('PT X');
    await page.locator('#cust-contact').fill('Budi Santoso');
    await page.locator('#cust-email').fill('budi@ptx.example');
    await page.locator('#cust-notes').fill('Pilot 4 site');
    await page.locator('#customer-form button[type="submit"]').click();
    await page.locator('#customers-table').getByText('PT X', { exact: true }).waitFor({ timeout: 10000 });
    check('customer PT X visible in table', true, true);

    // 4. Generate one-time activation code for PT X
    await page.locator('button.tab[data-tab="licenses"]').click();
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
      server_version: '0.2.0-task12',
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
    const ciPayload = {
      instance_id: instanceID,
      key_fingerprint: fp,
      server_version: '0.2.0-task12',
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

    // 8. UI Installations tab shows PT X installation, modify seats -> 150, then revoke
    await page.locator('button.tab[data-tab="installations"]').click();
    await page.locator('#refresh-installations').click();
    const row = page.locator('#installations-table tbody tr', { hasText: 'PT X Primary' });
    await row.waitFor({ timeout: 10000 });
    const rowText = await row.innerText();
    check('installation row shows telemetry 15/15', rowText.includes('15/15') && rowText.includes('0.2.0-agent'), true);

    await row.getByRole('button', { name: 'Lisensi Baru' }).click();
    await page.locator('#issue-seats').fill('150');
    await page.locator('#issue-form button[type="submit"]').click();
    await page.locator('#installations-table tbody tr', { hasText: 'enterprise (150)' }).waitFor({ timeout: 10000 });
    check('upgraded seat count visible in UI', true, true);

    await row.getByRole('button', { name: 'Cabut' }).click();
    await row.getByText('Dicabut', { exact: true }).waitFor({ timeout: 10000 });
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

    // 10. Audit tab records lifecycle
    await page.locator('button.tab[data-tab="audit"]').click();
    await page.locator('#refresh-audit').click();
    await page.locator('#audit-table').getByText('license.revoke').waitFor({ timeout: 10000 });
    const auditText = await page.locator('#audit-table').innerText();
    check('audit log records create/activate/issue/revoke',
      auditText.includes('customer.create') &&
      auditText.includes('activation_code.create') &&
      auditText.includes('installation.activate') &&
      auditText.includes('license.issue') &&
      auditText.includes('license.revoke'),
      true
    );
  } finally {
    await browser.close();
  }

  check('browser page errors', pageErrors.length, 0);
  if (pageErrors.length > 0) console.error('pageErrors:', pageErrors);
  console.log(`SUMMARY: failures=${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
