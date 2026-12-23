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

// Kode TOTP tidak boleh dipakai ulang: tiap verifikasi memakai jendela waktu yang belum terpakai.
let lastStep = 0;
async function freshTotp() {
  while (Math.floor(Date.now() / 30000) + 1 <= lastStep) await new Promise((r) => setTimeout(r, 500));
  lastStep = Math.max(Math.floor(Date.now() / 30000), lastStep + 1);
  return totp(totpSecret, lastStep * 30000);
}

let lastTs = 0;
function nowStamp() {
  lastTs = Math.max(Math.floor(Date.now() / 1000), lastTs + 1);
  return new Date(lastTs * 1000).toISOString().replace(/\.\d{3}Z$/, 'Z');
}

async function post(path, body, headers = {}) {
  const res = await fetch(api + path, { method: 'POST', headers: { 'Content-Type': 'application/json', ...headers }, body: JSON.stringify(body) });
  return { status: res.status, body: await res.json().catch(() => ({})) };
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
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin: api });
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
    const loginFail = page.locator('#login-error');
    check('failure says what happened and what to do', (await loginFail.locator('strong').innerText()).length > 0 && (await loginFail.locator('div').innerText()).includes('coba lagi'), true);
    check('failure keeps the technical code closed under Detail', (await loginFail.locator('summary').innerText()) + '|' + (await loginFail.locator('code').isVisible()), 'Detail|false');
    await loginFail.locator('summary').click();
    check('Detail shows code and HTTP status only', /^kode: [a-z_0-9]+ · HTTP 401$/.test(await loginFail.locator('code').innerText()), true);
    check('failure does not echo the password', (await loginFail.innerText()).includes(password), false);

    // 2. Valid login with 2FA
    await page.locator('#login-totp').fill(await freshTotp());
    await page.locator('#login-form button[type="submit"]').click();
    await page.locator('#console-view').waitFor({ state: 'visible', timeout: 15000 });
    check('signed in to License Server console', await page.locator('#operator-badge').innerText(), `${email} (Pemilik)`);

    await page.locator('#later-card').waitFor({ state: 'visible', timeout: 10000 });
    check('Lengkapi nanti lists only the backup schedule', (await page.locator('#later-list strong').allInnerTexts()).join('|'), 'Jadwal backup');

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

    // 3b. Pelanggan tanpa server: Beri lisensi menawarkan hubungkan, file, atau kode aktivasi
    await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
    const openIssue = async () => {
      await page.locator('#header-issue').click();
      await page.locator('#lw-body .opt-list').waitFor({ state: 'attached', timeout: 10000 });
    };
    await openIssue();
    check('no server: explains it', (await page.locator('#lw-body').innerText()).includes('belum punya server MDM'), true);
    check('no server: no send button', await page.locator('#lw-next').isVisible(), false);
    await page.locator('#lw-body').getByRole('button', { name: 'Hubungkan dulu' }).click();
    await page.locator('#koneksi-dialog').waitFor({ state: 'visible' });

    // 3c. Alamat publik kosong: dijelaskan, tidak ditebak dari alamat browser
    check('empty public URL is explained to owner', (await page.locator('#koneksi-warning-text').innerText()).includes('Isi di Pengaturan'), true);
    check('empty public URL: owner gets a settings button', await page.locator('#koneksi-settings').isVisible(), true);
    check('empty public URL: no Kode Koneksi button', await page.locator('#koneksi-submit').innerText(), 'Buat kode registrasi saja (isi manual)');
    await page.locator('#reg-code-form button[type="submit"]').click();
    await page.locator('#reg-code-result').waitFor({ state: 'visible' });
    check('empty public URL: no Kode Koneksi formed', (await page.locator('#koneksi-code').textContent()) + '|' + (await page.locator('#koneksi-box').isVisible()), '|false');
    check('empty public URL: address shown as missing', await page.locator('#koneksi-url').textContent(), '(belum diisi)');
    await page.locator('#koneksi-close').click();

    const asOperator = async (route) => {
      const res = await route.fetch();
      const json = await res.json();
      if (json.operator) json.operator.role = 'operator';
      await route.fulfill({ response: res, json });
    };
    await page.route('**/v1/auth/me', asOperator);
    await page.reload();
    await page.locator('#koneksi-open').click();
    check('empty public URL tells Operator to contact owner', (await page.locator('#koneksi-warning-text').innerText()).includes('Hubungi Pemilik'), true);
    check('Operator gets no settings button', await page.locator('#koneksi-settings').isVisible(), false);
    await page.locator('#koneksi-close').click();
    await page.unroute('**/v1/auth/me', asOperator);
    await page.reload();
    await page.locator('#header-issue').waitFor({ state: 'visible' });

    await openIssue();
    await page.locator('#lw-body').getByRole('button', { name: 'Tanpa internet (pakai file)' }).click();
    await page.locator('#tab-offline').waitFor({ state: 'visible' });
    check('offline path opens with the customer chosen', await page.locator('#offline-customer option:checked').innerText(), 'PT X');
    await page.goBack();
    await page.locator('#lw-body .opt-list').waitFor({ state: 'attached' });
    await page.locator('#lw-body details summary').click();
    await page.locator('#lw-body').getByRole('button', { name: 'Buat kode aktivasi' }).click();
    await page.locator('#code-customer').waitFor({ state: 'visible' });
    check('activation code path opens with the customer chosen', await page.locator('#code-customer option:checked').innerText(), 'PT X');

    // 3d. Kode Koneksi sesuai kontrak; kode registrasinya diterima endpoint registrasi asli
    const publicURL = 'https://lisensi.contoh.example';
    const saved = await page.evaluate(async (url) => (await fetch('/v1/settings', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ public_url: url }) })).status, publicURL);
    check('public URL saved', saved, 200);
    await page.locator('button.tab[data-tab="customers"]').click();
    await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
    await page.reload();
    await page.locator('#koneksi-open').click();
    check('public URL set: no warning', await page.locator('#koneksi-warning').isVisible(), false);
    await page.locator('#reg-code-label').fill('Site 2 Bandung');
    await page.locator('#koneksi-submit').click();
    await page.locator('#koneksi-code').waitFor({ state: 'visible' });
    const koneksi = await page.locator('#koneksi-code').textContent();
    check('Kode Koneksi shape', /^CDX1\.[A-Za-z0-9_-]+$/.test(koneksi), true);
    const decoded = JSON.parse(Buffer.from(koneksi.slice(5), 'base64url').toString('utf8'));
    check('Kode Koneksi fields', Object.keys(decoded).join(','), 'u,k,f');
    check('Kode Koneksi address is the public URL', decoded.u, publicURL);
    check('Kode Koneksi registration code', /^CDX-REG-[A-Z0-9]{5}-[A-Z0-9]{5}$/.test(decoded.k), true);
    check('Kode Koneksi fingerprint', decoded.f, await page.locator('#authority-fingerprint-value').textContent());
    await page.locator('#copy-koneksi').click();
    check('copy button puts the code on the clipboard', await page.evaluate(() => navigator.clipboard.readText()), koneksi);
    check('copy button confirms', await page.locator('#copy-koneksi').innerText(), 'Tersalin');
    const stored = await page.evaluate(() => JSON.stringify([location.href, { ...localStorage }, { ...sessionStorage }, document.cookie]));
    check('Kode Koneksi is not in URL or storage', stored.includes(koneksi) || stored.includes(decoded.k), false);
    const reg = generateEd25519Keypair();
    const regPayload = { registration_code: decoded.k, instance_id: crypto.randomUUID(), public_key: reg.pubB64, key_fingerprint: reg.fp, name: 'PT X Bandung', platform: 'linux', server_version: '0.3.0', timestamp: nowStamp() };
    const regRes = await post('/v1/installations/register', { ...regPayload, signature: signCanonical(regPayload, reg.privateKey) });
    check('registration code from Kode Koneksi accepted', regRes.status, 201);
    await page.locator('#koneksi-close').click();
    check('Kode Koneksi is gone after closing', await page.locator('#koneksi-code').textContent(), '');

    // 4. Generate one-time activation code for PT X
    await page.locator('button.tab[data-tab="customers"]').click();
    await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
    await page.locator('#cpane-codes button[data-go="activate"]').click();
    await page.locator('button[data-method="code"]').click();
    await page.locator('#code-customer').waitFor({ state: 'visible', timeout: 10000 });
    const ptXVal = await page.locator('#code-customer option', { hasText: 'PT X' }).getAttribute('value');
    await page.locator('#code-customer').selectOption(ptXVal);
    await page.locator('#code-label').fill('Site 1 Jakarta');
    await page.locator('#code-seats').fill('100');
    await page.locator('#code-edition').selectOption('professional');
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
      server_version: '0.2.9',
      timestamp: nowStamp(),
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
      server_version: '0.2.9',
      agent_version: '0.2.0-agent',
      device_count: 15,
      seats_used: 15,
      license_state: 'valid',
      timestamp: nowStamp(),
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

    // 8. MDM lama dengan lisensi dari kode aktivasi: Ganti dan Perpanjang, terkirim lewat check-in
    const checkin = async (extra = {}, caps = false) => {
      const p = { ...ciPayload, ...extra, timestamp: nowStamp() };
      return post('/v1/installations/checkin', { ...p, signature: signCanonical(p, privateKey) }, caps ? licenseCaps(p.timestamp) : {});
    };
    const openRow = async () => {
      await page.locator('button.tab[data-tab="customers"]').click();
      await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
      const row = page.locator('#installations-by-customer tbody tr', { hasText: 'PT X Primary' });
      await row.getByRole('button', { name: 'Beri lisensi' }).click();
      await page.locator('#lw-body input[name="lw-kind"]').first().waitFor({ state: 'attached', timeout: 10000 });
      await page.waitForLoadState('networkidle');
    };
    const kind = (id) => page.locator(`#lw-body input[name="lw-kind"][value="${id}"]`);
    const seatsInput = () => page.locator('#lw-body input[type="number"]').first();
    const send = async (label) => {
      await page.locator('#lw-summary h3').waitFor({ timeout: 10000 });
      for (const box of await page.locator('#lw-summary input[type="checkbox"]').all()) await box.check();
      await page.locator('#lw-password').fill(password);
      await page.locator('#lw-totp').fill(await freshTotp());
      await page.locator('#lw-next').click();
      const outcome = await Promise.race([
        page.locator('#lw-done').waitFor({ state: 'visible', timeout: 15000 }).then(() => 'sent'),
        page.locator('#lw-error').waitFor({ state: 'visible', timeout: 15000 }).then(() => page.locator('#lw-error').innerText()),
      ]);
      check(label, outcome, 'sent');
    };

    await openRow();
    check('old MDM: Perpanjang allowed for activation-code license', await kind('renew').isDisabled(), false);
    check('old MDM: Ganti allowed', await kind('replace').isDisabled(), false);
    check('old MDM: Tambah jatah not offered', await kind('seats').count(), 0);
    await page.getByText('Kenapa pilihan lain tidak ada?').click();
    check('old MDM: reason shown', (await page.locator('.why-not').innerText()).includes('perbarui MDM dulu'), true);
    check('reasons use plain words', /\(base\)|paket dasar/.test(await page.locator('#lw-body').innerText()), false);
    await kind('replace').check();
    await seatsInput().fill('120');
    await page.locator('#lw-summary', { hasText: '120' }).waitFor({ timeout: 10000 });
    await send('old MDM: Ganti sent');
    const afterReplace = await checkin();
    check('old MDM receives the replaced license', afterReplace.body.license?.license?.seats, 120);
    const replacedEnd = afterReplace.body.license?.license?.expires_at;

    await openRow();
    await kind('renew').check();
    await send('old MDM: Perpanjang sent');
    const afterRenew = await checkin();
    check('old MDM receives the extended license', new Date(afterRenew.body.license?.license?.expires_at) > new Date(replacedEnd), true);

    // 9. MDM 0.3.0 (melaporkan dukungan paket): Tambah jatah, Tambah edisi, Perpanjang
    check('check-in with package support', (await checkin({ server_version: '0.3.0' }, true)).status, 200);
    await openRow();
    check('new MDM: Ganti not offered', await kind('replace').count(), 0);
    await kind('seats').check();
    await seatsInput().fill('30');
    await page.locator('#lw-summary', { hasText: '150' }).waitFor({ timeout: 10000 });
    await send('new MDM: Tambah jatah sent');
    await openRow();
    await kind('edition').check();
    await send('new MDM: Tambah edisi sent');
    await openRow();
    await kind('renew').check();
    await send('new MDM: Perpanjang sent');
    await page.locator('button.tab[data-tab="customers"]').click();
    await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
    await page.locator('#installations-by-customer tbody tr', { hasText: '150 jatah' }).waitFor({ timeout: 10000 });
    check('upgraded seat count visible in UI', true, true);

    await page.locator('#installations-by-customer tbody tr', { hasText: 'PT X Primary' }).getByRole('button', { name: 'Riwayat' }).click();
    await page.locator('#lic-hist-table').getByRole('button', { name: 'Batalkan' }).first().click();
    // Fokus tetap di dalam dialog, dan dialog menulis akibatnya dulu.
    check('revoke dialog states the consequence first', (await page.locator('#void-modal-warn').innerText()).includes('tidak bisa diurungkan'), true);
    const inDialog = () => page.evaluate(() => Boolean(document.activeElement.closest('#void-modal')));
    await page.locator('#void-modal-x').focus();
    await page.keyboard.press('Shift+Tab');
    check('Shift+Tab stays in the revoke dialog', await inDialog(), true);
    await page.keyboard.press('Tab');
    check('Tab stays in the revoke dialog', await inDialog(), true);
    await page.keyboard.press('Escape');
    check('Escape closes the revoke dialog', await page.locator('#void-modal').isVisible(), false);
    await page.locator('#lic-hist-table').getByRole('button', { name: 'Batalkan' }).first().click();
    await page.locator('#void-reason').fill('E2E pembatalan');
    await page.locator('#void-password').fill(password);
    await page.locator('#void-totp').fill(await freshTotp());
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

    // 13. Tahap 3: Perlu tindakan, pencarian, halaman kosong, peran
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto(api + '/#customers');
    await page.locator('#customer-add-open').click();
    await page.locator('#cust-name').fill('PT Kosong');
    await page.locator('#customer-form button[type="submit"]').click();
    await page.locator('#customers-table').getByText('PT Kosong', { exact: true }).waitFor({ timeout: 10000 });
    await page.goto(api + '/#overview');
    const noServer = page.locator('#attention-list li', { hasText: 'PT Kosong belum punya server MDM' });
    await noServer.waitFor({ timeout: 10000 });
    check('customer without server: one button', (await noServer.locator('button').allInnerTexts()).join('|'), 'Buat Kode Koneksi');
    await noServer.locator('button').click();
    await page.locator('#koneksi-dialog').waitFor({ state: 'visible' });
    check('button opens Kode Koneksi for that customer', await page.locator('#reg-code-customer option:checked').textContent(), 'PT Kosong');
    check('dialog holds keyboard focus', await page.evaluate(() => Boolean(document.activeElement.closest('#koneksi-dialog'))), true);
    await page.keyboard.press('Escape');
    check('Escape closes Kode Koneksi', await page.locator('#koneksi-dialog').isVisible(), false);
    check('empty customer page explains and offers the first step', (await page.locator('#installations-by-customer .empty-state').innerText()).includes('Server MDM adalah'), true);
    check('empty customer page button', await page.locator('#installations-by-customer .empty-action').innerText(), 'Buat Kode Koneksi');

    // Server yang belum pernah terhubung: pilih jalur dulu, baru isian; lisensinya tetap bisa dikirim.
    await page.locator('button.tab[data-tab="customers"]').click();
    await page.locator('#customers-table').getByText('PT X', { exact: true }).click();
    await page.locator('#installations-by-customer tbody tr', { hasText: 'PT X Bandung' }).getByRole('button', { name: 'Beri lisensi' }).click();
    await page.locator('#lw-body input[name="lw-kind"]').first().waitFor({ state: 'attached' });
    check('never connected: paths come before the fields', await page.locator('#lw-body').evaluate((body) => {
      const connect = [...body.querySelectorAll('button')].find((b) => b.textContent === 'Hubungkan dulu');
      return Boolean(connect && connect.compareDocumentPosition(body.querySelector('input[name="lw-kind"]')) & Node.DOCUMENT_POSITION_FOLLOWING);
    }), true);
    await send('never connected: license sent and waiting');

    // Keadaan bermasalah dibuat dengan mengubah jawaban server di browser.
    const insts = (await page.evaluate(async () => (await fetch('/v1/installations')).json())).installations;
    const [bandung, primary] = [insts.find((i) => i.name === 'PT X Bandung'), insts.find((i) => i.name === 'PT X Primary')];
    const soon = new Date(Date.now() + 5 * 86400000).toISOString();
    const fakeOverview = async (route) => {
      const res = await route.fetch();
      const json = await res.json();
      const base = { customer_id: bandung.customer_id, customer_name: 'PT X', installation_id: bandung.id, installation_name: bandung.name, at: soon };
      json.attention = [{ ...base, kind: 'expiring', severity: 'danger', days: 5 }, { ...base, kind: 'silent', severity: 'warn', days: 9 }, { ...base, kind: 'pending_pickup', severity: 'warn', days: 0 }];
      json.attention_total = 3;
      await route.fulfill({ response: res, json });
    };
    const fakeInstalls = async (route) => {
      const res = await route.fetch();
      const json = await res.json();
      for (const i of json.installations) if (i.id === primary.id) i.duplicate_warning = true;
      await route.fulfill({ response: res, json });
    };
    await page.route('**/v1/overview', fakeOverview);
    await page.route('**/v1/installations', fakeInstalls);
    await page.goto(api + '/#overview');
    await page.reload();
    await page.locator('#attention-list li', { hasText: 'Identitas ganda' }).waitFor({ timeout: 10000 });
    const rows = await page.locator('#attention-list li.attention-row').evaluateAll((list) => list.map((li) => li.querySelector('strong').textContent + ' > ' + [...li.querySelectorAll('button')].map((b) => b.textContent).join(',')));
    check('duplicate identity row', rows.some((r) => r.startsWith('Identitas ganda di server PT X Primary') && r.endsWith('> Periksa identitas')), true);
    check('expiring row renews', rows.some((r) => r.includes('habis dalam 5 hari') && r.endsWith('> Perpanjang')), true);
    check('silent row checks the server', rows.some((r) => r.includes('terputus 9 hari') && r.endsWith('> Periksa server')), true);
    check('pending row checks the server', rows.some((r) => r.includes('belum diambil') && r.endsWith('> Periksa server')), true);
    await page.locator('#attention-list li', { hasText: 'Identitas ganda' }).locator('button').click();
    await page.locator('#installation-detail').waitFor({ state: 'visible' });
    check('button lands on the server with the fix open', await page.getByRole('button', { name: 'Hapus peringatan identitas ganda' }).isVisible(), true);
    await page.getByRole('button', { name: 'Ganti identitas server…' }).click();
    check('identity change states the consequences first', (await page.locator('#rekey-panel .effects').innerText()).includes('identitas lama tidak bisa terhubung'), true);
    check('identity change needs the confirmation box', await page.locator('#rekey-ack').evaluate((b) => b.required && !b.checked), true);
    await page.locator('#rekey-cancel').click();
    await page.goto(api + '/#overview');
    await page.locator('#attention-list li', { hasText: 'habis dalam 5 hari' }).locator('button').click();
    await page.locator('#lw-body input[name="lw-kind"]').first().waitFor({ state: 'attached' });
    check('Perpanjang opens the form on renew', await page.locator('#lw-body input[name="lw-kind"]:checked').getAttribute('value'), 'renew');
    await page.unroute('**/v1/overview', fakeOverview);
    await page.unroute('**/v1/installations', fakeInstalls);

    const broken = (route) => route.fulfill({ status: 500, json: { error: 'error', reason: 'x' } });
    await page.route('**/v1/overview', broken);
    await page.goto(api + '/#overview');
    await page.reload();
    await page.locator('#overview-error').waitFor({ state: 'visible', timeout: 10000 });
    check('load failure says it could not be checked', (await page.locator('#overview-status').innerText()).includes('belum bisa diperiksa'), true);
    check('load failure never says Aman', (await page.locator('#tab-overview').innerText()).includes('Aman'), false);
    await page.unroute('**/v1/overview', broken);
    await page.locator('#retry-console').click();
    await noServer.waitFor({ timeout: 10000 });
    check('retry brings the list back', await page.locator('#overview-error').isVisible(), false);

    const search = async (p, q) => {
      await p.locator('#global-search').fill(q);
      return (await p.locator('#search-results .search-hit').evaluateAll((list) => list.map((b) => b.querySelector('small').textContent + ':' + b.querySelector('span').textContent))).join(' | ');
    };
    for (const [q, want] of [['void', 'Batalkan lisensi'], ['seat', 'Beri lisensi'], ['rekey', 'Ganti identitas server'], ['pin', 'Kunci di versi tertentu'], ['aktivasi', 'Kode aktivasi'], ['registrasi', 'Buat Kode Koneksi'], ['bandung', 'Server:PT X Bandung'], ['pt kosong', 'Pelanggan:PT Kosong'], ['budi@ptx', 'Pelanggan:PT X']]) {
      check(`search "${q}" finds ${want}`, (await search(page, q)).includes(want), true);
    }
    check('search with no match says so', (await search(page, 'zzzz-tidak-ada')) + '|' + (await page.locator('#search-results').innerText()).includes('Tidak ada hasil'), '|true');
    const licNo = (await page.evaluate(async () => (await fetch('/v1/licenses?limit=1')).json())).licenses[0];
    const licNumber = 'LIC-' + licNo.id.replace(/-/g, '').slice(0, 8).toUpperCase();
    await page.locator('#global-search').fill(licNumber);
    await page.locator('#search-results .search-hit', { hasText: licNumber }).waitFor({ timeout: 10000 });
    await page.locator('#global-search').press('ArrowDown');
    check('arrow down reaches the first result', await page.evaluate(() => document.activeElement.classList.contains('search-hit')), true);
    await page.keyboard.press('ArrowUp');
    check('arrow up returns to the box', await page.evaluate(() => document.activeElement.id), 'global-search');
    await page.keyboard.press('Enter');
    await page.locator('#license-detail').waitFor({ state: 'visible', timeout: 10000 });
    check('Enter opens the license', (await page.locator('#ld-code').innerText()).trim(), licNumber);
    await page.locator('#global-search').fill('pt');
    await page.locator('#global-search').press('Escape');
    check('Escape clears the search', (await page.locator('#search-results').isVisible()) + '|' + (await page.locator('#global-search').inputValue()), 'false|');
    await page.setViewportSize({ width: 390, height: 844 });
    await search(page, 'pt');
    check('search results at 390px do not scroll sideways', await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true);
    await page.setViewportSize({ width: 1280, height: 900 });

    // Peran: hanya halaman yang boleh dibuka yang muncul
    const op = { email: 'operator-e2e@cendoryx.example', display_name: 'Operator', role: 'operator', password: 'operator-e2e-pass-2026', enable_2fa: true };
    const opMade = await page.evaluate(async (body) => (await fetch('/v1/operators', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })).json(), op);
    for (const who of ['operator', 'viewer']) {
      const roleCtx = await browser.newContext({ viewport: { width: 1280, height: 900 } });
      const rp = await roleCtx.newPage();
      rp.on('pageerror', (e) => pageErrors.push(String(e)));
      await rp.goto(api + '/');
      await rp.locator('#login-email').fill(who === 'operator' ? op.email : viewer.email);
      await rp.locator('#login-password').fill(who === 'operator' ? op.password : viewer.password);
      if (who === 'operator') await rp.locator('#login-totp').fill(totp(opMade.totp_secret));
      await rp.locator('#login-form button[type="submit"]').click();
      const row = rp.locator('#attention-list li', { hasText: 'PT Kosong' });
      await row.waitFor({ timeout: 15000 });
      check(`${who}: attention button`, await row.locator('button').innerText(), who === 'operator' ? 'Buat Kode Koneksi' : 'Lihat pelanggan');
      check(`${who}: search hides owner pages`, /Backup|Pembaruan|Server & pemberitahuan|Ganti identitas/.test(await search(rp, 'a')) || (await search(rp, 'backup')).includes('Menu:'), false);
      check(`${who}: search Beri lisensi`, (await search(rp, 'beri lisensi')).includes('Menu:Beri lisensi'), who === 'operator');
      await rp.locator('#global-search').press('Escape');
      await rp.goto(api + '/#security');
      await rp.locator('#settings-subtabs').waitFor({ state: 'visible' });
      check(`${who}: settings sections`, (await rp.locator('#settings-subtabs button:visible').allInnerTexts()).join('|'), 'Keamanan|Rilis|Riwayat aktivitas');
      await row.page().goto(api + '/#customers');
      await rp.locator('#customers-table').getByText('PT Kosong', { exact: true }).click();
      check(`${who}: empty page button`, await rp.locator('#installations-by-customer .empty-action').count(), who === 'operator' ? 1 : 0);
      await roleCtx.close();
    }

    // Operator bergantian di tab yang sama, tanpa memuat ulang
    const filledSecrets = () => page.evaluate(() => [...document.querySelectorAll('input[type="password"], input[maxlength="6"]')].filter((i) => i.value).map((i) => i.id).join(','));
    const logout = async () => {
      await page.locator('#logout-btn').click();
      await page.locator('#login-email').waitFor({ state: 'visible', timeout: 10000 });
    };
    const login = async (who, pass, code) => {
      await page.locator('#login-email').fill(who);
      await page.locator('#login-password').fill(pass);
      await page.locator('#login-totp').fill(code);
      await page.locator('#login-form button[type="submit"]').click();
      await page.locator('#console-view').waitFor({ state: 'visible', timeout: 15000 });
      await page.waitForLoadState('networkidle');
    };
    await page.goto(api + '/#customers');
    await openRow();
    await page.locator('#lw-password').fill(password);
    await page.locator('#lw-totp').fill('123456');
    await page.locator('#global-search').fill('bandung');
    await logout();
    check('logout leaves no password or code behind', await filledSecrets(), '');
    // Kode Operator sudah dipakai di atas; tunggu kode berikutnya.
    await page.waitForTimeout(30500 - (Date.now() % 30000));
    await login(op.email, op.password, totp(opMade.totp_secret));
    check('next operator: every secret field is empty', await filledSecrets(), '');
    check('next operator: search is empty', await page.locator('#global-search').inputValue(), '');
    await page.goto(api + '/#issue');
    await page.locator('#tab-wizard').waitFor({ state: 'visible' });
    check('next operator: the previous form is gone', await page.locator('#lw-body input[name="lw-kind"]:checked').count(), 0);
    await logout();

    await login(email, password, await freshTotp());
    const reset = await page.evaluate(async ([id, body]) => (await fetch('/v1/operators/' + id, { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })).status,
      [opMade.operator.id, { reset_2fa: true, password, totp_code: await freshTotp() }]);
    check('owner resets the operator 2FA', reset, 200);
    await logout();
    await login(op.email, op.password, '');
    const enrolling = async (label) => check(label, (await page.locator('#section-title').innerText()) + '|' + (await page.locator('#self-enroll-2fa-panel').isVisible()) + '|' + (await page.locator('.tab-panel:visible:not(#self-enroll-2fa-panel)').count()), 'Pasang kode pengaman (wajib)|true|0');
    await enrolling('enrollment screen is forced');
    for (const tab of await page.locator('#nav-tabs [data-tab]:visible').all()) await tab.click();
    await enrolling('side menu opens no page before enrollment');
    for (const hash of ['customers', 'issue', 'security']) await page.evaluate((h) => { location.hash = h; }, hash);
    await page.waitForTimeout(300);
    await enrolling('address opens no page before enrollment');
  } finally {
    await browser.close();
  }

  check('browser page errors', pageErrors.length, 0);
  if (pageErrors.length > 0) console.error('pageErrors:', pageErrors);
  console.log(`SUMMARY: failures=${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
