#!/usr/bin/env node
// End-to-end proof of the agent APK managed from the dashboard (pilot plan Task 4). An
// instance admin uploads the real agent build on the Agent APK tab; an unsigned copy and a
// non-APK are refused; the server serves the build at /agent/cendoryx-agent.apk without a
// session; the signing-certificate checksum it shows equals the one apksigner reports; and a
// token issued on the Enrollment page with Wi-Fi gives a QR payload that is ready for a
// factory-reset device (download location, checksum, Wi-Fi extras).
//
//   node dev/e2e-agent-apk.cjs [path/to/agent.apk]
//
// Prerequisites: the API on 18781 with CENDORYX_DATA_DIR + CENDORYX_MASTER_KEY, a non-loopback
// CENDORYX_AGENT_PUBLIC_URL (+ pins) and
// CENDORYX_ALLOWED_ORIGINS=http://localhost:5173; `pnpm dev` on 5173; a dev admin that is
// instance admin; the debug agent build (or a path) and apksigner from the Android SDK.
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const { execFileSync } = require('node:child_process');
const { chromium } = require('playwright-core');
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18781';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const apkPath = path.resolve(process.argv[2] || path.join(__dirname, '..', '..', 'agent-android', 'app', 'build', 'outputs', 'apk', 'debug', 'app-debug.apk'));
let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

// The independent expected checksum: apksigner's SHA-256 of the signer certificate.
function apksignerChecksum(file) {
  const sdk = process.env.ANDROID_HOME || path.join(process.env.LOCALAPPDATA || '', 'Android', 'Sdk');
  const tools = fs.readdirSync(path.join(sdk, 'build-tools')).sort().reverse();
  const bin = path.join(sdk, 'build-tools', tools[0], process.platform === 'win32' ? 'apksigner.bat' : 'apksigner');
  // A .bat needs cmd; quote both paths (the repo path has spaces).
  const out = process.platform === 'win32'
    ? execFileSync('cmd.exe', ['/d', '/s', '/c', `""${bin}" verify --print-certs "${file}""`], { encoding: 'utf8', windowsVerbatimArguments: true })
    : execFileSync(bin, ['verify', '--print-certs', file], { encoding: 'utf8' });
  const m = /certificate SHA-256 digest: ([0-9a-f]{64})/.exec(out);
  if (!m) throw new Error('apksigner printed no certificate digest');
  return Buffer.from(m[1], 'hex').toString('base64url');
}

// A copy of the APK with its APK Signing Block cut out: a genuinely unsigned build.
function stripSigningBlock(buf) {
  const eocd = buf.lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06]));
  const cd = buf.readUInt32LE(eocd + 16);
  if (buf.subarray(cd - 16, cd).toString('latin1') !== 'APK Sig Block 42') throw new Error('no signing block to strip');
  const size = Number(buf.readBigUInt64LE(cd - 24));
  const start = cd - size - 8;
  const out = Buffer.concat([buf.subarray(0, start), buf.subarray(cd)]);
  out.writeUInt32LE(start, eocd - (cd - start) + 16);
  return out;
}

