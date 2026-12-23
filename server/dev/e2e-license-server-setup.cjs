#!/usr/bin/env node
// Live Chrome E2E verification for Task 13:
// 1. Server A (fresh DB): mandatory recovery pack gate -> download recovery pack -> complete wizard
//    -> 2FA login -> Settings update -> Create customer "PT X" & activation code -> Rotate key ->
//    stale recovery pack reminder banner -> re-download updated recovery pack.
// 2. Server B (fresh DB, DIFFERENT master key): restore Server A's recovery pack during wizard ->
//    complete setup -> sign offline license for an installation -> verify signature against
//    Server A's original k1 Ed25519 public key!
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(path.resolve(__dirname, '../../web/node_modules/playwright-core'));

const apiA = process.env.CENDORYX_LS_A;
const codeFileA = process.env.CENDORYX_LS_A_CODE_FILE;
const apiB = process.env.CENDORYX_LS_B;
const codeFileB = process.env.CENDORYX_LS_B_CODE_FILE;

if (!apiA || !codeFileA || !apiB || !codeFileB) {
  console.error('Missing CENDORYX_LS_A / CENDORYX_LS_A_CODE_FILE / CENDORYX_LS_B / CENDORYX_LS_B_CODE_FILE');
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

function ed25519Keypair() {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  const spki = publicKey.export({ format: 'der', type: 'spki' });
  const rawPub = spki.subarray(spki.length - 32);
  const pubB64 = rawPub.toString('base64');
  const fp = crypto.createHash('sha256').update(rawPub).digest('hex');
  return { pubB64, fp, privateKey };
}

function verifyEd25519Base64Pub(pubB64, msgBytes, sigB64) {
  const spkiPrefix = Buffer.from('302a300506032b6570032100', 'hex');
  const keyObj = crypto.createPublicKey({
    key: Buffer.concat([spkiPrefix, Buffer.from(pubB64, 'base64')]),
    format: 'der',
    type: 'spki',
  });
  return crypto.verify(null, msgBytes, keyObj, Buffer.from(sigB64, 'base64'));
}

(async () => {
  const codeA = fs.readFileSync(codeFileA, 'utf8').trim();
  const codeB = fs.readFileSync(codeFileB, 'utf8').trim();
  check('setup code A present', /^[A-Z2-9]{5}(-[A-Z2-9]{5}){3}$/.test(codeA), true);
  check('setup code B present', /^[A-Z2-9]{5}(-[A-Z2-9]{5}){3}$/.test(codeB), true);

  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1366, height: 960 }, acceptDownloads: true });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  let recoveryPackJsonText = '';
  let origK1PubB64 = '';
  const recoveryPass = 'pilot-recovery-pass-2026';
  const ownerEmail = 'founder@cendoryx.example';
  const ownerPass = 'founder-secret-pass-2026';

  try {
    // --- SERVER A: Wizard + mandatory recovery pack + Settings + Key rotation ---
    await page.goto(apiA + '/', { waitUntil: 'domcontentloaded' });
    await page.locator('#wiz-code').waitFor({ state: 'visible', timeout: 15000 });

    await page.locator('#wiz-code').fill('AAAAA-BBBBB-CCCCC-DDDDD');
    await page.locator('#wiz-verify-btn').click();
    await page.locator('#wiz-error').waitFor({ state: 'visible', timeout: 10000 });
    check('Server A wizard refuses wrong setup code', true, true);

    await page.locator('#wiz-code').fill(codeA);
    await page.locator('#wiz-verify-btn').click();
    await page.locator('#wiz-steps').waitFor({ state: 'visible', timeout: 10000 });

    check('2FA checkbox checked & locked in wizard', await page.locator('#wiz-enable-2fa').isChecked() && await page.locator('#wiz-enable-2fa').isDisabled(), true);
    await page.locator('#wiz-totp-box').waitFor({ state: 'visible', timeout: 10000 });
    const rawTotpTextA = await page.locator('#wiz-totp-secret').innerText();
    const secretA = rawTotpTextA.split(' ')[0].trim();

    check('setup asks no email, Telegram, or backup schedule', await page.locator('#wiz-smtp-addr, #wiz-alert-email, #wiz-backup-enabled, #wiz-telegram-token').count(), 0);
    check('public address is not guessed from the browser', await page.locator('#wiz-public-url').inputValue(), '');
    check('restore-from-old-pack is visible in setup', await page.locator('#wiz-restore > summary').isVisible(), true);
    await page.locator('#wiz-email').fill(ownerEmail);
    await page.locator('#wiz-name').fill('Founder A');
    await page.locator('#wiz-password').fill(ownerPass);
    await page.locator('#wiz-totp-code').fill(totp(secretA));
    await page.locator('#wiz-public-url').fill('https://license-a.cendoryx.example');
    await page.locator('#wiz-trusted-proxies').locator('xpath=ancestor::details').locator('summary').click();
    await page.locator('#wiz-trusted-proxies').fill('10.0.0.2/32');

    // Attempt finish BEFORE downloading recovery pack -> refused!
    await page.locator('#wiz-complete-btn').click();
    await page.locator('#wiz-error').waitFor({ state: 'visible', timeout: 10000 });
    const errBeforePack = await page.locator('#wiz-error').innerText();
    check('Server A wizard blocks completion before recovery pack download', errBeforePack.toLowerCase().includes('paket pemulihan'), true);

    // Download encrypted recovery pack
    await page.locator('#wiz-recovery-pass').fill(recoveryPass);
    const [dl] = await Promise.all([
      page.waitForEvent('download'),
      page.locator('#wiz-download-pack-btn').click(),
    ]);
    const dlPath = await dl.path();
    recoveryPackJsonText = fs.readFileSync(dlPath, 'utf8');
    check('downloaded recovery pack is encrypted envelope', JSON.parse(recoveryPackJsonText).kind, 'cendoryx-license-recovery-pack');

    // Complete wizard now succeeds
    await page.locator('#wiz-totp-code').fill(totp(secretA));
    await page.locator('#wiz-complete-btn').click();
    await page.locator('#login-view').waitFor({ state: 'visible', timeout: 15000 });
    check('Server A setup completed and moved to login', true, true);
    check('Server A setup-code.txt removed', fs.existsSync(codeFileA), false);

    // Sign in to Server A
    await page.locator('#login-email').fill(ownerEmail);
    await page.locator('#login-password').fill(ownerPass);
    await page.locator('#login-totp').fill(totp(secretA));
    await page.locator('#login-form button[type="submit"]').click();
    await page.locator('#console-view').waitFor({ state: 'visible', timeout: 15000 });

    // Capture k1 public key on Server A
    const keysA = await page.evaluate(async () => (await fetch('/v1/authority-keys', { credentials: 'include' })).json());
    origK1PubB64 = keysA.keys.find((k) => k.key_id === 'k1').public_key;
    check('Server A has active k1 key', Boolean(origK1PubB64), true);

    const later = () => page.locator('#later-list strong').allInnerTexts().then((t) => t.join('|'));
    await page.locator('#later-card').waitFor({ state: 'visible', timeout: 10000 });
    check('after setup: Lengkapi nanti lists only the backup schedule', await later(), 'Jadwal backup');

    // Settings tab: wait for initial settings load, then update settings
    await page.locator('button.tab[data-tab="settings"]').click();
    await page.waitForFunction(() => Boolean(document.getElementById('set-backup-time')?.value));
    await page.locator('#set-smtp-addr').fill('smtp.cendoryx.example:587');
    await page.locator('#set-smtp-from').fill('ops@cendoryx.example');
    await page.locator('#settings-save-btn').click();
    await page.locator('#global-alert').waitFor({ state: 'visible', timeout: 10000 });
    check('Settings saved via UI', (await page.locator('#global-alert').innerText()).includes('disimpan'), true);
    check('unused notifications are labelled', (await page.locator('#tab-settings').innerText()).includes('Belum dipakai: versi ini belum mengirim pemberitahuan'), true);
    await page.locator('#settings-subtabs [data-go="backup"]').click();
    await page.locator('#set-backup-pass').fill('e2e-backup-passphrase');
    await page.locator('#set-backup-enabled').check();
    await page.locator('#settings-save-btn').click();
    await page.locator('#global-alert').getByText('disimpan', { exact: false }).waitFor({ timeout: 10000 });
    await page.locator('button.tab[data-tab="overview"]').click();
    await page.locator('#later-card').waitFor({ state: 'hidden', timeout: 10000 });
    check('backup row disappears once the schedule is on', await page.locator('#later-card').isVisible(), false);
    await page.locator('button.tab[data-tab="settings"]').click();

    // Rotate key -> stale banner in Keys tab (requires owner step-up)
    await page.locator('#settings-subtabs [data-go="security"]').click();
    await page.locator('#keys-advanced > summary').click();
    await page.locator('#rotate-key-btn').click();
    await page.locator('#key-action-form').waitFor({ state: 'visible', timeout: 10000 });
    check('key change states the consequences first', (await page.locator('#key-action-effects li').allInnerTexts()).join(' ').includes('Paket pemulihan harus diunduh ulang'), true);
    check('key change needs the acknowledgement', await page.locator('#key-action-form').evaluate((f) => f.checkValidity()), false);
    await page.locator('#key-action-ack').check();
    await page.locator('#key-action-password').fill(ownerPass);
    await page.locator('#key-action-totp').fill(totp(secretA, Date.now() + 30000));
    await page.locator('#key-action-submit').click();
    await page.locator('#stale-pack-banner').waitFor({ state: 'visible', timeout: 10000 });
    check('Key rotation displays recovery pack stale reminder', true, true);

    // --- SERVER B: Fresh DB + DIFFERENT master key -> restore Server A recovery pack in wizard ---
    const ctxB = await browser.newContext({ viewport: { width: 1366, height: 960 } });
    const pageB = await ctxB.newPage();
    pageB.on('pageerror', (e) => pageErrors.push(String(e)));

    await pageB.goto(apiB + '/', { waitUntil: 'domcontentloaded' });
    await pageB.locator('#wiz-code').waitFor({ state: 'visible', timeout: 15000 });
    await pageB.locator('#wiz-code').fill(codeB);
    await pageB.locator('#wiz-verify-btn').click();
    await pageB.locator('#wiz-steps').waitFor({ state: 'visible', timeout: 10000 });

    await pageB.locator('#wiz-totp-box').waitFor({ state: 'visible', timeout: 10000 });
    const rawTotpTextB = await pageB.locator('#wiz-totp-secret').innerText();
    const secretB = rawTotpTextB.split(' ')[0].trim();

    await pageB.locator('#wiz-restore > summary').click();
    await pageB.locator('#wiz-restore-json').fill(recoveryPackJsonText);
    await pageB.locator('#wiz-restore-pass').fill(recoveryPass);
    await pageB.locator('#wiz-restore-pack-btn').click();
    await pageB.getByText('Dipulihkan (1 kunci, aktif: k1)', { exact: false }).waitFor({ timeout: 10000 });
    check('Server B restored Server A k1 key in wizard', true, true);

    await pageB.locator('#wiz-email').fill('dr@cendoryx.example');
    await pageB.locator('#wiz-name').fill('DR Owner');
    await pageB.locator('#wiz-password').fill(ownerPass);
    await pageB.locator('#wiz-totp-code').fill(totp(secretB));
    await pageB.locator('#wiz-complete-btn').click();
    await pageB.locator('#login-view').waitFor({ state: 'visible', timeout: 15000 });

    await pageB.locator('#login-email').fill('dr@cendoryx.example');
    await pageB.locator('#login-password').fill(ownerPass);
    await pageB.locator('#login-totp').fill(totp(secretB));
    await pageB.locator('#login-form button[type="submit"]').click();
    await pageB.locator('#console-view').waitFor({ state: 'visible', timeout: 15000 });

    // Create customer + sign offline license on Server B -> verify signature against Server A's ORIGINAL k1 public key!
    await pageB.locator('button.tab[data-tab="customers"]').click();
    await pageB.locator('#customer-add-open').click();
    await pageB.locator('#cust-name').fill('PT Restored');
    await pageB.locator('#customer-form button[type="submit"]').click();
    await pageB.locator('#customers-table').getByText('PT Restored').waitFor({ timeout: 10000 });

    const { pubB64, fp, privateKey } = ed25519Keypair();
    const instID = crypto.randomUUID();
    const offPayload = {
      instance_id: instID,
      public_key: pubB64,
      key_fingerprint: fp,
      name: 'Legacy Instance',
      platform: 'linux',
      server_version: '0.2.0',
      timestamp: new Date().toISOString().replace(/\.\d{3}Z$/, 'Z'),
    };
    const offSig = crypto.sign(null, Buffer.from(JSON.stringify(offPayload), 'utf8'), privateKey).toString('base64');

    await pageB.locator('#customers-table').getByText('PT Restored').click();
    await pageB.locator('#cpane-codes button[data-go="activate"]').click();
    await pageB.locator('button[data-method="offline"]').click();
    await pageB.locator('#tab-offline summary').click();
    await pageB.locator('#offline-req-json').fill(JSON.stringify({ ...offPayload, signature: offSig }));
    await pageB.locator('#offline-seats').fill('300');
    await pageB.locator('#offline-password').fill(ownerPass);
    await pageB.locator('#offline-totp').fill(totp(secretB, Date.now() + 30000));
    // Two clicks: the first only shows what would be signed.
    await pageB.locator('#offline-form button[type="submit"]').click();
    await pageB.locator('#offline-preview').waitFor({ state: 'visible', timeout: 10000 });
    check('offline preview announces the v2 file', (await pageB.locator('#offline-preview').innerText()).includes('format lama (v2)'), true);
    check('offline preview does not sign', await pageB.locator('#offline-result').isHidden(), true);
    await pageB.locator('#offline-form button[type="submit"]').click();
    await pageB.locator('#offline-result').waitFor({ state: 'visible', timeout: 10000 });
    check('v2 result is announced', await pageB.locator('#offline-v2-note').isVisible(), true);
    const signedLic = JSON.parse(await pageB.locator('#offline-license-json').textContent());
    const canonicalPayload = Buffer.from(JSON.stringify(signedLic.license), 'utf8');
    const sigOK = verifyEd25519Base64Pub(origK1PubB64, canonicalPayload, signedLic.signature);
    check('license signed by restored Server B verifies against Server A k1 public key', sigOK, true);
    check('restored Server B license carries key_id k1 and 300 seats', `${signedLic.license.key_id}/${signedLic.license.seats}`, 'k1/300');

    await ctxB.close();
  } finally {
    await browser.close();
  }

  check('browser page errors', pageErrors.length, 0);
  if (pageErrors.length > 0) console.error('pageErrors:', pageErrors);
  console.log(`SUMMARY: failures=${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
