#!/usr/bin/env node
// End-to-end Playwright test for the "Download ADB provisioning script" feature on /enrollment:
//   1. Misconfigured state (localhost agent URL + missing APK): shared warning banner, Settings
//      link for instance admins (contact-admin text for non-instance admins), disabled download
//      button, and 409 Conflict on direct POST /v1/enrollment-scripts.
//   2. Configured state (reachable HTTPS agent URL + HTTPS APK + SHA-256 + SPKI pins): banner
//      clears, downloading .ps1 and .sh emits valid script downloads, newly issued tokens appear
//      in the Enrollment tokens table, and enrollment.adb_script events appear in /audit without
//      leaking raw tokens.
//   3. Sample mode: preview button triggers the preview toast.
//
// Usage (from web/, after `pnpm build`):
//   node dev/e2e-adb-script.cjs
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

async function readDownloadText(download) {
  const stream = await download.createReadStream();
  const chunks = [];
  for await (const c of stream) chunks.push(c);
  return Buffer.concat(chunks).toString('utf8');
}

(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  const { server, url: dashboard } = await startStaticServer(distDir);
  const browser = await chromium.launch({ channel: 'chrome', headless: true });

  const groupId = '00000000-0000-0000-0000-000000000031';
  const sha = 'a1b2c3d4'.repeat(8);
  const state = {
    instanceAdmin: true,
    configured: false,
    tokens: [],
    auditEvents: [],
    seq: 0,
  };

  try {
    const context = await browser.newContext({ acceptDownloads: true, viewport: { width: 1440, height: 1000 } });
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
              instance_admin: state.instanceAdmin,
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
      if (p === '/v1/enrollment-tokens' && m === 'GET') {
        return route.fulfill({ json: { tokens: state.tokens, next_page_token: '' } });
      }
      if (p === '/v1/enrollment/config' && m === 'GET') {
        if (!state.configured) {
          return route.fulfill({
            headers: { 'Cache-Control': 'no-store' },
            json: {
              ready_for_adb_script: false,
              ready_for_blank_qr: false,
              agent_public_url: 'https://localhost:9443',
              agent_apk_url: '',
              agent_apk_version: '',
              agent_apk_sha256: '',
              has_spki_pins: true,
              issues: [
                { code: 'agent_public_url_localhost', field: 'agent_host', message: 'Agent public URL points to localhost and cannot be reached by devices.' },
                { code: 'agent_apk_url_missing', field: 'agent_apk', message: 'No agent APK download URL is configured.' },
              ],
            },
          });
        }
        return route.fulfill({
          headers: { 'Cache-Control': 'no-store' },
          json: {
            ready_for_adb_script: true,
            ready_for_blank_qr: true,
            agent_public_url: 'https://10.10.6.9:8443',
            agent_apk_url: 'https://10.10.6.9/agent/cendoryx-agent.apk',
            agent_apk_version: '0.9.0',
            agent_apk_sha256: sha,
            has_spki_pins: true,
            issues: [],
          },
        });
      }
      if (p === '/v1/enrollment-scripts' && m === 'POST') {
        if (!state.configured) {
          return route.fulfill({
            status: 409,
            json: {
              status: 'agent_public_url_localhost',
              reason: 'Agent public URL points to localhost and cannot be reached by devices.',
              issues: [
                { code: 'agent_public_url_localhost', field: 'agent_host', message: 'Agent public URL points to localhost and cannot be reached by devices.' },
                { code: 'agent_apk_url_missing', field: 'agent_apk', message: 'No agent APK download URL is configured.' },
              ],
            },
          });
        }
        const body = req.postDataJSON();
        const deviceCount = Number(body.device_count || 1);
        const createdIds = [];
        const rawTokens = [];
        const expiresAt = '2026-12-03T15:30:00Z';
        for (let i = 0; i < deviceCount; i++) {
          state.seq += 1;
          const tokId = `00000000-0000-4000-8000-${String(500 + state.seq).padStart(12, '0')}`;
          const rawTok = `e2e_secret_tok_${state.seq}_xyz`;
          createdIds.push(tokId);
          rawTokens.push(rawTok);
          state.tokens.unshift({
            id: tokId,
            group_id: body.group_id,
            server_address: 'https://10.10.6.9:8443',
            status: 'active',
            expires_at: expiresAt,
            max_uses: 1,
            uses_count: 0,
            created_at: '2026-12-03T15:00:00Z',
          });
        }
        state.auditEvents.unshift({
          id: `00000000-0000-4000-8000-00000000090${state.auditEvents.length + 1}`,
          actor_type: 'admin',
          actor_identifier: 'owner@sinarlogam.example',
          action: 'enrollment.adb_script',
          details: {
            token_id: createdIds[0],
            token_ids: createdIds.join(','),
            device_count: String(deviceCount),
            group_id: body.group_id,
            platform: body.platform,
            expires_at: expiresAt,
            max_uses: '1',
          },
          occurred_at: '2026-12-03T15:00:00Z',
        });
        const ext = body.platform === 'windows' ? 'ps1' : 'sh';
        const filename = `cendoryx-provision-gudang-utama-20261203.${ext}`;
        const script = body.platform === 'windows'
          ? `<#\nCendoryx\n#>\n$DeviceCount = ${deviceCount}\n$ServerUrl = 'https://10.10.6.9:8443'\n$Tokens = @(${rawTokens.map((t) => `'${t}'`).join(', ')})\n$ExpectedApkSha256 = '${sha}'\n$broadcastCmd | & $adb -s $dev shell\n# UsbProvisionReceiver\n`
          : `#!/usr/bin/env bash\n# chmod 600\nset -euo pipefail\nDEVICE_COUNT=${deviceCount}\nSERVER_URL='https://10.10.6.9:8443'\nTOKENS=(${rawTokens.map((t) => `'${t}'`).join(' ')})\nEXPECTED_APK_SHA256='${sha}'\nprintf '%s' "$tok" | "$adb_cmd" -s "$dev" shell\n# UsbProvisionReceiver\n`;
        return route.fulfill({
          status: 200,
          headers: {
            'Content-Type': 'text/plain; charset=utf-8',
            'Content-Disposition': `attachment; filename="${filename}"`,
            'Cache-Control': 'no-store',
            'X-Content-Type-Options': 'nosniff',
            'X-Cendoryx-Token-Id': createdIds[0],
            'X-Cendoryx-Token-Ids': createdIds.join(','),
            'X-Cendoryx-Device-Count': String(deviceCount),
            'X-Cendoryx-Expires-At': expiresAt,
          },
          body: script,
        });
      }
      const revokeMatch = /^\/v1\/enrollment-tokens\/([^/]+)\/revoke$/.exec(p);
      if (revokeMatch && m === 'POST') {
        const tok = state.tokens.find((t) => t.id === revokeMatch[1]);
        if (!tok) {
          return route.fulfill({ status: 404, json: { status: 'not_found', reason: 'not found' } });
        }
        tok.status = 'revoked';
        tok.revoked_at = '2026-12-03T15:05:00Z';
        return route.fulfill({ json: tok });
      }
      if (p === '/v1/audit-events' && m === 'GET') {
        return route.fulfill({ json: { events: state.auditEvents, next_page_token: '' } });
      }
      return route.fulfill({ status: 404, json: { status: 'not_found', reason: `unhandled stub ${m} ${p}` } });
    });

    // 1. Misconfigured state: warning banner + disabled button + 409 check.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/enrollment`, { waitUntil: 'domcontentloaded' });
    const banner = page.getByTestId('provisioning-config-banner');
    await banner.waitFor({ timeout: 20000 });
    await banner.getByText(/localhost:9443/).waitFor();
    await banner.getByRole('link', { name: /Settings|Pengaturan/ }).waitFor();
    assert.equal(await page.getByTestId('adb-script-download').isDisabled(), true, 'download button must be disabled when misconfigured');

    const conflictResp = await page.evaluate(async (base) => {
      const res = await fetch(`${base}/v1/enrollment-scripts`, {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ group_id: '00000000-0000-0000-0000-000000000031', platform: 'windows' }),
      });
      return { status: res.status, json: await res.json() };
    }, dashboard);
    assert.equal(conflictResp.status, 409);
    assert.equal(conflictResp.json.issues.length, 2);
    assert.equal(state.tokens.length, 0);
    console.log('ok: misconfigured state blocks download with banner and 409');

    // Non-instance admin sees contact-admin note instead of Settings link.
    state.instanceAdmin = false;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await banner.waitFor({ timeout: 10000 });
    assert.equal(await banner.getByRole('link').count(), 0);
    await banner.getByText(/instance administrator/i).waitFor();
    state.instanceAdmin = true;
    console.log('ok: non-instance admin sees contact-admin guidance');

    // 2. Configured state: banner gone, download .ps1 and .sh, tokens and audit updated.
    state.configured = true;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator('[data-testid="adb-script-download"]:not([disabled])').waitFor({ timeout: 10000 });
    assert.equal(await page.getByTestId('provisioning-config-banner').count(), 0);
    assert.equal(await page.getByTestId('adb-script-download').isDisabled(), false);

    // Download Windows .ps1 with batch device_count = 3
    await page.getByTestId('adb-script-card').getByRole('radio', { name: /Windows/ }).click();
    await page.getByTestId('adb-script-device-count').fill('3');
    const [dlWin] = await Promise.all([
      page.waitForEvent('download'),
      page.getByTestId('adb-script-download').click(),
    ]);
    assert.match(dlWin.suggestedFilename(), /^cendoryx-provision-gudang-utama-\d{8}\.ps1$/);
    const psText = await readDownloadText(dlWin);
    assert.match(psText, /UsbProvisionReceiver/);
    assert.match(psText, /\$DeviceCount = 3/);
    assert.match(psText, /10\.10\.6\.9:8443/);
    await page.getByTestId('adb-script-instructions').getByText(/powershell -ExecutionPolicy Bypass -File/).waitFor();
    assert.equal(state.tokens.length, 3);
    assert.equal(await page.locator('tbody tr').count(), 3);
    console.log('ok: downloaded batch .ps1 (device_count=3) and 3 single-use tokens appeared');

    // Download macOS/Linux .sh with batch device_count = 2
    await page.getByTestId('adb-script-card').getByRole('radio', { name: /macOS \/ Linux/ }).click();
    await page.getByTestId('adb-script-device-count').fill('2');
    const [dlUnix] = await Promise.all([
      page.waitForEvent('download'),
      page.getByTestId('adb-script-download').click(),
    ]);
    assert.match(dlUnix.suggestedFilename(), /^cendoryx-provision-gudang-utama-\d{8}\.sh$/);
    const shText = await readDownloadText(dlUnix);
    assert.equal(shText.includes('\r'), false, '.sh must use LF only');
    assert.match(shText, /^#!\/usr\/bin\/env bash/);
    assert.match(shText, /chmod 600/);
    assert.match(shText, /DEVICE_COUNT=2/);
    assert.match(shText, /UsbProvisionReceiver/);
    await page.getByTestId('adb-script-instructions').getByText(/chmod 600 .* && bash /).waitFor();
    console.log('ok: downloaded batch .sh (LF, device_count=2) and showed chmod 600 run command');

    // Token table shows all 5 issued single-use tokens.
    assert.equal(state.tokens.length, 5);
    assert.equal(await page.locator('tbody tr').count(), 5);
    console.log('ok: all 5 single-use batch tokens appear in token table');

    // Batch revoke button revokes the 2 tokens from the latest downloaded .sh batch.
    const revokeBatchBtn = page.getByTestId('adb-script-revoke-batch');
    await revokeBatchBtn.waitFor({ timeout: 5000 });
    assert.match(await revokeBatchBtn.innerText(), /\(2\)/);
    await revokeBatchBtn.click();
    await page.getByText(/Revoked 2 batch token|2 token batch dicabut/).first().waitFor({ timeout: 10000 });
    assert.equal(state.tokens.filter((t) => t.status === 'revoked').length, 2);
    assert.equal(state.tokens.filter((t) => t.status === 'active').length, 3);
    console.log('ok: batch revoke revoked 2 batch tokens via X-Cendoryx-Token-Ids');

    // Audit trail records enrollment.adb_script with device_count without raw tokens.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/audit`, { waitUntil: 'domcontentloaded' });
    await page.getByText('enrollment.adb_script').first().waitFor({ timeout: 10000 });
    const auditBody = await page.locator('body').innerText();
    assert.equal(auditBody.includes('e2e_secret_tok_'), false, 'audit UI must never show raw token');
    assert.equal(state.auditEvents.some((e) => e.action === 'enrollment.adb_script' && e.details.device_count === '3'), true);
    console.log('ok: audit page records enrollment.adb_script with device_count and no raw token');

    // Sample mode preview button works.
    await page.goto(`${dashboard}/#/enrollment`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('button', { name: /Download ADB script|Unduh skrip ADB/ }).click();
    await page.getByText(/Preview only|Hanya pratinjau/).waitFor({ timeout: 10000 });
    console.log('ok: sample mode preview button triggers preview toast');

    assert.deepEqual(pageErrors, []);
    console.log('adb-script e2e: all checks passed');
  } finally {
    await browser.close();
    server.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
