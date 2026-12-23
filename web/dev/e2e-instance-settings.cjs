#!/usr/bin/env node
// End-to-end proof of the installation settings card (pilot plan Task 2): an instance admin
// points SMTP at a mail sink from the dashboard, saves, sends a test mail that really arrives,
// stores and removes an SMTP password (sealed with the master key), changes a security value,
// and sees every value survive a reload. The original values are restored at the end.
//
//   node dev/e2e-instance-settings.cjs [totp-code]
//
// Prerequisites (this script starts no servers besides its own SMTP sink): an authenticated
// API on 18778 with CENDORYX_ALLOWED_ORIGINS=http://localhost:5173 and CENDORYX_MASTER_KEY
// set, `pnpm dev` on 5173, and a dev admin that is instance admin. The sink listens on
// 127.0.0.1:31025 (CENDORYX_E2E_SMTP_PORT) and the API must be able to reach it.
const net = require('node:net');
const { chromium } = require('playwright-core');
const code = process.argv[2] || process.env.CENDORYX_TOTP || '';
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18778';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const smtpPort = Number(process.env.CENDORYX_E2E_SMTP_PORT || 31025);
const tag = 'e2e-' + Date.now().toString(36);
const recipient = `${tag}@sink.example`;
let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

// Minimal SMTP sink: accepts everything and records the RCPT TO of each delivered message.
const delivered = [];
const sink = net.createServer((sock) => {
  let buf = '', inData = false, rcpt = [];
  const say = (s) => sock.write(s + '\r\n');
  say('220 e2e-sink ESMTP');
  sock.on('data', (chunk) => {
    buf += chunk.toString('utf8');
    let i;
    while ((i = buf.indexOf('\r\n')) >= 0) {
      const line = buf.slice(0, i); buf = buf.slice(i + 2);
      if (inData) {
        if (line === '.') { inData = false; delivered.push(...rcpt); rcpt = []; say('250 queued') }
        continue;
      }
      const up = line.toUpperCase();
      if (up.startsWith('RCPT TO:')) { rcpt.push(line.slice(8).replace(/[<>\s]/g, '')); say('250 OK') }
      else if (up === 'DATA') { inData = true; say('354 go ahead') }
      else if (up === 'QUIT') { say('221 bye'); sock.end() }
      else if (up.startsWith('EHLO') || up.startsWith('HELO')) say('250 e2e-sink')
      else say('250 OK');
    }
  });
  sock.on('error', () => {});
});

(async () => {
  await new Promise((res, rej) => sink.once('error', rej).listen(smtpPort, '127.0.0.1', res));
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1100 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  const call = (method, path, body) => page.evaluate(async ({ base, method, path, body }) => {
    const headers = { Accept: 'application/json' };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const res = await fetch(base + path, { method, credentials: 'include', headers, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await res.text();
    let json = null;
    try { json = text ? JSON.parse(text) : null } catch { /* not json */ }
    return { status: res.status, json };
  }, { base: api, method, path, body });
  const card = () => page.locator('div.mx-auto').filter({ hasText: 'Applies to this whole Cendoryx server' }).last();
  const openSettings = async () => {
    await page.goto(`${dashboard}/?api=${api}#/settings?tab=server`, { waitUntil: 'domcontentloaded' });
    await page.getByLabel('SMTP server (host:port)').waitFor({ timeout: 20000 });
  };
  const save = async () => {
    await card().getByRole('button', { name: 'Save', exact: true }).click();
    await page.getByText('Saved. Every server process', { exact: false }).waitFor({ timeout: 15000 });
  };
  let original = null;

  try {
    await page.goto(`${dashboard}/?api=${api}#/settings?tab=server`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    if (code) {
      await page.getByLabel('Authenticator code').fill(code);
      await page.getByRole('button', { name: 'Verify code' }).click();
    }
    await page.getByLabel('SMTP server (host:port)').waitFor({ timeout: 20000 });
    const before = await call('GET', '/v1/instance/settings');
    check('instance admin can read the settings', before.status, 200);
    original = before.json;
    check('the server has a master key', original.secrets_writable, true);
    await openSettings();

    // --- SMTP from the dashboard, then a real test mail ------------------------------------
    await page.getByLabel('SMTP server (host:port)').fill(`127.0.0.1:${smtpPort}`);
    await page.getByLabel('Sender address').fill(`cendoryx-${tag}@sink.example`);
    await save();
    const afterSmtp = await call('GET', '/v1/instance/settings');
    check('the server stored the SMTP address', afterSmtp.json.smtp_addr, `127.0.0.1:${smtpPort}`);
    await page.getByLabel('Test email recipient').fill(recipient);
    await card().getByRole('button', { name: 'Send test' }).first().click();
    await page.getByText(`Test sent to ${recipient}`, { exact: false }).waitFor({ timeout: 20000 });
    check('the sink received the test mail', delivered.includes(recipient), true);

    // --- a secret: stored sealed, shown only as "set", removable ---------------------------
    await page.getByLabel('SMTP password').fill('sink-password-' + tag);
    await save();
    const withSecret = await call('GET', '/v1/instance/settings');
    check('the password is reported as set', withSecret.json.smtp_password_set, true);
    check('the password itself is never returned', JSON.stringify(withSecret.json).includes('sink-password-'), false);
    await page.getByText('A value is stored. Type to replace it.').first().waitFor({ timeout: 10000 });
    await page.getByText('Remove the stored value').first().click();
    await save();
    const cleared = await call('GET', '/v1/instance/settings');
    check('the password was removed', cleared.json.smtp_password_set, false);

    // --- a security value -----------------------------------------------------------------
    const hours = original.session_hours === 9 ? 10 : 9;
    await card().getByRole('radio', { name: 'Security' }).click();
    await page.getByLabel('Session length (hours)').fill(String(hours));
    await save();
    check('the session length was stored', (await call('GET', '/v1/instance/settings')).json.session_hours, hours);
    await page.getByLabel('Session length (hours)').fill('999');
    await card().getByRole('button', { name: 'Save', exact: true }).click();
    await card().getByRole('alert').waitFor({ timeout: 10000 });
    check('an out-of-range value is refused', (await call('GET', '/v1/instance/settings')).json.session_hours, hours);

    // --- everything survives a reload -----------------------------------------------------
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByLabel('SMTP server (host:port)').waitFor({ timeout: 20000 });
    check('SMTP address after reload', await page.getByLabel('SMTP server (host:port)').inputValue(), `127.0.0.1:${smtpPort}`);
    await card().getByRole('radio', { name: 'Security' }).click();
    check('session length after reload', await page.getByLabel('Session length (hours)').inputValue(), String(hours));
  } catch (e) {
    console.error('aborted: ' + (e && e.message ? e.message : e));
    if (process.env.CENDORYX_E2E_SHOT) await page.screenshot({ path: process.env.CENDORYX_E2E_SHOT, fullPage: true }).catch(() => {});
    failures++;
  } finally {
    if (original) {
      const restore = await call('PUT', '/v1/instance/settings', {
        smtp_addr: original.smtp_addr, smtp_from: original.smtp_from, session_hours: original.session_hours,
      }).catch(() => ({ status: 0 }));
      check('original values restored', restore.status, 200);
    }
    check('no page errors', pageErrors.length, 0);
    await browser.close();
    sink.close();
    console.log(`failures: ${failures}`);
    process.exit(failures ? 1 : 0);
  }
})();
