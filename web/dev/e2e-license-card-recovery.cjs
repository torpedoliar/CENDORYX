#!/usr/bin/env node
// Self-contained Playwright E2E harness for PR-A1b (LicenseCard recovery & warning UI):
// Verifies LicenseCard renders recovery controls (Activate online, Download offline request,
// Upload signed license), danger/warn badges, and invalid/legacy_v1 banners across all
// degraded states (invalid, revoked, expired, unlicensed, unavailable, and HTTP 500 error).
//
// Usage (from web/, after `pnpm build`):
//   node dev/e2e-license-card-recovery.cjs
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

  const cases = [
    {
      name: 'invalid_v1_cutoff',
      status: 200,
      body: { configured: true, managed: true, state: 'invalid', error_reason: 'v1_cutoff', devices_used: 3 },
      expectText: 'Legacy v1 licenses are no longer accepted.',
      expectBadge: 'Invalid — read-only',
    },
    {
      name: 'legacy_v1_warning',
      status: 200,
      body: { configured: true, managed: true, state: 'valid', legacy_v1: true, edition: 'professional', term: 'annual', seats: 25, devices_used: 3 },
      expectText: 'This installation is using a legacy v1 license.',
      expectBadge: 'Valid',
    },
    {
      name: 'revoked',
      status: 200,
      body: { configured: true, managed: true, state: 'revoked', edition: 'enterprise', term: 'annual', seats: 50, devices_used: 5, server_url: 'https://ls.example' },
      expectBadge: 'Revoked — read-only',
    },
    {
      name: 'expired',
      status: 200,
      body: { configured: true, managed: true, state: 'expired', edition: 'enterprise', term: 'monthly', seats: 50, devices_used: 5 },
      expectBadge: 'Expired — read-only',
    },
    {
      name: 'unlicensed',
      status: 200,
      body: { configured: true, managed: true, state: 'unlicensed', devices_used: 0 },
      expectBadge: 'Unlicensed',
    },
    {
      name: 'unavailable_200',
      status: 200,
      body: { configured: true, managed: true, state: 'unavailable', error_reason: 'unavailable', devices_used: 0 },
      expectText: 'License state could not be read from the API.',
      expectBadge: 'Unavailable',
    },
    {
      name: 'fetch_500_failed',
      status: 500,
      body: { status: 'error', reason: 'db down' },
      expectText: 'License state could not be read from the API.',
      expectBadge: 'Unavailable',
    },
  ];

  try {
    for (const tc of cases) {
      const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
      await context.addInitScript(() => localStorage.setItem('cendoryx.lang', 'en'));
      const page = await context.newPage();
      const pageErrors = [];
      page.on('pageerror', (e) => pageErrors.push(String(e)));

      await page.route('**/v1/**', async (route) => {
        const req = route.request();
        const p = new URL(req.url()).pathname;
        if (p === '/v1/auth/me') {
          return route.fulfill({
            json: {
              admin: {
                id: '00000000-0000-0000-0000-0000000000a1',
                tenant_id: '00000000-0000-0000-0000-000000000011',
                role: 'owner',
                email: 'owner@sinarlogam.example',
                display_name: 'Owner',
                instance_admin: true,
              },
              expires_at: '2026-12-30T00:00:00Z',
            },
          });
        }
        if (p === '/v1/license') {
          return route.fulfill({ status: tc.status, json: tc.body });
        }
        if (p === '/v1/settings') {
          return route.fulfill({ json: { offline_threshold_minutes: 60, default_offline_threshold_minutes: 60, alert_email_to: null, alert_telegram_chat_id: null } });
        }
        return route.fulfill({ status: 404, json: { status: 'not_found', reason: 'stubbed' } });
      });

      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/settings`, { waitUntil: 'domcontentloaded' });
      try {
        await page.getByText(tc.expectBadge, { exact: true }).waitFor({ timeout: 8000 });
      } catch (err) {
        const txt = await page.locator('body').innerText().catch(() => '');
        console.error(`DEBUG [${tc.name}] url=${page.url()} body=${txt.slice(0, 600)}`);
        throw err;
      }
      if (tc.expectText) {
        await page.getByText(tc.expectText).waitFor();
      }
      // Recovery controls MUST stay visible in every state.
      await page.getByLabel('License server URL').waitFor();
      await page.getByRole('link', { name: 'Download offline request' }).waitFor();
      await page.getByLabel('Upload signed license').waitFor();
      assert.deepEqual(pageErrors, [], `${tc.name} page errors`);
      console.log(`ok: LicenseCard ${tc.name}`);
      await context.close();
    }
  } finally {
    await browser.close();
    server.close();
  }
})();
