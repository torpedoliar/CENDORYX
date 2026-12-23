#!/usr/bin/env node
// Self-contained Playwright harness for revisi pilot Task 2: Kiosk/policy links point at the
// Group hub in API mode, and the legacy routes (/kiosk, /policies) keep working with a
// "moved to Groups" banner that is never shown to a demo visitor.
//
// Usage (from web/, after `pnpm build`):  node dev/e2e-kiosk-group-links.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright-core');

const distDir = path.resolve(__dirname, '..', 'dist');
const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.json': 'application/json',
};

function startStaticServer(dir) {
  return new Promise((resolve, reject) => {
    const srv = http.createServer((req, res) => {
      let pathname = '/';
      try {
        pathname = decodeURIComponent(new URL(req.url, 'http://127.0.0.1').pathname);
      } catch {
        res.writeHead(404).end('bad request');
        return;
      }
      const rel = pathname.replace(/^\/+/, '');
      const file = path.join(dir, rel || 'index.html');
      if (!file.startsWith(dir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
        res.writeHead(404).end('not found');
        return;
      }
      res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] || 'application/octet-stream' });
      fs.createReadStream(file).pipe(res);
    });
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address();
      resolve({ server: srv, url: `http://127.0.0.1:${addr.port}` });
    });
  });
}

