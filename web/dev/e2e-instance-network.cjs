#!/usr/bin/env node
// End-to-end proof of the network settings (pilot plan Task 3). The dashboard talks to the
// API THROUGH an HTTP reverse proxy (dev/devproxy, standing in for Zoraxy's HTTP Proxy) and
// the device listener is reached THROUGH a TCP stream proxy (Zoraxy's Stream Proxy). An
// instance admin sets the device address, an extra certificate name and the trusted
// proxies on the Network tab; the listener then serves a new leaf carrying that name
// without a restart, the served chain matches the pin, and a new enrollment token carries
// the address and the pin. Values are restored at the end.
//
//   node dev/e2e-instance-network.cjs
//
// Prerequisites: the API with CENDORYX_DATA_DIR + CENDORYX_MASTER_KEY (managed PKI),
// dashboard listener on 18781, agent listener on 18783, CENDORYX_ALLOWED_ORIGINS=
// http://localhost:5173; `devproxy -tcp 127.0.0.1:18782=127.0.0.1:18783 -http
// localhost:18790=http://localhost:18781`; `pnpm dev` on 5173; a dev admin that is
// instance admin.
const crypto = require('node:crypto');
const tls = require('node:tls');
const { chromium } = require('playwright-core');
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18790'; // through the HTTP proxy
const stream = { host: '127.0.0.1', port: Number(process.env.CENDORYX_STREAM_PORT || 18782) };
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const tag = 'e2e-' + Date.now().toString(36);
const extraName = `${tag}.cendoryx.test`;
// A new device address must not be loopback, so it is a name; the handshakes still dial the local listener.
const deviceHost = `device-${tag}.cendoryx.test`;
let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

// One TLS handshake through the stream proxy: the served leaf names and the CA's pin.
function handshake(servername) {
  return new Promise((resolve, reject) => {
    const s = tls.connect({ ...stream, servername, rejectUnauthorized: false }, () => {
      const leaf = s.getPeerCertificate(true);
      const ca = leaf.issuerCertificate && leaf.issuerCertificate !== leaf ? leaf.issuerCertificate : null;
      let pin = '';
      if (ca && ca.raw) {
        const spki = new crypto.X509Certificate(ca.raw).publicKey.export({ type: 'spki', format: 'der' });
        pin = crypto.createHash('sha256').update(spki).digest('base64');
      }
      s.end();
      resolve({ san: leaf.subjectaltname || '', issuer: (leaf.issuer && leaf.issuer.CN) || '', pin });
    });
    s.on('error', reject);
    s.setTimeout(10000, () => { s.destroy(new Error('handshake timeout')); });
  });
}

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1200 } });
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
  let original = null;

  try {
    // --- sign in and open the settings THROUGH the HTTP proxy ------------------------------
    await page.goto(`${dashboard}/?api=${api}#/settings?tab=server`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
    await page.locator('input[autocomplete="username"]').fill(email);
    await page.locator('input[autocomplete="current-password"]').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByLabel('SMTP server (host:port)').waitFor({ timeout: 20000 });
    check('dashboard signed in through the HTTP proxy', true, true);
    original = (await call('GET', '/v1/instance/settings')).json;

    const before = await handshake('localhost');
    check('the listener serves a leaf from the managed CA', before.issuer, 'Cendoryx Agent Server CA');
    check('the new name is not on the leaf yet', before.san.includes(extraName), false);

    // --- Network tab ------------------------------------------------------------------------
    await card().getByRole('radio', { name: 'Network' }).click();
    await page.getByLabel('Device address (host or host:port)').fill(`${deviceHost}:${stream.port}`);
    await page.getByLabel('More names for the device certificate').fill(extraName);
    await page.getByLabel('Trusted proxies (IP or CIDR)').fill('127.0.0.1, ::1');
    await card().getByRole('button', { name: 'Save', exact: true }).click();
    await page.getByText('Saved. Every server process', { exact: false }).waitFor({ timeout: 15000 });

    const net = await call('GET', '/v1/instance/network');
    check('network status for the instance admin', net.status, 200);
    check('managed PKI', net.json.managed_pki, true);
    check('agent URL for new QR codes', net.json.agent_public_url, `https://${deviceHost}:${stream.port}`);
    check('the leaf now carries the new name', net.json.leaf_hosts.includes(extraName), true);
    await page.getByTestId('leaf-hosts').filter({ hasText: extraName }).waitFor({ timeout: 10000 });
    check('the page shows the pin', (await page.getByTestId('spki-pin').innerText()).trim(), net.json.server_spki_pins[0]);
    check('the guide names the stream port', (await page.getByTestId('proxy-guide').innerText()).includes(`listening port ${stream.port}`), true);

    // --- the running listener serves the new leaf (no restart) -----------------------------
    const after = await handshake(extraName);
    check('the new leaf is served without a restart', after.san.includes(`DNS:${extraName}`), true);
    check('the served CA matches the pin', after.pin, net.json.server_spki_pins[0]);

    // --- a new token carries the address and the pin ---------------------------------------
    const groups = await call('GET', '/v1/groups?page_size=100');
    const group = (groups.json.groups || [])[0];
    const tok = await call('POST', '/v1/enrollment-tokens', { group_id: group.id, ttl_seconds: 600, max_uses: 1 });
    check('a token was issued', tok.status, 201);
    check('the token names the device address', tok.json.server_address, `https://${deviceHost}:${stream.port}`);
    check('the token carries the pin', (tok.json.server_spki_pins || []).join(','), net.json.server_spki_pins[0]);
    if (tok.json && tok.json.id) await call('POST', `/v1/enrollment-tokens/${tok.json.id}/revoke`);

    // --- bad values are refused -----------------------------------------------------------
    const bad = await call('PUT', '/v1/instance/settings', { trusted_proxies: '10.0.0.1, not-an-ip' });
    check('a bad proxy list is refused', bad.status, 400);
  } catch (e) {
    console.error('aborted: ' + (e && e.message ? e.message : e));
    if (process.env.CENDORYX_E2E_SHOT) await page.screenshot({ path: process.env.CENDORYX_E2E_SHOT, fullPage: true }).catch(() => {});
    failures++;
  } finally {
    if (original) {
      const restore = await call('PUT', '/v1/instance/settings', {
        agent_host: original.agent_host, agent_extra_hosts: original.agent_extra_hosts, trusted_proxies: original.trusted_proxies,
      }).catch(() => ({ status: 0 }));
      check('original values restored', restore.status, 200);
    }
    check('no page errors', pageErrors.length, 0);
    await browser.close();
    console.log(`failures: ${failures}`);
    process.exit(failures ? 1 : 0);
  }
})();
