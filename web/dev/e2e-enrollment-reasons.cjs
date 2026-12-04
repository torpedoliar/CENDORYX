#!/usr/bin/env node
// Self-contained Playwright E2E harness for P2 (Enrollment rejection visibility & reprovision guidance):
//   1. BatchProgress displays recent rejections (translated reason_code, category, masked serial hint, timestamp).
//   2. LiveAuditPanel formats enrollment.refused events into readable operator text (reason, category, token_id, serial_hint).
//   3. LiveRetirePanel displays QR + -Reprovision / --reprovision guidance both before retire and after retired_at.
//
// Usage (from web/, after `pnpm build`):
//   node dev/e2e-enrollment-reasons.cjs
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

  const tokenId = '00000000-0000-4000-8000-000000000601';
  const groupId = '00000000-0000-4000-8000-000000000031';
  const activeDevId = '00000000-0000-4000-8000-000000000701';
  const retiredDevId = '00000000-0000-4000-8000-000000000702';

  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
    const page = await context.newPage();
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
              id: '00000000-0000-0000-0000-0000000000a1',
              tenant_id: '00000000-0000-0000-0000-000000000011',
              role: 'owner',
              email: 'owner@sinarlogam.example',
              display_name: 'Owner',
              instance_admin: true,
            },
            expires_at: '2026-12-04T00:00:00Z',
          },
        });
      }
      if (p === '/v1/groups' && m === 'GET') {
        return route.fulfill({
          json: {
            groups: [{ id: groupId, site_id: '00000000-0000-0000-0000-000000000021', name: 'Gudang Utama', device_mode: 'dedicated' }],
            next_page_token: '',
          },
        });
      }
      if (p === '/v1/enrollment/config' && m === 'GET') {
        return route.fulfill({
          json: {
            ready_for_adb_script: true,
            ready_for_blank_qr: true,
            agent_public_url: 'https://10.10.6.9:8443',
            agent_apk_url: 'https://10.10.6.9/agent/cendoryx-agent.apk',
            agent_apk_version: '0.9.0',
            agent_apk_sha256: 'a1b2c3d4'.repeat(8),
            has_spki_pins: true,
            issues: [],
          },
        });
      }
      if (p === '/v1/enrollment-tokens' && m === 'GET') {
        return route.fulfill({
          json: {
            tokens: [{
              id: tokenId,
              group_id: groupId,
              server_address: 'https://10.10.6.9:8443',
              status: 'exhausted',
              expires_at: '2026-12-05T10:00:00Z',
              max_uses: 1,
              uses_count: 1,
              created_at: '2026-12-04T09:00:00Z',
            }],
            next_page_token: '',
          },
        });
      }
      if (p === `/v1/enrollment-tokens/${tokenId}/progress` && m === 'GET') {
        return route.fulfill({
          json: {
            token: {
              id: tokenId,
              group_id: groupId,
              server_address: 'https://10.10.6.9:8443',
              status: 'exhausted',
              expires_at: '2026-12-05T10:00:00Z',
              max_uses: 1,
              uses_count: 1,
              created_at: '2026-12-04T09:00:00Z',
            },
            active_device_count: 1,
            devices: [{ id: activeDevId, serial_number: 'SN-OK-0001', last_seen_at: '2026-12-04T09:10:00Z' }],
            rejections: [
              {
                id: '00000000-0000-4000-8000-000000000801',
                category: 'license',
                reason_code: 'seat_limit_reached',
                serial_number: '****1234',
                occurred_at: '2026-12-04T09:15:00Z',
                last_seen_at: '2026-12-04T09:18:00Z',
                attempt_count: 3,
              },
              {
                id: '00000000-0000-4000-8000-000000000802',
                category: 'device',
                reason_code: 'device_already_enrolled',
                serial_number: '****5678',
                occurred_at: '2026-12-04T09:12:00Z',
                last_seen_at: '2026-12-04T09:12:00Z',
                attempt_count: 1,
              },
            ],
            next_page_token: '',
          },
        });
      }
      if (p === '/v1/audit-events' && m === 'GET') {
        return route.fulfill({
          json: {
            events: [
              {
                id: '00000000-0000-4000-8000-000000000911',
                actor_type: 'agent',
                actor_identifier: `enrollment-token:${tokenId}`,
                action: 'enrollment.refused',
                details: {
                  token_id: tokenId,
                  category: 'license',
                  reason_code: 'seat_limit_reached',
                  serial_hint: '****1234',
                },
                occurred_at: '2026-12-04T09:15:00Z',
              },
            ],
            next_page_token: '',
          },
        });
      }
      if (p === `/v1/devices/${activeDevId}` && m === 'GET') {
        return route.fulfill({
          json: {
            id: activeDevId,
            tenant_id: '00000000-0000-0000-0000-000000000011',
            site_id: '00000000-0000-0000-0000-000000000021',
            group_id: groupId,
            name: 'TC52-Active',
            platform: 'android',
            serial_number: 'TC52-ACTIVE-1',
            connection_state: 'online',
          },
        });
      }
      if (p === `/v1/devices/${retiredDevId}` && m === 'GET') {
        return route.fulfill({
          json: {
            id: retiredDevId,
            tenant_id: '00000000-0000-0000-0000-000000000011',
            site_id: '00000000-0000-0000-0000-000000000021',
            group_id: groupId,
            name: 'TC52-Retired',
            platform: 'android',
            serial_number: 'TC52-RETIRED-1',
            connection_state: 'offline',
            retired_at: '2026-12-04T08:00:00Z',
          },
        });
      }
      if (p.endsWith('/commands') || p.endsWith('/command-summary') || p.endsWith('/apps') || p.endsWith('/location') || p.endsWith('/policies')) {
        return route.fulfill({ json: { commands: [], apps: [], events: [], policies: [], total: 0, queued: 0, sent: 0, acknowledged: 0, succeeded: 0, failed: 0, cancelled: 0, expired: 0, next_page_token: '' } });
      }
      return route.fulfill({ status: 404, json: { status: 'not_found', reason: `unhandled stub ${m} ${p}` } });
    });

    // 1. BatchProgress displays recent rejections with translated reason, category, and serial hint.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/enrollment`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('button', { name: /Batch progress|Progres batch/i }).first().click();
    const rejBox = page.getByTestId('batch-rejections');
    await rejBox.waitFor({ timeout: 15000 });
    const rejText = await rejBox.innerText();
    assert.match(rejText, /License seat limit reached|Kuota lisensi perangkat sudah penuh/i);
    assert.match(rejText, /Device is already enrolled|Perangkat sudah terdaftar dengan token lain/i);
    assert.match(rejText, /\*\*\*\*1234/);
    assert.match(rejText, /\*\*\*\*5678/);
    assert.match(rejText, /3×/);
    console.log('ok: BatchProgress shows translated recent rejections, attempt count, and masked serial hints');

    // 2. LiveAuditPanel formats enrollment.refused into readable operator text.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/audit`, { waitUntil: 'domcontentloaded' });
    const refusedRow = page.getByTestId('audit-enrollment-refused').first();
    await refusedRow.waitFor({ timeout: 15000 });
    const auditText = await refusedRow.innerText();
    assert.match(auditText, /Enrollment refused|Pendaftaran perangkat ditolak/i);
    assert.match(auditText, /License seat limit reached|Kuota lisensi perangkat sudah penuh/i);
    assert.match(auditText, /\*\*\*\*1234/);
    console.log('ok: LiveAuditPanel formats enrollment.refused into readable operator text');

    // 3. LiveRetirePanel shows -Reprovision / --reprovision guidance before retire AND after retired_at.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${activeDevId}`, { waitUntil: 'domcontentloaded' });
    const preGuidance = page.getByTestId('retire-reprovision-guidance');
    await preGuidance.waitFor({ timeout: 15000 });
    const preText = await preGuidance.innerText();
    assert.match(preText, /-Reprovision/);
    assert.match(preText, /--reprovision/);
    console.log('ok: LiveRetirePanel shows -Reprovision / --reprovision guidance before retire');

    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${retiredDevId}`, { waitUntil: 'domcontentloaded' });
    const retiredHint = page.getByTestId('retired-reprovision-hint');
    await retiredHint.waitFor({ timeout: 15000 });
    const retiredText = await retiredHint.innerText();
    assert.match(retiredText, /-Reprovision/);
    assert.match(retiredText, /--reprovision/);
    console.log('ok: LiveRetirePanel shows -Reprovision / --reprovision guidance when retired_at is set');

    assert.deepEqual(pageErrors, []);
    console.log('enrollment-reasons e2e: all checks passed');
  } finally {
    await browser.close();
    server.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
