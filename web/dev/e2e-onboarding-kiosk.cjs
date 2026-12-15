#!/usr/bin/env node
// Self-contained Playwright harness for the pilot onboarding checklist (revisi pilot Task 1).
// It proves the Overview checklist reads the AUTHORITATIVE server signals instead of guessing:
//   1.  owner + unlicensed (Phase 1, non-strict) + one group -> non-blocking warning badge,
//       step 2 links straight to that group's Kiosk tab.
//   2.  owner + expired license (writes_blocked) -> read-only, no write CTAs on the policy or
//       enrollment steps, Settings CTA only for instance admins.
//   3.  viewer -> no write CTAs at all; read-only device check stays available.
//   4.  strict unlicensed (strict_unlicensed) -> "license required": enrollment CTA hidden,
//       kiosk/policy CTA kept (kiosk is not gated by the license), step 1 not done.
//   5.  license endpoint unreadable -> "unknown": no CTA is hidden on license grounds,
//       because the dashboard must not assume a permission the server never reported.
//
// Usage (from web/, after `pnpm build`):  node dev/e2e-onboarding-kiosk.cjs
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
  const polId = '00000000-0000-0000-0000-000000000041';

  // One mutable scenario the /v1 mocks read from.
  const scenario = {
    role: 'owner',
    instanceAdmin: true,
    licenseStatus: 200,
    license: { configured: true, state: 'unlicensed', strict_unlicensed: false, writes_blocked: false, devices_used: 0 },
    groups: [{ id: groupA, site_id: siteId, name: 'Scanner Gudang', device_mode: 'dedicated' }],
    sites: [{ id: siteId, name: 'Pabrik Bekasi', time_zone: 'Asia/Jakarta' }],
    policies: [],
  };

  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
    const page = await context.newPage();
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    await page.route('**/v1/**', async (route) => {
      const req = route.request();
      const p = new URL(req.url()).pathname;
      const m = req.method();

      if (p === '/v1/auth/me' && m === 'GET') {
        return route.fulfill({
          json: {
            admin: {
              id: '00000000-0000-0000-0000-0000000000a1', tenant_id: '00000000-0000-0000-0000-000000000011',
              role: scenario.role, email: 'admin@pelanggan.example', display_name: 'Budi Santoso',
              instance_admin: scenario.instanceAdmin,
            },
            expires_at: '2026-12-20T00:00:00Z',
          },
        });
      }
      if (p === '/v1/license' && m === 'GET') {
        if (scenario.licenseStatus !== 200) return route.fulfill({ status: scenario.licenseStatus, json: { status: 'error' } });
        return route.fulfill({ json: scenario.license });
      }
      if (p === '/v1/tenant' && m === 'GET') return route.fulfill({ json: { id: '00000000-0000-0000-0000-000000000011', name: 'PT Pelanggan Nyata' } });
      if (p === '/v1/sites' && m === 'GET') return route.fulfill({ json: { sites: scenario.sites, next_page_token: '' } });
      if (p === '/v1/groups' && m === 'GET') return route.fulfill({ json: { groups: scenario.groups, next_page_token: '' } });
      if (p === '/v1/policies' && m === 'GET') return route.fulfill({ json: { policies: scenario.policies, next_page_token: '' } });
      if (p === '/v1/overview' && m === 'GET') {
        return route.fulfill({
          json: {
            devices_total: 0, devices_online: 0, devices_offline: 0,
            alerts_open: 0, alerts_acknowledged: 0, shifts_active: 0, app_releases: 0,
          },
        });
      }
      if (p === '/v1/devices' && m === 'GET') return route.fulfill({ json: { devices: [], next_page_token: '' } });
      if (p === '/v1/alerts' && m === 'GET') return route.fulfill({ json: { alerts: [], next_page_token: '' } });
      // The enrollment destination page: a token list the read-only visitor may still read.
      if (p === '/v1/enrollment-tokens' && m === 'GET') {
        return route.fulfill({
          json: {
            tokens: [{
              id: '00000000-0000-0000-0000-0000000000e1', group_id: groupA, status: 'active',
              uses_count: 0, max_uses: 1, created_at: '2026-12-10T00:00:00Z', expires_at: '2026-12-20T00:00:00Z',
            }],
            next_page_token: '',
          },
        });
      }
      if (p === '/v1/enrollment/config' && m === 'GET') {
        return route.fulfill({ json: { ready_for_adb_script: true, ready_for_blank_qr: true, agent_public_url: 'https://10.0.0.5:8443', agent_apk_url: '', agent_apk_version: '', agent_apk_sha256: '', has_spki_pins: true, issues: [] } });
      }
      if (p === '/v1/enrollment-tokens' && m === 'POST') return route.fulfill({ status: 403, json: { status: 'forbidden', reason: 'role cannot manage enrollment tokens' } });
      if (p === '/v1/enrollment-scripts' && m === 'POST') return route.fulfill({ status: 403, json: { status: 'forbidden', reason: 'role cannot manage enrollment tokens' } });
      return route.fulfill({ json: {} });
    });

    const apiBase = encodeURIComponent(dashboard);
    const check = (label, actual, expected) => {
      assert.equal(actual, expected, label);
      console.log(`ok   ${label}`);
    };
    const count = (testid) => page.getByTestId(testid).count();
    // The overview is a hash route: goto() to the same URL is a no-op, so a scenario
    // switch must reload the page to refetch the server signals.
    const reload = async () => {
      await page.goto(`${dashboard}/?api=${apiBase}#/overview`, { waitUntil: 'domcontentloaded' });
      await page.reload({ waitUntil: 'domcontentloaded' });
    };

    // ── 1. owner, unlicensed non-strict, one group: warning is non-blocking; Kiosk deep link ──
    await page.goto(`${dashboard}/?api=${apiBase}#/overview`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('live-onboarding-checklist').waitFor({ timeout: 20000 });
    await page.getByTestId('onboarding-license-warning').waitFor({ timeout: 10000 });
    check('step 1 (license) is checked with a warning', await page.getByTestId('onboarding-step-1').getAttribute('data-done'), 'true');
    check('step 2 is the next step', await page.getByTestId('onboarding-step-2').getAttribute('data-active'), 'true');
    const kioskHref = await page.getByTestId('onboarding-step-2').locator('a').first().getAttribute('href');
    assert.ok(kioskHref && kioskHref.includes(`/groups/${groupA}`) && kioskHref.includes('tab=kiosk'), `step 2 must deep-link to the group Kiosk tab, got ${kioskHref}`);
    console.log('ok   step 2 deep-links to #/groups/<id>?tab=kiosk');
    check('owner sees the policy write CTA', await count('onboarding-step-2-action'), 1);
    check('owner sees the enrollment CTA', await count('onboarding-step-3-action'), 1);
    check('instance admin gets the Settings CTA on the warning', await count('onboarding-license-settings'), 1);

    // ── 2. owner, expired license: read-only, write CTAs hidden ────────────────────────────
    scenario.license = { configured: true, state: 'expired', writes_blocked: true, devices_used: 1 };
    await reload();
    check('read-only marks the license step not done', await page.getByTestId('onboarding-step-1').getAttribute('data-done'), 'false');
    check('expired license hides the policy CTA', await count('onboarding-step-2-action'), 0);
    check('expired license hides the enrollment CTA', await count('onboarding-step-3-action'), 0);
    check('read-only verification stays available', await count('onboarding-step-4-action'), 1);
    check('instance admin still gets the Settings CTA', await count('onboarding-license-settings'), 1);
    check('the group link is still a read-only navigation', await page.getByTestId('onboarding-step-2').locator('a').count() >= 1, true);

    scenario.instanceAdmin = false;
    await reload();
    await page.getByTestId('onboarding-license-readonly').waitFor({ timeout: 10000 });
    check('a non-instance-admin gets no Settings CTA', await count('onboarding-license-settings'), 0);

    // ── 3. viewer: no write CTAs, read-only check available ───────────────────────────────
    scenario.role = 'viewer';
    scenario.license = { configured: true, state: 'valid', writes_blocked: false, devices_used: 1, seats: 5, edition: 'professional', term: 'annual' };
    await reload();
    await page.getByTestId('live-onboarding-checklist').waitFor({ timeout: 10000 });
    check('viewer sees no policy write CTA', await count('onboarding-step-2-action'), 0);
    check('viewer sees no enrollment CTA', await count('onboarding-step-3-action'), 0);
    check('viewer keeps the read-only device check', await count('onboarding-step-4-action'), 1);
    check('viewer gets no Settings CTA', await count('onboarding-license-settings'), 0);

    // ── 4. strict unlicensed: enrollment needs a license; the read-only hub stays visible ──
    scenario.role = 'owner';
    scenario.instanceAdmin = true;
    scenario.license = { configured: true, state: 'unlicensed', strict_unlicensed: true, writes_blocked: false, devices_used: 0 };
    await reload();
    await page.getByTestId('onboarding-license-required').waitFor({ timeout: 10000 });
    check('strict unlicensed leaves the license step open', await page.getByTestId('onboarding-step-1').getAttribute('data-done'), 'false');
    check('strict unlicensed hides the enrollment CTA', await count('onboarding-step-3-action'), 0);
    check('strict unlicensed keeps the kiosk/policy CTA', await count('onboarding-step-2-action'), 1);
    // A write CTA is gone, not the navigation: the label follows the destination.
    check('strict unlicensed keeps a read-only navigation on enrollment', await page.getByTestId('onboarding-step-3').locator('a').count(), 1);
    check('enrollment navigation is labelled as a read-only review', (await page.getByTestId('onboarding-step-3').locator('a').first().innerText()).trim(), 'Review enrollment');

    // ── 5. status unavailable / unreadable: unknown everywhere, never "ready" or a warning ──
    scenario.license = { configured: true, state: 'unavailable', writes_blocked: false, devices_used: 0 };
    await reload();
    await page.getByTestId('onboarding-license-unknown').waitFor({ timeout: 10000 });
    check('unavailable license shows the unknown badge, not a warning', await count('onboarding-license-warning'), 0);
    check('unavailable license leaves the license step open', await page.getByTestId('onboarding-step-1').getAttribute('data-done'), 'false');
    check('unavailable license never shows the settings/activation CTA', await count('onboarding-license-settings'), 0);
    check('unavailable license does not guess the policy write permission', await count('onboarding-step-2-action'), 0);
    check('unavailable license does not guess the enrollment permission', await count('onboarding-step-3-action'), 0);
    check('unavailable license still links read-only to the group Kiosk', await page.getByTestId('onboarding-step-2').locator('a').count(), 1);
    const unknownText = await page.locator('body').innerText();
    assert.equal(unknownText.includes('Warning — does not block'), false, 'unknown must not render the activation warning');
    assert.equal(unknownText.includes('Activate a license'), false, 'unknown must not advise activation');

    scenario.licenseStatus = 500;
    await reload();
    await page.getByTestId('onboarding-license-unknown').waitFor({ timeout: 10000 });
    check('unreadable license shows the unknown badge', await count('onboarding-license-unknown'), 1);
    check('unreadable license leaves the license step open', await page.getByTestId('onboarding-step-1').getAttribute('data-done'), 'false');
    check('unreadable license never shows the settings/activation CTA', await count('onboarding-license-settings'), 0);
    check('unreadable license does not guess the enrollment permission', await count('onboarding-step-3-action'), 0);

    scenario.licenseStatus = 200;
    scenario.license = { configured: true, state: 'some_future_state', writes_blocked: false, devices_used: 0 };
    await reload();
    await page.getByTestId('onboarding-license-unknown').waitFor({ timeout: 10000 });
    check('an unrecognised license state is unknown, not ready', await page.getByTestId('onboarding-step-1').getAttribute('data-done'), 'false');
    check('an unrecognised license state never guesses a write permission', await count('onboarding-step-3-action'), 0);

    // ── 6. viewer, blocked enrollment: no write CTA, and the destination is read-only ───────
    scenario.licenseStatus = 200;
    scenario.role = 'viewer';
    scenario.license = { configured: true, state: 'unlicensed', strict_unlicensed: true, writes_blocked: false, devices_used: 0 };
    await reload();
    await page.getByTestId('live-onboarding-checklist').waitFor({ timeout: 10000 });
    check('viewer under strict unlicensed gets no enrollment CTA', await count('onboarding-step-3-action'), 0);
    check('viewer under strict unlicensed gets no policy write CTA', await count('onboarding-step-2-action'), 0);
    check('viewer under strict unlicensed still gets read-only navigation', await page.getByTestId('onboarding-step-3').locator('a').count(), 1);

    // The reviewed link must not land on an actionable enrollment page: render it and look.
    await page.getByTestId('onboarding-step-3').locator('a').first().click();
    await page.getByTestId('enrollment-readonly-notice').waitFor({ timeout: 10000 });
    check('the enrollment page tells a viewer it is read-only', (await page.getByTestId('enrollment-readonly-notice').innerText()).includes('Read-only'), true);
    check('a viewer sees no issue-token action', await count('enrollment-issue-card'), 0);
    check('a viewer sees no ADB script action', await count('adb-script-card'), 0);
    check('a viewer sees no revoke action', await count('enrollment-revoke'), 0);
    check('a viewer still sees the token list (read-only navigation)', await page.getByTestId('enrollment-tokens-card').count(), 1);
    // The Windows tab is the other write surface on that page.
    await page.getByRole('radio', { name: 'Windows' }).first().click();
    await page.waitForTimeout(300);
    check('a viewer sees no Windows issue action', await count('windows-issue-card'), 0);

    // ── 6b. owner with an expired license: same read-only enrollment page ─────────────────
    scenario.role = 'owner';
    scenario.license = { configured: true, state: 'expired', writes_blocked: true, devices_used: 1 };
    await page.goto(`${dashboard}/?api=${apiBase}#/enrollment`, { waitUntil: 'domcontentloaded' });
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByTestId('enrollment-readonly-notice').waitFor({ timeout: 10000 });
    check('an expired license blocks token issuing in the destination page', await count('enrollment-issue-card'), 0);
    check('an expired license blocks the ADB script in the destination page', await count('adb-script-card'), 0);
    check('an expired license blocks revoking in the destination page', await count('enrollment-revoke'), 0);
    check('the read-only page keeps the token list', await page.getByTestId('enrollment-tokens-card').count(), 1);

    // ── 6c. license unknown: no write permission is assumed in the destination page ───────
    scenario.licenseStatus = 500;
    await page.goto(`${dashboard}/?api=${apiBase}#/enrollment`, { waitUntil: 'domcontentloaded' });
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByTestId('enrollment-readonly-notice').waitFor({ timeout: 10000 });
    check('an unknown license hides the issue-token action', await count('enrollment-issue-card'), 0);
    check('an unknown license hides the ADB script action', await count('adb-script-card'), 0);
    check('an unknown license keeps the read-only token list', await page.getByTestId('enrollment-tokens-card').count(), 1);

    // ── 7. Group link target: none, one and many ──────────────────────────────────────────
    scenario.licenseStatus = 200;
    scenario.role = 'owner';
    scenario.instanceAdmin = true;
    scenario.license = { configured: true, state: 'valid', writes_blocked: false, devices_used: 1, seats: 5, edition: 'professional', term: 'annual' };

    scenario.groups = [];
    await reload();
    const noGroupHref = await page.getByTestId('onboarding-step-2').locator('a').first().getAttribute('href');
    assert.ok(noGroupHref && noGroupHref.includes('#/groups'), `with no group the link must go to #/groups, got ${noGroupHref}`);
    check('no group links to the Groups list, not Organization', noGroupHref.includes('/organization'), false);
    check('the Groups list CTA is labelled for the Groups list', (await page.getByTestId('onboarding-step-2').locator('a').first().innerText()).trim(), 'Open Groups');
    const noGroupHint = await page.getByTestId('onboarding-step-2').locator('p').first().innerText();
    assert.ok(noGroupHint.includes('Create the first group'), `the no-group hint must actually render, got "${noGroupHint}"`);
    console.log('ok   with no group the CTA opens #/groups and its hint is visible');

    scenario.groups = [
      { id: groupA, site_id: siteId, name: 'Scanner Gudang', device_mode: 'dedicated' },
      { id: '00000000-0000-0000-0000-000000000032', site_id: siteId, name: 'Gudang Bahan', device_mode: 'dedicated' },
    ];
    await reload();
    const manyHref = await page.getByTestId('onboarding-step-2').locator('a').first().getAttribute('href');
    assert.ok(manyHref && manyHref.includes('#/groups') && !manyHref.includes('groupId'), `with many groups the link must go to #/groups, got ${manyHref}`);
    const manyHint = await page.getByTestId('onboarding-step-2').locator('p').first().innerText();
    assert.ok(manyHint.includes('more than one group'), `the many-group hint must explain the choice, got "${manyHint}"`);
    console.log('ok   with several groups the CTA opens #/groups and its hint explains the choice');

    scenario.sites = [];
    scenario.groups = [];
    await reload();
    const noSiteHref = await page.getByTestId('onboarding-step-2').locator('a').first().getAttribute('href');
    assert.ok(noSiteHref && noSiteHref.includes('#/organization'), `with no site the link must go to #/organization, got ${noSiteHref}`);
    check('the Organization CTA says what it opens', (await page.getByTestId('onboarding-step-2').locator('a').first().innerText()).trim(), 'Open Organization');
    const noSiteHint = await page.getByTestId('onboarding-step-2').locator('p').first().innerText();
    assert.ok(noSiteHint.includes('Add a site first'), `the no-site hint must actually render, got "${noSiteHint}"`);
    console.log('ok   with no site the CTA opens #/organization and its hint is visible');

    check('no unhandled page errors', pageErrors.length, 0);
    console.log('\nall onboarding checklist checks passed');
  } finally {
    await browser.close();
    server.close();
  }
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
