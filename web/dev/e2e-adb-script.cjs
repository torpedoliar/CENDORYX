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
  const samplePublicCertPem = [
    '-----BEGIN CERTIFICATE-----',
    'MIICATCCAWqgAwIBAgIUdGVzdGNlbmRvcnl4Y2EwMTIzNDU2Nzg5MA0GCSqGSIb3',
    'DQEBCwUAMBMxETAPBgNVBAMMCENlbmRvcnl4MB4XDTI2MDEwMTAwMDAwMFoXDTM2',
    'MDEwMTAwMDAwMFowEzERMA8GA1UEAwwIQ2VuZG9yeXgwggEiMA0GCSqGSIb3DQEB',
    'AQUAA4IBDwAwggEKAoIBAQDMAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA',
    'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA',
    'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA',
    'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA',
    'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAABAgMBAAEw',
    'DQYJKoZIhvcNAQELBQADggEBAA==',
    '-----END CERTIFICATE-----',
  ].join('\n');
  const state = {
    instanceAdmin: true,
    configured: false,
    privateCA: false,
    configFail: false,
    tokens: [],
    auditEvents: [],
    seq: 0,
    caPem: '',
    caPutCalls: [],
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
      if (p === '/v1/license' && m === 'GET') {
        return route.fulfill({ json: { configured: true, state: 'valid', writes_blocked: false, devices_used: 0, seats: 50, edition: 'professional', term: 'annual' } });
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
      if (p === '/v1/enrollment-tokens' && m === 'POST') {
        const body = req.postDataJSON();
        state.seq += 1;
        const tokId = `00000000-0000-4000-8000-${String(700 + state.seq).padStart(12, '0')}`;
        const rawTok = `e2e_qr_tok_${state.seq}_xyz`;
        const tok = {
          id: tokId,
          group_id: body.group_id,
          server_address: state.configured ? 'https://10.10.6.9:8443' : 'https://localhost:9443',
          status: 'active',
          expires_at: new Date(Date.now() + 86400_000).toISOString(),
          max_uses: body.max_uses || 1,
          uses_count: 0,
          created_at: '2026-12-03T15:00:00Z',
          ...(body.wifi_ssid ? { wifi_ssid: body.wifi_ssid, wifi_security: body.wifi_security || 'WPA', wifi_hidden: Boolean(body.wifi_hidden) } : {}),
        };
        state.tokens.unshift(tok);
        return route.fulfill({
          status: 201,
          json: {
            ...tok,
            token: rawTok,
            server_spki_pins: ['pin-e2e-spki-1'],
            ...(state.configured ? {
              agent_apk_url: 'https://10.10.6.9/agent/cendoryx-agent.apk',
              agent_apk_signature_checksum: 'sig-checksum-e2e',
            } : {}),
            ...(body.wifi_password ? { wifi_password: body.wifi_password } : {}),
          },
        });
      }
      if (p === '/v1/certificates' && m === 'GET') {
        return route.fulfill({ json: { server_tls_not_after: '2027-06-01T00:00:00Z', device_ca_not_after: '2036-01-01T00:00:00Z', live_credentials: 4 } });
      }
      if (p === '/v1/instance/health' && m === 'GET') {
        const cfg = state.privateCA
          ? {
              ready_for_adb_script: true,
              ready_for_blank_qr: false,
              agent_public_url: 'https://10.10.6.9:8443',
              agent_apk_url: 'https://10.10.6.9/agent/cendoryx-agent.apk',
              agent_apk_version: '0.9.0',
              agent_apk_sha256: sha,
              has_spki_pins: true,
              issues: [
                {
                  code: 'agent_apk_private_ca_qr_unsupported',
                  field: 'dashboard_url',
                  message: 'Factory-reset QR requires the APK on a publicly trusted HTTPS host; use the ADB script, or host the APK at an address with a publicly trusted certificate.',
                },
              ],
            }
          : !state.configured
          ? {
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
            }
          : {
              ready_for_adb_script: true,
              ready_for_blank_qr: true,
              agent_public_url: 'https://10.10.6.9:8443',
              agent_apk_url: 'https://10.10.6.9/agent/cendoryx-agent.apk',
              agent_apk_version: '0.9.0',
              agent_apk_sha256: sha,
              has_spki_pins: true,
              issues: [],
            };
        return route.fulfill({
          json: {
            build: { version: '0.9.0-e2e' },
            database: { ok: true, latency_ms: 2 },
            disk: { path: '/var/lib/cendoryx', total_bytes: 1000000, free_bytes: 800000, used_bytes: 200000 },
            certificates: { managed_pki: true },
            notifications: { queued: 0, sending: 0, failed: 0, sent_24h: 0 },
            devices: { total: 0, online: 0, offline: 0, never_seen: 0 },
            agent_versions: [],
            provisioning: cfg,
            checked_at: '2026-12-04T08:00:00Z',
          },
        });
      }
      if (p === '/v1/instance/settings' && m === 'GET') {
        return route.fulfill({
          json: {
            smtp_addr: '', smtp_from: '', smtp_user: '', smtp_password_set: false, telegram_bot_token_set: false,
            alert_email_to: '', alert_telegram_chat_id: '', session_hours: 8, login_max_attempts: 5,
            login_lock_seconds: 60, login_lock_max_seconds: 900, login_ip_burst: 10, login_ip_per_minute: 20,
            custody_retention_days: 1825, secrets_writable: true,
            dashboard_url: 'https://mdm.example.com', dashboard_internal_url: 'http://10.10.6.9:8080',
            agent_host: '10.10.6.9:8443', agent_extra_hosts: '', trusted_proxies: '10.10.6.2',
            enroll_per_token_per_minute: 300, enroll_global_per_minute: 1200,
            backup_enabled: false, backup_time: '02:00', backup_dir: '', backup_retention_count: 14, backup_passphrase_set: false,
            updates_window_enabled: false, updates_window_time: '03:00', updates_channel: 'stable',
            agent_update_channel: 'stable', agent_update_rollout_percent: 100,
            agent_apk_ca_pem: state.caPem, agent_apk_ca_set: Boolean(state.caPem),
            central_auto_approve_sync_license: true, central_auto_approve_backup: false, central_auto_approve_upgrade: false,
            central_maintenance_window_enabled: false, central_maintenance_window_start: '01:00', central_maintenance_window_end: '05:00', central_maintenance_window_timezone: 'Asia/Jakarta',
          },
        });
      }
      if (p === '/v1/instance/settings' && m === 'PUT') {
        const body = req.postDataJSON();
        if (Object.prototype.hasOwnProperty.call(body, 'agent_apk_ca_pem')) {
          state.caPutCalls.push(body.agent_apk_ca_pem);
          state.caPem = body.agent_apk_ca_pem;
        }
        return route.fulfill({
          json: {
            smtp_addr: '', smtp_from: '', smtp_user: '', smtp_password_set: false, telegram_bot_token_set: false,
            alert_email_to: '', alert_telegram_chat_id: '', session_hours: 8, login_max_attempts: 5,
            login_lock_seconds: 60, login_lock_max_seconds: 900, login_ip_burst: 10, login_ip_per_minute: 20,
            custody_retention_days: 1825, secrets_writable: true,
            dashboard_url: 'https://mdm.example.com', dashboard_internal_url: 'http://10.10.6.9:8080',
            agent_host: '10.10.6.9:8443', agent_extra_hosts: '', trusted_proxies: '10.10.6.2',
            enroll_per_token_per_minute: 300, enroll_global_per_minute: 1200,
            backup_enabled: false, backup_time: '02:00', backup_dir: '', backup_retention_count: 14, backup_passphrase_set: false,
            updates_window_enabled: false, updates_window_time: '03:00', updates_channel: 'stable',
            agent_update_channel: 'stable', agent_update_rollout_percent: 100,
            agent_apk_ca_pem: state.caPem, agent_apk_ca_set: Boolean(state.caPem),
            central_auto_approve_sync_license: true, central_auto_approve_backup: false, central_auto_approve_upgrade: false,
            central_maintenance_window_enabled: false, central_maintenance_window_start: '01:00', central_maintenance_window_end: '05:00', central_maintenance_window_timezone: 'Asia/Jakarta',
          },
        });
      }
      if (p === '/v1/instance/network' && m === 'GET') {
        return route.fulfill({
          json: {
            managed_pki: true,
            dashboard_listen: '0.0.0.0:8080',
            agent_listen: '0.0.0.0:8443',
            agent_public_url: 'https://10.10.6.9:8443',
            server_spki_pins: ['pin-e2e-spki-1'],
            leaf_hosts: ['10.10.6.9'],
            server_ca_pem: state.caPem,
          },
        });
      }
      if (p === '/v1/enrollment/config' && m === 'GET') {
        if (state.configFail) {
          return route.fulfill({ status: 500, json: { status: 'error', reason: 'simulated config failure' } });
        }
        if (state.privateCA) {
          return route.fulfill({
            headers: { 'Cache-Control': 'no-store' },
            json: {
              ready_for_adb_script: true,
              ready_for_blank_qr: false,
              agent_public_url: 'https://10.10.6.9:8443',
              agent_apk_url: 'https://10.10.6.9/agent/cendoryx-agent.apk',
              agent_apk_version: '0.9.0',
              agent_apk_sha256: sha,
              has_spki_pins: true,
              issues: [
                {
                  code: 'agent_apk_private_ca_qr_unsupported',
                  field: 'dashboard_url',
                  message: 'Factory-reset QR requires the APK on a publicly trusted HTTPS host; use the ADB script, or host the APK at an address with a publicly trusted certificate.',
                },
              ],
            },
          });
        }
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
        if (state.failRevokeId === '*' || tok.id === state.failRevokeId) return route.fulfill({ status: 500, contentType: 'application/json', body: '{"status":"error"}' });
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
    const openAdvanced = async () => {
      const d = page.getByTestId('enroll-advanced-from-start');
      await d.waitFor({ timeout: 20000 });
      if ((await d.getAttribute('open')) === null) await d.locator('summary').click();
    };
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/enrollment`, { waitUntil: 'domcontentloaded' });
    await openAdvanced();
    const banner = page.getByTestId('provisioning-config-banner').first();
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

    // QR preview hides <svg>, blocks print sheet, disables Copy payload, and omits ready message while ready_for_blank_qr is false.
    await page.getByRole('button', { name: /Issue token|Terbitkan token/ }).click();
    await page.getByTestId('qr-not-ready-badge').waitFor({ timeout: 10000 });
    await page.getByTestId('qr-not-ready-warning').getByRole('link', { name: /Settings|Pengaturan/ }).waitFor();
    await page.getByTestId('enrollment-qr-blocked').waitFor({ timeout: 5000 });
    assert.equal(await page.getByRole('img', { name: 'QR code' }).count(), 0, 'QR <svg> must not render when not ready');
    assert.equal(await page.locator('#enrollment-print-sheet').count(), 0, 'print sheet must not render when not ready');
    assert.equal(await page.getByText(/This QR provisions a factory-reset device|QR ini menyiapkan perangkat/).count(), 0, 'no ready message alongside warning');
    assert.equal(await page.getByRole('button', { name: /Copy provisioning payload|Salin isi QR penyiapan perangkat/ }).isDisabled(), true, 'Copy payload must be disabled when not ready');
    assert.equal(await page.getByRole('button', { name: /Print enrollment QR sheet|Cetak lembar QR/ }).count(), 0);
    state.tokens = [];
    console.log('ok: misconfigured state blocks download with banner, 409, and fail-closed QR blocking');

    // Non-instance admin sees contact-admin note instead of Settings link.
    state.instanceAdmin = false;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await openAdvanced();
    await banner.waitFor({ timeout: 10000 });
    assert.equal(await banner.getByRole('link').count(), 0);
    await banner.getByText(/instance administrator|administrator instansi/i).waitFor();
    state.instanceAdmin = true;
    console.log('ok: non-instance admin sees contact-admin guidance');

    // 2. Configured state: banner gone, download .ps1 and .sh, tokens and audit updated.
    state.configured = true;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await openAdvanced();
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

    // Batch revoke button opens ConfirmDialog; cancelling keeps tokens active, confirming revokes the 2 tokens from the latest downloaded .sh batch.
    const revokeBatchBtn = page.getByTestId('adb-script-revoke-batch');
    await revokeBatchBtn.waitFor({ timeout: 5000 });
    assert.match(await revokeBatchBtn.innerText(), /\(2\)/);
    await revokeBatchBtn.click();
    await page.getByTestId('confirm-dialog-cancel').click();
    assert.equal(state.tokens.filter((t) => t.status === 'revoked').length, 0, 'cancelling batch revoke must leave all tokens active');
    // Both revokes fail: the warning carries the cause.
    state.failRevokeId = '*';
    await revokeBatchBtn.click();
    await page.getByTestId('confirm-dialog-proceed').click();
    const failedBox = page.getByTestId('adb-script-revoke-failed');
    await failedBox.waitFor({ timeout: 10000 });
    assert.match(await failedBox.innerText(), /Detail: HTTP 500/);
    assert.equal(state.tokens.filter((t) => t.status === 'revoked').length, 0);
    // One of the two still fails on retry: a count, never the success message; the next retry finishes it.
    state.failRevokeId = state.tokens[0].id; // the mock lists newest first
    await failedBox.getByRole('button').click();
    await failedBox.getByText(/^1 token/).waitFor({ timeout: 10000 });
    assert.match(await failedBox.innerText(), /1 token\(s\) could not be revoked|1 token gagal dicabut/);
    assert.equal(await page.getByText(/Revoked \d+ batch token|\d+ token batch dicabut/).count(), 0, 'partial failure must not report success');
    assert.equal(state.tokens.filter((t) => t.status === 'revoked').length, 1);
    state.failRevokeId = '';
    await failedBox.getByRole('button').click();
    await page.getByText(/Revoked 1 batch token|1 token batch dicabut/).first().waitFor({ timeout: 10000 });
    assert.equal(await failedBox.count(), 0);
    assert.equal(state.tokens.filter((t) => t.status === 'revoked').length, 2);
    assert.equal(state.tokens.filter((t) => t.status === 'active').length, 3);
    console.log('ok: batch revoke requires ConfirmDialog, cancel leaves active, confirm revokes 2 tokens');

    // Audit trail records enrollment.adb_script with device_count without raw tokens.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/audit`, { waitUntil: 'domcontentloaded' });
    await page.getByText(/USB enrollment script|skrip pendaftaran lewat USB/).first().waitFor({ timeout: 10000 });
    // textContent, not innerText: the collapsed details must not carry a token either.
    const auditBody = await page.locator('body').textContent();
    assert.match(auditBody, /enrollment\.adb_script/, 'the action code is kept in the details');
    assert.equal(auditBody.includes('e2e_secret_tok_'), false, 'audit UI must never show raw token');
    assert.equal(state.auditEvents.some((e) => e.action === 'enrollment.adb_script' && e.details.device_count === '3'), true);
    console.log('ok: audit page records enrollment.adb_script with device_count and no raw token');

    // Configured QR issuance shows unblocked QR, 3 operator steps, Wi-Fi notes without plaintext password, and print sheet.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/enrollment`, { waitUntil: 'domcontentloaded' });
    await openAdvanced();
    await page.locator('[data-testid="adb-script-download"]:not([disabled])').waitFor({ timeout: 10000 });
    await page.getByText(/Wi-Fi for a factory-reset device|Wi-Fi untuk perangkat yang di-reset pabrik/).click();
    await page.getByLabel(/Network name \(SSID\)|Nama jaringan \(SSID\)/).fill('Gudang-WiFi');
    await page.getByLabel(/^Password$|^Kata sandi$/).fill('super-secret-wifi-pass');
    await page.getByRole('button', { name: /Issue token|Terbitkan token/ }).click();
    await page.getByTestId('enrollment-operator-steps').waitFor({ timeout: 10000 });
    assert.equal(await page.getByTestId('qr-not-ready-badge').count(), 0);
    assert.equal(await page.locator('[data-testid="enrollment-qr-preview"] svg[aria-label="QR code"]').count(), 1);
    assert.equal(await page.getByRole('button', { name: /Copy provisioning payload|Salin isi QR penyiapan perangkat/ }).isDisabled(), false);
    assert.equal(await page.getByTestId('enrollment-operator-steps').locator('ol li').count(), 3);
    const wifiNotes = await page.getByTestId('enrollment-wifi-notes').innerText();
    assert.match(wifiNotes, /Gudang-WiFi/);
    assert.equal(wifiNotes.includes('super-secret-wifi-pass'), false, 'Wi-Fi notes must never expose plaintext password');
    const qrCardText = await page.getByTestId('issued-qr-card').innerText();
    assert.equal(qrCardText.includes('super-secret-wifi-pass'), false, 'QR card must never display plaintext Wi-Fi password');
    const printSheetText = await page.locator('#enrollment-print-sheet').textContent();
    assert.match(printSheetText, /Gudang-WiFi/);
    assert.equal(printSheetText.includes('super-secret-wifi-pass'), false, 'print sheet must never expose plaintext Wi-Fi password');
    assert.equal(await page.locator('#enrollment-print-sheet ol li').count(), 3);
    console.log('ok: configured QR unblocked with 3 operator steps and safe Wi-Fi notes');

    // Fresh config re-check on print & issue: flip ready -> not-ready WITHOUT reloading the page.
    state.configured = false;
    await page.getByRole('button', { name: /Print enrollment QR sheet|Cetak lembar QR/ }).click();
    await page.getByTestId('qr-not-ready-badge').waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('img', { name: 'QR code' }).count(), 0, 'print must re-check config and hide QR <svg>');
    assert.equal(await page.locator('#enrollment-print-sheet').count(), 0);
    assert.equal(await page.getByRole('button', { name: /Copy provisioning payload|Salin isi QR penyiapan perangkat/ }).isDisabled(), true);

    // Re-open page while configured, then flip to not-ready before clicking Issue token (stale mount state -> fresh re-fetch blocks QR).
    state.configured = true;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await openAdvanced();
    await page.locator('[data-testid="adb-script-download"]:not([disabled])').waitFor({ timeout: 10000 });
    state.configured = false;
    await page.getByRole('button', { name: /Issue token|Terbitkan token/ }).click();
    await page.getByTestId('qr-not-ready-badge').waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('img', { name: 'QR code' }).count(), 0, 'issue must refresh config and hide QR <svg>');
    assert.equal(await page.getByRole('button', { name: /Copy provisioning payload|Salin isi QR penyiapan perangkat/ }).isDisabled(), true);

    // Fail-closed when /v1/enrollment/config fails (HTTP 500) during issue.
    state.configFail = true;
    await page.getByRole('button', { name: /Issue token|Terbitkan token/ }).click();
    await page.getByTestId('enrollment-qr-blocked').waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('img', { name: 'QR code' }).count(), 0, 'config fetch error must fail closed');
    assert.equal(await page.getByRole('button', { name: /Copy provisioning payload|Salin isi QR penyiapan perangkat/ }).isDisabled(), true);
    state.configFail = false;
    state.configured = true;
    console.log('ok: fresh config re-check on issue & print fails closed when config degrades or errors');

    // Private-CA mode: ADB script IS enabled and downloads, while QR remains blocked with agent_apk_private_ca_qr_unsupported,
    // and Health page must NOT show green "All ready" message.
    state.privateCA = true;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await openAdvanced();
    await page.locator('[data-testid="adb-script-download"]:not([disabled])').waitFor({ timeout: 10000 });
    await page.getByTestId('provisioning-config-banner').first().getByText(/publicly trusted|dipercaya publik/i).waitFor({ timeout: 5000 });
    await page.getByRole('button', { name: /Issue token|Terbitkan token/ }).click();
    await page.getByTestId('qr-not-ready-badge').waitFor({ timeout: 10000 });
    await page.getByTestId('qr-not-ready-warning').getByText(/publicly trusted|dipercaya publik/i).waitFor({ timeout: 5000 });
    assert.equal(await page.getByRole('img', { name: 'QR code' }).count(), 0, 'private CA must block QR <svg>');
    assert.equal(await page.getByRole('button', { name: /Copy provisioning payload|Salin isi QR penyiapan perangkat/ }).isDisabled(), true);

    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/health`, { waitUntil: 'domcontentloaded' });
    const privHealth = page.getByTestId('health-card-provisioning');
    await privHealth.waitFor({ timeout: 10000 });
    assert.equal(await page.getByTestId('health-provisioning-all-ready').count(), 0, 'Health must not show All ready when blank QR is false');
    await page.getByTestId('health-provisioning-issues').getByText(/publicly trusted|dipercaya publik/i).waitFor({ timeout: 5000 });
    state.privateCA = false;
    console.log('ok: private CA keeps ADB script enabled while blocking QR and omitting Health All ready');

    // Health page displays Provisioning readiness card with ready status and quick links.
    await page.reload({ waitUntil: 'domcontentloaded' });
    const healthProv = page.getByTestId('health-card-provisioning');
    await healthProv.waitFor({ timeout: 10000 });
    await page.getByTestId('health-provisioning-all-ready').waitFor({ timeout: 5000 });
    const healthProvText = await healthProv.innerText();
    assert.match(healthProvText, /Provisioning readiness|Kesiapan penyiapan perangkat/i);
    assert.match(healthProvText, /10\.10\.6\.9:8443/);
    await healthProv.getByRole('link', { name: /Open Settings|Buka Pengaturan/ }).waitFor();
    await healthProv.getByRole('link', { name: /Add a phone|Buka Tambah HP/ }).waitFor();
    console.log('ok: health page shows Provisioning readiness card');

    // Without instance admin, certificate dates and the credential count stay visible in Health.
    state.instanceAdmin = false;
    await page.reload({ waitUntil: 'domcontentloaded' });
    const basic = page.getByTestId('health-card-certs-basic');
    await basic.waitFor({ timeout: 10000 });
    assert.match(await basic.innerText(), /(Server TLS expires|TLS server berakhir).*2027[\s\S]*(Device CA expires|CA perangkat berakhir).*2036[\s\S]*4 (live device credentials|kredensial perangkat aktif)/);
    assert.equal(await page.getByTestId('health-dashboard').count(), 0);
    state.instanceAdmin = true;
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByTestId('health-dashboard').waitFor({ timeout: 10000 });
    console.log('ok: non-instance admin sees certificate dates and credential count in Health');

    // Settings -> Network tab: rejects private key PEM, uploads/saves public CA PEM, and clears CA PEM.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/settings?tab=server`, { waitUntil: 'domcontentloaded' });
    const instanceCard = page.locator('div.mx-auto').filter({ hasText: /Applies to this whole Cendoryx server|Berlaku untuk seluruh server Cendoryx/ }).last();
    await instanceCard.getByRole('radio', { name: /Network|Jaringan/ }).click();
    await page.getByTestId('agent-apk-ca-card').waitFor({ timeout: 10000 });
    await page.getByTestId('agent-apk-ca-file').setInputFiles({
      name: 'bad-key.pem',
      mimeType: 'application/x-pem-file',
      buffer: Buffer.from('-----BEGIN PRIVATE KEY-----\nZmFrZQ==\n-----END PRIVATE KEY-----\n'),
    });
    await page.getByTestId('agent-apk-ca-error').waitFor({ timeout: 5000 });
    await page.getByTestId('agent-apk-ca-file').setInputFiles({
      name: 'proxy-ca.pem',
      mimeType: 'application/x-pem-file',
      buffer: Buffer.from(samplePublicCertPem),
    });
    await page.getByTestId('agent-apk-ca-notice').waitFor({ timeout: 5000 });
    await instanceCard.getByRole('button', { name: /^(Save|Simpan)$/ }).click();
    await page.getByText(/Saved\. Every server process|Tersimpan\. Semua proses server/).waitFor({ timeout: 10000 });
    assert.equal(state.caPutCalls.length, 1);
    assert.match(state.caPutCalls[0], /BEGIN CERTIFICATE/);
    await page.getByTestId('agent-apk-ca-clear').click();
    await instanceCard.getByRole('button', { name: /^(Save|Simpan)$/ }).click();
    await page.getByText(/Saved\. Every server process|Tersimpan\. Semua proses server/).waitFor({ timeout: 10000 });
    assert.equal(state.caPutCalls.length, 2);
    assert.equal(state.caPutCalls[1], '');
    console.log('ok: Settings -> Network rejects private key, saves public CA PEM, and clears CA PEM');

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
