#!/usr/bin/env node
// End-to-end verification of the #/partner standalone route and tenant login gate:
//
//   pnpm build && node dev/e2e-partner-gate.cjs
//
// Serves web/dist alongside a tiny local stub API and verifies in headless Chrome:
// 1. Unauthenticated #/partner renders PartnerPage (EN & ID) with no raw i18n keys,
//    no tenant login gate, no Shell/sidebar, and 0 tenant API calls; bearer key auth works.
// 2. Every protected admin/tenant route (plus prefix/traversal bypass attempts) remains
//    strictly behind the tenant login gate on both direct load and hashchange from #/partner.
// 3. Authenticated admins on #/partner keep the Shell, are NOT logged out on a 401 partner key,
//    and signing out after navigating away from #/partner lands on the tenant login gate.
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright-core');

const DIST = path.resolve(__dirname, '../dist');
const MIME = {
  '.html': 'text/html',
  '.js': 'text/javascript',
  '.css': 'text/css',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.woff2': 'font/woff2',
  '.json': 'application/json',
};

const PROTECTED_ROUTES = [
  '#/',
  '#/overview',
  '#/devices',
  '#/devices/dev-001',
  '#/custody',
  '#/kiosk',
  '#/agent',
  '#/enrollment',
  '#/policies',
  '#/operators',
  '#/apps',
  '#/releases',
  '#/web-filter',
  '#/alerts',
  '#/settings',
  '#/health',
  '#/organization',
  '#/reports',
  '#/audit',
  '#/design',
  // Prefix / subpath / traversal attempts that must never bypass the gate
  '#/partner-admin',
  '#/partners',
  '#/partner/extra',
  '#/partner/../devices',
  '#/devices?next=/partner',
];

let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