(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  const { server, url: dashboard } = await startStaticServer(distDir);
  const browser = await chromium.launch({ channel: 'chrome', headless: true });

  const siteId = '00000000-0000-0000-0000-000000000021';
  const groupA = '00000000-0000-0000-0000-000000000031';
  const devId = '00000000-0000-0000-0000-000000000701';
  // A second device in the same group: the handoff must not silently fall back to the first.
  const devId2 = '00000000-0000-0000-0000-000000000702';
  const polId = '00000000-0000-0000-0000-000000000041';

  const scenario = {
    role: 'owner',
    policiesFail: false,
    groups: [{ id: groupA, site_id: siteId, name: 'Scanner Gudang', device_mode: 'dedicated' }],
    policies: [{ id: polId, group_id: groupA, name: 'Kebijakan Gudang', revision: 1, published_version: 1, has_draft: false, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-02T00:00:00Z' }],
  };

  const policyDetail = () => ({
    ...scenario.policies[0],
    versions: [{ id: 'v1', version_number: 1, state: 'published', rules: {}, published_at: '2026-12-02T00:00:00Z', created_at: '2026-12-01T00:00:00Z' }],
  });
  const deviceDTO = (id, name, serial) => ({
    id, tenant_id: '00000000-0000-0000-0000-000000000011', site_id: siteId, group_id: groupA,
    name, serial_number: serial, platform: 'android', connection_state: 'online', compliance_state: 'compliant',
    attention_reasons: [], holder_present: false,
  });

  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
    const page = await context.newPage();
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    await page.route('**/v1/**', async (route) => {
      const req = route.request();
      const u = new URL(req.url());
      const p = u.pathname;
      const m = req.method();
      if (p === '/v1/auth/me' && m === 'GET') {
        return route.fulfill({
          json: {
            admin: {
              id: '00000000-0000-0000-0000-0000000000a1', tenant_id: '00000000-0000-0000-0000-000000000011',
              role: scenario.role, email: 'admin@pelanggan.example', display_name: 'Budi Santoso', instance_admin: true,
            },
            expires_at: '2026-12-20T00:00:00Z',
          },
        });
      }
      if (p === '/v1/license' && m === 'GET') return route.fulfill({ json: { configured: true, state: 'valid', writes_blocked: false, devices_used: 1, seats: 5, edition: 'professional', term: 'annual' } });
      if (p === '/v1/tenant' && m === 'GET') return route.fulfill({ json: { id: '00000000-0000-0000-0000-000000000011', name: 'PT Pelanggan Nyata' } });
      if (p === '/v1/sites' && m === 'GET') return route.fulfill({ json: { sites: [{ id: siteId, name: 'Pabrik Bekasi', time_zone: 'Asia/Jakarta' }], next_page_token: '' } });
      if (p === '/v1/groups' && m === 'GET') return route.fulfill({ json: { groups: scenario.groups, next_page_token: '' } });
      if (p === '/v1/policies' && m === 'GET') {
        if (scenario.policiesFail) return route.fulfill({ status: 500, json: { status: 'error' } });
        return route.fulfill({ json: { policies: scenario.policies, next_page_token: '' } });
      }
      if (p.startsWith('/v1/policies/') && m === 'GET') return route.fulfill({ json: policyDetail() });
      if (p === '/v1/overview' && m === 'GET') {
        return route.fulfill({ json: { devices_total: 1, devices_online: 1, devices_offline: 0, alerts_open: 0, alerts_acknowledged: 0, shifts_active: 0, app_releases: 0 } });
      }
      if (p === '/v1/devices' && m === 'GET') {
        return route.fulfill({
          json: {
            devices: [deviceDTO(devId, 'TC52-01', 'SN-01'), deviceDTO(devId2, 'TC52-02', 'SN-02')],
            next_page_token: '',
          },
        });
      }
      if (p === `/v1/devices/${devId}` && m === 'GET') return route.fulfill({ json: deviceDTO(devId, 'TC52-01', 'SN-01') });
      if (p === `/v1/devices/${devId2}` && m === 'GET') return route.fulfill({ json: deviceDTO(devId2, 'TC52-02', 'SN-02') });
      if ((p === `/v1/devices/${devId}/apps` || p === `/v1/devices/${devId2}/apps`) && m === 'GET') {
        return route.fulfill({ json: { packages: [], apps: [{ package: 'com.example.scanner', version_name: '1.0', system: false }], count: 1 } });
      }
      if (p === `/v1/groups/${groupA}/policies` && m === 'GET') return route.fulfill({ json: { policies: scenario.policies, next_page_token: '' } });
      if (p === '/v1/kiosk-profiles' && m === 'GET') {
        return route.fulfill({
          json: {
            profiles: [{
              group_id: groupA, group_name: 'Scanner Gudang', device_count: 1, policy_id: polId,
              published_version: 1, revision: 1, has_draft: false, kiosk: {}, restrictions: {}, updated_at: '2026-12-02T00:00:00Z',
            }],
          },
        });
      }
      if (p === '/v1/alerts' && m === 'GET') return route.fulfill({ json: { alerts: [], next_page_token: '' } });
      return route.fulfill({ json: {} });
    });

    const apiBase = encodeURIComponent(dashboard);
    const open = async (hash) => {
      await page.goto(`${dashboard}/?api=${apiBase}#${hash}`, { waitUntil: 'domcontentloaded' });
      await page.reload({ waitUntil: 'domcontentloaded' });
    };
    const check = (label, actual, expected) => {
      assert.equal(actual, expected, label);
      console.log(`ok   ${label}`);
    };
    const hint = (label) => console.log(`ok   ${label}`);

    // ── 1. Legacy /kiosk keeps working and tells a live admin where it moved ──────────────
    await open('/kiosk');
    await page.getByTestId('legacy-route-banner').waitFor({ timeout: 20000 });
    const kioskBanner = await page.getByTestId('legacy-route-banner').innerText();
    assert.ok(/moved|Groups|Grup/i.test(kioskBanner), `the kiosk banner must say the screen moved to Groups, got "${kioskBanner}"`);
    check('the legacy kiosk banner links to the group Kiosk tab', await page.getByTestId('legacy-route-open').getAttribute('href').then((h) => Boolean(h && h.includes(groupA) && h.includes('tab=kiosk'))), true);
    check('the legacy kiosk screen still renders its editor', await page.getByTestId('kiosk-live-root').count(), 1);
    console.log('ok   /kiosk banner + group link + working editor');

    // ── 2. Legacy /policies keeps working and tells a live admin where it moved ───────────
    await open('/policies');
    await page.getByTestId('legacy-route-banner').waitFor({ timeout: 10000 });
    const polBanner = await page.getByTestId('legacy-route-banner').innerText();
    assert.ok(/moved|Groups|Grup/i.test(polBanner), `the policies banner must say the screen moved to Groups, got "${polBanner}"`);
    check('the legacy policies banner links to the group policy tab', await page.getByTestId('legacy-route-open').getAttribute('href').then((h) => Boolean(h && h.includes(groupA) && h.includes('tab='))), true);
    check('the legacy policies screen still renders its editor', await page.getByTestId('policies-live-root').count(), 1);
    console.log('ok   /policies banner + group link + working editor');

    // ── 3. The group hub destination really serves the Kiosk tab ─────────────────────────
    await page.getByTestId('legacy-route-open').click();
    await page.waitForTimeout(800);
    const hubUrl = page.url();
    assert.ok(hubUrl.includes(`/groups/${groupA}`) && hubUrl.includes('tab='), `the banner link must land on the group hub, got ${hubUrl}`);
    check('the group hub renders for the destination', await page.getByTestId('group-hub-root').count(), 1);
    console.log('ok   banner link lands on the group hub');

    // ── 4. Installed-apps "manage" goes to the group tab that can perform that action ─────
    await open(`/devices/${devId}`);
    await page.getByTestId('installed-apps').waitFor({ timeout: 10000 });
    await page.getByTestId('installed-apps').locator('summary').first().click();
    await page.getByTestId('installed-apps').getByText('com.example.scanner').waitFor({ timeout: 10000 });
    // A never-published policy allows both kiosk and block actions for this app.
    const manageLinks = page.getByTestId('installed-apps').locator('a[data-testid^="manage-app-"]');
    const hrefs = await manageLinks.evaluateAll((as) => as.map((a) => [a.dataset.testid, a.getAttribute('href')]));
    assert.ok(hrefs.length >= 2, `expected manage actions, got ${JSON.stringify(hrefs)}`);
    for (const [testid, href] of hrefs) {
      assert.ok(href.includes(`/groups/${groupA}`), `${testid} must open the group hub, got ${href}`);
      assert.equal(href.includes('#/policies'), false, `${testid} must not open the legacy policy route`);
      const wantTab = testid === 'manage-app-add-kiosk' || testid === 'manage-app-remove-kiosk' ? 'tab=kiosk' : 'tab=apps';
      assert.ok(href.includes(wantTab), `${testid} must open ${wantTab}, got ${href}`);
    }
    console.log('ok   every installed-apps manage action opens the right group tab');

    // The block handoff only selects and shows context: navigating must not mutate the draft.
    const manageDetails = page.getByTestId('installed-apps').getByText('Manage in group policy');
    await manageDetails.click();
    await page.getByTestId('manage-app-block').click();
    await page.waitForTimeout(800);
    check('the block destination renders the group hub', await page.getByTestId('group-hub-root').count(), 1);
    const afterBlockUrl = page.url();
    assert.ok(afterBlockUrl.includes('tab=apps'), `the block action must land on the Apps tab, got ${afterBlockUrl}`);
    assert.ok(afterBlockUrl.includes(`deviceId=${devId}`), `the app tab must receive the origin device, got ${afterBlockUrl}`);
    assert.ok(afterBlockUrl.includes('packageId=com.example.scanner'), `the app tab must receive the package, got ${afterBlockUrl}`);
    assert.ok(afterBlockUrl.includes('appAction=block'), `the app tab must receive the action, got ${afterBlockUrl}`);
    await page.getByTestId('group-apps-blocklist').waitFor({ timeout: 10000 });
    // Two devices exist in the group; the panel must follow the handoff, not the first one.
    check('the inspected device is the handoff device, not the first device', await page.getByTestId('group-apps-device-select').inputValue(), devId);
    check("the package is highlighted in the device's app list", await page.getByTestId('group-apps-highlight').innerText().then((text) => text.includes('com.example.scanner')), true);
    check('navigating shows the handoff context', await page.getByTestId('group-apps-handoff').innerText().then((text) => /block/i.test(text) && text.includes('com.example.scanner')), true);
    check('navigating does not dirty the draft', await page.getByText('Unsaved changes').count(), 0);
    check('navigating does not add the package to the blocklist', await page.getByTestId('group-apps-blocklist').innerText().then((text) => !text.includes('com.example.scanner') || text.includes('0')), true);
    // Reloading the same URL must stay clean too.
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByTestId('group-apps-blocklist').waitFor({ timeout: 10000 });
    check('a reload does not dirty the draft', await page.getByText('Unsaved changes').count(), 0);
    // Only the explicit click mutates the draft.
    check('the handoff action starts as a block', (await page.getByTestId('group-apps-handoff-action').innerText()).trim(), 'Block');
    await page.getByTestId('group-apps-handoff-action').click();
    await page.getByText('Unsaved changes').waitFor({ timeout: 5000 });
    hint('an explicit block click marks the draft dirty');
    check('the explicit click adds the package to the blocklist', (await page.getByTestId('group-apps-blocklist').innerText()).includes('1'), true);
    check('the handoff action flips to unblock after the click', (await page.getByTestId('group-apps-handoff-action').innerText()).trim(), 'Unblock');
    console.log('ok   the block handoff selects context without mutating; only a click does');

    // A handoff for a device that is NOT in the group shows context but no action.
    await open(`/groups/${groupA}?tab=apps&deviceId=00000000-0000-0000-0000-00000000ffff&packageId=com.example.scanner&appAction=block`);
    await page.getByTestId('group-apps-handoff').waitFor({ timeout: 10000 });
    check('an unverifiable origin device shows the context', await page.getByTestId('group-apps-handoff').count(), 1);
    check('an unverifiable origin device offers no action', await page.getByTestId('group-apps-handoff-action').count(), 0);
    console.log('ok   a non-member origin shows context without an action');

    // The kiosk action carries the same context into the Kiosk tab.
    await open(`/devices/${devId}`);
    await page.getByTestId('installed-apps').waitFor({ timeout: 10000 });
    await page.getByTestId('installed-apps').locator('summary').first().click();
    await page.getByTestId('installed-apps').getByText('Manage in group policy').click();
    await page.getByTestId('manage-app-add-kiosk').click();
    await page.waitForTimeout(800);
    const kioskHandoffUrl = page.url();
    assert.ok(kioskHandoffUrl.includes('tab=kiosk'), `the kiosk action must land on the Kiosk tab, got ${kioskHandoffUrl}`);
    await page.getByTestId('kiosk-handoff').waitFor({ timeout: 10000 });
    check('the kiosk tab shows the handoff package', await page.getByTestId('kiosk-handoff').innerText().then((text) => text.includes('com.example.scanner') && text.includes('TC52-01')), true);
    console.log('ok   the kiosk action lands on the group Kiosk tab carrying the device and package');

    // ── 4b. The migration banner survives an empty or failed policy list ──────────────────
    scenario.policies = [];
    await open('/policies');
    await page.getByTestId('legacy-route-banner').waitFor({ timeout: 10000 });
    check('the banner shows with an empty policy list', await page.getByTestId('legacy-route-banner').count(), 1);
    check('the banner with no policy offers no invented group link', await page.getByTestId('legacy-route-open').count(), 0);
    check('the banner is announced as a note', await page.getByTestId('legacy-route-banner').getAttribute('role'), 'note');

    scenario.policiesFail = true;
    await open('/policies');
    await page.getByTestId('legacy-route-banner').waitFor({ timeout: 10000 });
    check('the banner shows when the policy list fails to load', await page.getByTestId('legacy-route-banner').count(), 1);
    scenario.policiesFail = false;
    scenario.policies = [{ id: polId, group_id: groupA, name: 'Kebijakan Gudang', revision: 1, published_version: 1, has_draft: false, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-02T00:00:00Z' }];
    console.log('ok   migration banner survives empty and failed policy lists');

    // ── 5. The web-filter empty-state CTA points at Groups ───────────────────────────────
    await open('/web-filter');
    const wfCta = page.getByTestId('empty-webFilter').getByRole('link');
    await wfCta.waitFor({ timeout: 10000 });
    const wfHref = await wfCta.getAttribute('href');
    assert.ok(wfHref && wfHref.includes('#/groups'), `the web-filter CTA must open #/groups, got ${wfHref}`);
    console.log('ok   web-filter empty CTA opens #/groups');

    // ── 6. Demo mode never shows the "moved" banner ──────────────────────────────────────
    await page.goto(`${dashboard}/#/kiosk`, { waitUntil: 'domcontentloaded' });
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(1200);
    check('the demo kiosk screen shows no migration banner', await page.getByTestId('legacy-route-banner').count(), 0);
    await page.goto(`${dashboard}/#/policies`, { waitUntil: 'domcontentloaded' });
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(1200);
    check('the demo policies screen shows no migration banner', await page.getByTestId('legacy-route-banner').count(), 0);
    console.log('ok   demo mode shows no migration banner');

    check('no unhandled page errors', pageErrors.length, 0);
    console.log('\nall kiosk/group link checks passed');
  } finally {
    await browser.close();
    server.close();
  }
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