(async () => {
  const raw = fs.readFileSync(apkPath);
  const sha = crypto.createHash('sha256').update(raw).digest('hex');
  const expected = apksignerChecksum(apkPath);
  console.log(`apk ${apkPath} sha256=${sha.slice(0, 16)}… apksigner checksum=${expected}`);
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'cdx-apk-'));
  const unsignedPath = path.join(tmp, 'unsigned.apk');
  fs.writeFileSync(unsignedPath, stripSigningBlock(raw));
  const junkPath = path.join(tmp, 'junk.apk');
  fs.writeFileSync(junkPath, 'not an apk');

  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1200 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  const call = (method, p, body) => page.evaluate(async ({ base, method, p, body }) => {
    const headers = { Accept: 'application/json' };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const res = await fetch(base + p, { method, credentials: 'include', headers, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await res.text();
    let json = null;
    try { json = text ? JSON.parse(text) : null } catch { /* not json */ }
    return { status: res.status, json };
  }, { base: api, method, p, body });
  const card = () => page.locator('div.mx-auto').filter({ hasText: 'Applies to this whole Cendoryx server' }).last();
  let tokenId = '';

  try {
    await page.goto(`${dashboard}/?api=${api}#/settings?tab=server`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByLabel('SMTP server (host:port)').waitFor({ timeout: 20000 });
    await card().getByRole('radio', { name: 'Agent APK' }).click();
    await page.getByLabel('Agent APK file').waitFor({ timeout: 10000 });

    // --- refused uploads leave nothing behind ----------------------------------------------
    for (const [label, file, text] of [['unsigned build', unsignedPath, 'not signed'], ['not an APK', junkPath, 'not a readable APK']]) {
      await page.getByLabel('Agent APK file').setInputFiles(file);
      await card().getByRole('button', { name: 'Upload', exact: true }).click();
      await card().getByRole('alert').filter({ hasText: text }).waitFor({ timeout: 20000 });
      check(`${label} refused`, true, true);
    }

    // --- the real build ---------------------------------------------------------------------
    await page.getByLabel('Agent APK file').setInputFiles(apkPath);
    await page.getByLabel('Also offer it to enrolled devices').selectOption('stable');
    await card().getByRole('button', { name: 'Upload', exact: true }).click();
    await page.getByTestId('agent-apk-checksum').waitFor({ timeout: 60000 });
    check('checksum shown equals apksigner', (await page.getByTestId('agent-apk-checksum').innerText()).trim(), expected);
    check('version read from the manifest', (await page.getByTestId('agent-apk-version').innerText()).trim(), process.env.CENDORYX_AGENT_APK_VERSION || '0.2.0-agent-loop (2)');
    const url = (await page.getByTestId('agent-apk-url').innerText()).trim();
    check('download URL', url, `${api}/agent/cendoryx-agent.apk`);
    const status = (await page.getByRole('status').filter({ hasText: /Uploaded/ }).first().innerText()).trim();
    check('upload published or reported on the catalog', /published on the stable channel|already in the update catalog/.test(status), true);

    // --- public download, no session --------------------------------------------------------
    const dl = await fetch(url);
    const body = Buffer.from(await dl.arrayBuffer());
    check('download without a session', dl.status, 200);
    check('downloaded bytes equal the build', crypto.createHash('sha256').update(body).digest('hex'), sha);

    // --- a token with Wi-Fi gives a QR ready for a factory-reset device ---------------------
    // A blank device only downloads over HTTPS from a non-loopback name: the dashboard URL
    // from the network settings, not this local test origin.
    const dashboardURL = process.env.CENDORYX_AGENT_APK_DASHBOARD_URL || 'https://mdm.sinarlogam.example';
    check('dashboard HTTPS URL saved', (await call('PUT', '/v1/instance/settings', { dashboard_url: dashboardURL })).status, 200);
    const qrUrl = `${dashboardURL}/agent/cendoryx-agent.apk`;

    await page.goto(`${dashboard}/?api=${api}#/enrollment`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('enroll-advanced-from-start').locator('summary').first().click();
    await page.getByText('Wi-Fi for a factory-reset device').click({ timeout: 20000 });
    await page.getByLabel('Network name (SSID)').fill('Gudang-E2E');
    await page.getByLabel('Password', { exact: true }).fill('rahasia-123');
    await page.getByRole('button', { name: 'Issue token' }).click();
    await page.getByText('This QR provisions a factory-reset device', { exact: false }).waitFor({ timeout: 20000 });
    check('QR card says it provisions a factory-reset device', true, true);
    await page.getByText('QR payload (JSON)').click();
    const payload = JSON.parse(await page.locator('details pre').last().innerText());
    const k = (s) => payload['android.app.extra.' + s];
    check('payload download location', k('PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION'), qrUrl);
    check('payload signature checksum', k('PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM'), expected);
    check('payload Wi-Fi SSID', k('PROVISIONING_WIFI_SSID'), 'Gudang-E2E');
    check('payload Wi-Fi password', k('PROVISIONING_WIFI_PASSWORD'), 'rahasia-123');
    check('payload Wi-Fi security', k('PROVISIONING_WIFI_SECURITY_TYPE'), 'WPA');
    check('payload carries the pin', (k('PROVISIONING_ADMIN_EXTRAS_BUNDLE').server_spki_pins || '').length > 40, true);
    const list = await call('GET', '/v1/enrollment-tokens?page_size=5');
    const tok = (list.json.tokens || []).find((x) => x.wifi_ssid === 'Gudang-E2E');
    tokenId = tok ? tok.id : '';
    check('the token list shows the SSID', Boolean(tok), true);
    check('the token list never shows the password', JSON.stringify(list.json).includes('rahasia-123'), false);
  } catch (e) {
    console.error('aborted: ' + (e && e.message ? e.message : e));
    if (process.env.CENDORYX_E2E_SHOT) await page.screenshot({ path: process.env.CENDORYX_E2E_SHOT, fullPage: true }).catch(() => {});
    failures++;
  } finally {
    if (tokenId) await call('POST', `/v1/enrollment-tokens/${tokenId}/revoke`).catch(() => {});
    check('no page errors', pageErrors.length, 0);
    await browser.close();
    fs.rmSync(tmp, { recursive: true, force: true });
    console.log(`failures: ${failures}`);
    process.exit(failures ? 1 : 0);
  }
})();