function startStatic(dir) {
  return new Promise((resolve) => {
    const srv = http.createServer((req, res) => {
      const pathname = new URL(req.url, 'http://x').pathname;
      const rel = pathname.replace(/^\/+/, '');
      const file = path.join(dir, rel || 'index.html');
      if (!file.startsWith(dir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
        res.writeHead(404).end('not found');
        return;
      }
      res.writeHead(200, { 'content-type': MIME[path.extname(file)] || 'application/octet-stream' });
      fs.createReadStream(file).pipe(res);
    });
    srv.listen(0, '127.0.0.1', () => resolve({ srv, url: `http://127.0.0.1:${srv.address().port}` }));
  });
}

function startStubApi() {
  const state = { signedIn: false, tenantHits: [] };
  return new Promise((resolve) => {
    const srv = http.createServer((req, res) => {
      const origin = req.headers.origin || '*';
      res.setHeader('Access-Control-Allow-Origin', origin);
      res.setHeader('Access-Control-Allow-Credentials', 'true');
      res.setHeader('Access-Control-Allow-Headers', 'Authorization, Content-Type, Accept');
      res.setHeader('Access-Control-Allow-Methods', 'GET, POST, OPTIONS');
      if (req.method === 'OPTIONS') { res.writeHead(204).end(); return; }

      const pathname = new URL(req.url, 'http://x').pathname;
      const json = (code, body) => {
        res.writeHead(code, { 'content-type': 'application/json' });
        res.end(JSON.stringify(body));
      };

      if (pathname === '/v1/auth/me') {
        if (state.signedIn) {
          return json(200, {
            admin: {
              id: 'a1',
              tenant_id: 't1-00000000',
              email: 'owner@example.com',
              display_name: 'QA Owner',
              role: 'owner',
              instance_admin: true,
            },
          });
        }
        return json(401, { status: 'unauthorized', reason: 'not signed in' });
      }
      if (pathname === '/v1/auth/logout') {
        state.signedIn = false;
        return json(200, { status: 'ok' });
      }
      if (pathname === '/v1/partner/tenants') {
        if (req.headers.authorization === 'Bearer valid-partner-key') {
          return json(200, {
            partner: { id: 'p1', name: 'Acme Partner' },
            tenants: [{ id: '11111111-2222-3333-4444-555555555555', name: 'Tenant Alpha' }],
          });
        }
        return json(401, { status: 'unauthorized', reason: 'invalid or expired partner key' });
      }

      // Any other /v1/* endpoint is a protected tenant endpoint
      state.tenantHits.push(pathname);
      if (!state.signedIn) return json(401, { status: 'unauthorized', reason: 'not signed in' });
      if (pathname === '/v1/tenant') return json(200, { id: 't1-00000000', name: 'QA Tenant' });
      if (pathname === '/v1/sites') return json(200, { sites: [] });
      if (pathname === '/v1/groups') return json(200, { groups: [] });
      if (pathname === '/v1/devices') return json(200, { devices: [], next_cursor: '' });
      if (pathname === '/v1/alerts') return json(200, { alerts: [] });
      return json(200, {});
    });
    srv.listen(0, '127.0.0.1', () => resolve({ srv, url: `http://127.0.0.1:${srv.address().port}`, state }));
  });
}

(async () => {
  const web = await startStatic(DIST);
  const api = await startStubApi();
  const baseUrl = `${web.url}/?api=${encodeURIComponent(api.url)}`;
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const pageErrors = [];

  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    // 1. Fresh load defaults to Indonesian; then switch to EN for English assertions
    await page.goto(`${baseUrl}#/partner`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('h1');
    check('fresh load #/partner defaults to Indonesian', (await page.locator('h1').textContent()).trim(), 'Organisasi partner');
    await page.evaluate(() => localStorage.setItem('cendoryx.lang', 'en'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('h1');
    check('unauth #/partner h1 (en)', (await page.locator('h1').textContent()).trim(), 'Partner tenants');
    check('unauth #/partner has no sidebar', await page.locator('aside').count(), 0);
    const bodyEn = await page.locator('body').innerText();
    check('unauth #/partner has no raw partner.* keys (en)', /\bpartner\.[a-zA-Z]+/.test(bodyEn), false);
    check('unauth #/partner has no tenant API calls', api.state.tenantHits.length, 0);

    // Invalid partner key shows error and stays on PartnerPage (no login redirect)
    await page.getByLabel('Access key').fill('wrong-key');
    await page.getByRole('button', { name: 'List tenants' }).click();
    await page.waitForSelector('[role="alert"]');
    check('unauth bad partner key message', (await page.locator('[role="alert"]').textContent()).trim(), 'The access key was not accepted.');
    check('unauth bad partner key stays on PartnerPage', (await page.locator('h1').textContent()).trim(), 'Partner tenants');

    // Valid partner key lists tenants
    await page.getByLabel('Access key').fill('valid-partner-key');
    await page.getByRole('button', { name: 'List tenants' }).click();
    await page.getByText('Tenant Alpha').waitFor({ timeout: 5000 });
    check('unauth valid partner key shows partner name', await page.getByText('Acme Partner').count(), 1);
    check('unauth valid partner key shows tenant', await page.getByText('Tenant Alpha').count(), 1);

    // Trailing slash & query on #/partner also work (fresh load via about:blank)
    await page.goto('about:blank');
    await page.goto(`${baseUrl}#/partner/?from=test`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('h1');
    check('unauth #/partner/?from=test h1', (await page.locator('h1').textContent()).trim(), 'Partner tenants');

    // Indonesian locale on #/partner renders with zero raw keys
    await page.evaluate(() => localStorage.setItem('cendoryx.lang', 'id'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('h1');
    check('unauth #/partner h1 (id)', (await page.locator('h1').textContent()).trim(), 'Organisasi partner');
    const bodyId = await page.locator('body').innerText();
    check('unauth #/partner has no raw partner.* keys (id)', /\bpartner\.[a-zA-Z]+/.test(bodyId), false);
    await page.evaluate(() => localStorage.setItem('cendoryx.lang', 'en'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('h1');

    // 2. Hashchange from #/partner to EVERY protected route must hit tenant login gate
    for (const route of PROTECTED_ROUTES) {
      await page.evaluate((h) => { window.location.hash = h; }, route);
      await page.waitForFunction(() => document.querySelector('h1')?.textContent?.trim() === 'Sign in to Cendoryx', null, { timeout: 3000 });
      const sidebarCount = await page.locator('aside').count();
      check(`hashchange -> ${route} gated (no sidebar)`, sidebarCount, 0);
    }

    // Direct load of representative protected routes & bypass patterns must also stay gated
    for (const route of ['#/overview', '#/devices', '#/settings', '#/organization', '#/health', '#/partner-admin', '#/partner/extra']) {
      await page.goto('about:blank');
      await page.goto(`${baseUrl}${route}`, { waitUntil: 'domcontentloaded' });
      await page.waitForFunction(() => document.querySelector('h1')?.textContent?.trim() === 'Sign in to Cendoryx', null, { timeout: 3000 });
      check(`direct load ${route} gated (no sidebar)`, await page.locator('aside').count(), 0);
    }

    // Hashchange from gated #/overview -> #/partner opens PartnerPage
    await page.evaluate(() => { window.location.hash = '#/partner'; });
    await page.waitForFunction(() => document.querySelector('h1')?.textContent?.trim() === 'Partner tenants', null, { timeout: 3000 });
    check('hashchange #/overview -> #/partner opens PartnerPage', (await page.locator('h1').textContent()).trim(), 'Partner tenants');
    check('zero protected tenant API calls while anonymous', api.state.tenantHits.length, 0);

    // 3. Authenticated admin on #/partner keeps Shell and survives a 401 partner key
    api.state.signedIn = true;
    await page.goto('about:blank');
    await page.goto(`${baseUrl}#/partner`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('aside');
    check('auth #/partner keeps Shell sidebar', await page.locator('aside').count(), 1);
    check('auth #/partner h1', (await page.locator('h1').textContent()).trim(), 'Partner tenants');
    await page.getByLabel('Access key').fill('bad-key-while-signed-in');
    await page.getByRole('button', { name: 'List tenants' }).click();
    await page.waitForSelector('[role="alert"]');
    check('auth bad partner key does NOT expire admin session', await page.locator('aside').count(), 1);
    check('auth bad partner key shows partner.badKey', (await page.locator('[role="alert"]').textContent()).trim(), 'The access key was not accepted.');

    // Navigate from #/partner to #/overview via sidebar (pushState), then sign out -> LoginPage (not PartnerPage!)
    await page.locator('aside').getByRole('link', { name: 'Overview' }).click();
    await page.waitForFunction(() => window.location.hash === '#/overview', null, { timeout: 3000 });
    await page.getByRole('button', { name: 'Sign out' }).click();
    await page.waitForFunction(() => document.querySelector('h1')?.textContent?.trim() === 'Sign in to Cendoryx', null, { timeout: 3000 });
    check('sign out after leaving #/partner lands on login gate', await page.locator('aside').count(), 0);

    check('no page errors', pageErrors.length, 0);
    if (pageErrors.length) console.error('pageErrors:', pageErrors);
  } finally {
    await browser.close();
    web.srv.close();
    api.srv.close();
  }

  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
