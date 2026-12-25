#!/usr/bin/env node
// Self-contained Playwright E2E harness for P8 (Windows enrollment tab in LiveEnrollmentPanel):
//   1. Windows readiness stays active even when agent_apk_url / APK checksum is empty.
//   2. Fail-closed blocking when agent_public_url is localhost or has_spki_pins is false (with /settings link).
//   3. Issuing token sends { group_id, ttl_seconds, max_uses: 1 } with 1h/24h/7d options and no Wi-Fi fields.
//   4. Rendered command installs cendoryx-agent-<version>-x64.msi with msiexec /qn (no token/pin) and
//      cendoryx-agent-windows.exe enroll -server ... -token ... -pin ..., plus PowerShell quoting/validation checks.
//   5. Copy button, .ps1 download (#Requires -RunAsAdministrator, msiexec $LASTEXITCODE 0/3010 check),
//      delete-.ps1 warning, and MSI unsigned blocker banner visibility.
//   6. Revoke token button calls POST /v1/enrollment-tokens/{id}/revoke.
//   7. Raw token is never written to localStorage, sessionStorage, or URL.
//
// Usage (from web/, after `pnpm build`):
//   node dev/e2e-windows-enrollment.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const ts = require('typescript');
const { chromium } = require('playwright-core');

const distDir = path.resolve(__dirname, '..', 'dist');
// The msiexec step, after the command has picked the released MSI in the current folder.
const MSI_RUN = 'msiexec /i $msi.FullName /qn | Out-Null';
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

function loadWindowsEnrollmentLib() {
  const filePath = path.resolve(__dirname, '..', 'src', 'lib', 'windowsEnrollment.ts');
  const source = fs.readFileSync(filePath, 'utf8');
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
    fileName: filePath,
  });
  const mod = { exports: {} };
  new Function('module', 'exports', 'Buffer', outputText)(mod, mod.exports, Buffer);
  return mod.exports;
}

function runHelperSecurityChecks() {
  const lib = loadWindowsEnrollmentLib();
  const pinA = Buffer.alloc(32, 0x11).toString('base64');
  const pinB = Buffer.alloc(32, 0x22).toString('base64');

  // 1. PowerShell single-quote escaping: neutralizes ', curly quotes, $(...), $var, backticks, ;
  assert.equal(lib.psSingleQuote("abc'def"), "'abc''def'");
  assert.equal(lib.psSingleQuote("a\u2018b\u2019c"), "'a\u2018\u2018b\u2019\u2019c'");
  assert.equal(lib.psSingleQuote("$(calc.exe);$env:TEMP`id"), "'$(calc.exe);$env:TEMP`id'");
  assert.throws(() => lib.psSingleQuote("line1\nline2"), /control or line-break/i);
  assert.throws(() => lib.psSingleQuote("bad\rarg"), /control or line-break/i);

  // 2. Readiness ignores APK-only gaps when agent_public_url & has_spki_pins are valid.
  const apkMissingReady = lib.evaluateWindowsReadiness({
    ready_for_adb_script: false,
    ready_for_blank_qr: false,
    agent_public_url: 'https://mdm.example:8443',
    agent_apk_url: '',
    agent_apk_version: '',
    agent_apk_sha256: '',
    has_spki_pins: true,
    issues: [
      { code: 'agent_apk_url_missing', field: 'agent_apk', message: 'missing' },
      { code: 'agent_apk_signature_checksum_missing', field: 'agent_apk', message: 'missing' },
    ],
  });
  assert.equal(apkMissingReady.ready, true);
  assert.equal(apkMissingReady.issues.length, 0);

  // 3. Readiness fails closed on localhost or missing pins.
  assert.equal(lib.evaluateWindowsReadiness({
    ready_for_adb_script: false,
    ready_for_blank_qr: false,
    agent_public_url: 'https://localhost:8443',
    agent_apk_url: '',
    agent_apk_version: '',
    agent_apk_sha256: '',
    has_spki_pins: true,
    issues: [],
  }).ready, false);
  assert.equal(lib.evaluateWindowsReadiness({
    ready_for_adb_script: false,
    ready_for_blank_qr: false,
    agent_public_url: 'https://mdm.example:8443',
    agent_apk_url: '',
    agent_apk_version: '',
    agent_apk_sha256: '',
    has_spki_pins: false,
    issues: [],
  }).ready, false);

  // 4. Command builder validates server_address, token, pins and never emits insecure flags.
  assert.throws(() => lib.buildWindowsEnrollCommands({
    server_address: 'http://mdm.example:8443',
    token: 'CDX-VALID-1',
    server_spki_pins: [pinA],
  }), /https/i);
  assert.throws(() => lib.buildWindowsEnrollCommands({
    server_address: 'https://mdm.example:8443',
    token: "bad'; calc.exe; '",
    server_spki_pins: [pinA],
  }), /disallowed/i);
  assert.throws(() => lib.buildWindowsEnrollCommands({
    server_address: 'https://mdm.example:8443',
    token: 'CDX-VALID-1',
    server_spki_pins: [],
  }), /server_spki_pins/i);

  const cmds = lib.buildWindowsEnrollCommands({
    server_address: 'https://mdm.example:8443',
    token: 'CDX-VALID-1',
    server_spki_pins: [pinA, pinB],
  });
  assert.ok(cmds.installCommand.startsWith('$msi = Get-ChildItem .\\cendoryx-agent-*-x64.msi |'));
  assert.ok(cmds.installCommand.endsWith(MSI_RUN));
  // Only released names are candidates: anything else in the folder would break [version].
  const released = new RegExp(cmds.installCommand.match(/-match '([^']+)'/)?.[1] ?? '.', 'i');
  assert.ok(released.test('cendoryx-agent-0.4.0-x64.msi'));
  for (const other of ['cendoryx-agent-backup-x64.msi', 'cendoryx-agent-0.4.0-rc1-x64.msi', 'cendoryx-agent-4-x64.msi', 'cendoryx-agent-0.4.0-copy-x64.msi']) {
    assert.ok(!released.test(other), other);
  }
  assert.ok(cmds.combinedCommand.startsWith(`${cmds.installCommand}\n`), 'combinedCommand must wait for msiexec before enroll');
  assert.ok(!cmds.installCommand.includes('CDX-VALID-1'));
  assert.ok(!cmds.installCommand.includes(pinA));
  assert.ok(cmds.enrollCommand.includes(`-pin '${pinA},${pinB}'`));
  assert.ok(!cmds.enrollCommand.includes('-allow-insecure-http'));
  assert.ok(!cmds.enrollCommand.includes('-system-trust'));
  const script = lib.buildWindowsEnrollScript({
    id: 'a1b2c3d4-0000-4000-8000-000000000601',
    server_address: 'https://mdm.example:8443',
    token: 'CDX-VALID-1',
    server_spki_pins: [pinA, pinB],
  });
  assert.ok(script.content.includes(MSI_RUN));
  console.log('ok: windowsEnrollment.ts quoting, readiness, and validation helper checks passed');
}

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
  runHelperSecurityChecks();
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  const { server, url: dashboard } = await startStaticServer(distDir);
  const browser = await chromium.launch({ channel: 'chrome', headless: true });

  const group1 = '00000000-0000-4000-8000-000000000031';
  const group2 = '00000000-0000-4000-8000-000000000032';
  const tokenId = 'a1b2c3d4-0000-4000-8000-000000000601';
  const tokenId2 = 'b2c3d4e5-0000-4000-8000-000000000603';
  const tokenId3 = 'c3d4e5f6-0000-4000-8000-000000000604';
  const tokenId4 = 'd4e5f6a7-0000-4000-8000-000000000605';
  const unsafeTokenId = 'deadbeef-0000-4000-8000-000000000602';
  const rawToken = 'cdx-test-win-token-01';
  const rawToken2 = 'cdx-test-win-token-02';
  const rawToken3 = 'cdx-test-win-token-03';
  const rawToken4 = 'cdx-test-win-token-04';
  const pin1 = Buffer.alloc(32, 0x41).toString('base64');
  const pin2 = Buffer.alloc(32, 0x42).toString('base64');

  const state = {
    configMode: 'ready_no_apk', // 'ready_no_apk' | 'localhost' | 'no_pins'
    issuePayloads: [],
    revokeCalls: [],
    tokens: [],
    injectUnsafeTokenOnce: false,
    issueSeq: 0,
  };

  function currentConfig() {
    if (state.configMode === 'localhost') {
      return {
        ready_for_adb_script: false,
        ready_for_blank_qr: false,
        agent_public_url: 'https://localhost:8443',
        agent_apk_url: '',
        agent_apk_version: '',
        agent_apk_sha256: '',
        has_spki_pins: true,
        issues: [
          { code: 'agent_public_url_localhost', field: 'agent_host', message: 'localhost' },
          { code: 'agent_apk_url_missing', field: 'agent_apk', message: 'apk missing' },
        ],
      };
    }
    if (state.configMode === 'no_pins') {
      return {
        ready_for_adb_script: false,
        ready_for_blank_qr: false,
        agent_public_url: 'https://mdm.example:8443',
        agent_apk_url: '',
        agent_apk_version: '',
        agent_apk_sha256: '',
        has_spki_pins: false,
        issues: [
          { code: 'spki_pins_missing', field: 'spki_pins', message: 'pins missing' },
        ],
      };
    }
    // Windows ready even though Android APK is completely absent!
    return {
      ready_for_adb_script: false,
      ready_for_blank_qr: false,
      agent_public_url: 'https://mdm.example:8443',
      agent_apk_url: '',
      agent_apk_version: '',
      agent_apk_sha256: '',
      has_spki_pins: true,
      issues: [
        { code: 'agent_apk_url_missing', field: 'agent_apk', message: 'apk missing' },
        { code: 'agent_apk_signature_checksum_missing', field: 'agent_apk', message: 'sig missing' },
      ],
    };
  }

  try {
    const context = await browser.newContext({ acceptDownloads: true, viewport: { width: 1440, height: 1000 } });
    const page = await context.newPage();
    await page.addInitScript(() => {
      localStorage.setItem('cendoryx.lang', 'en');
      window.__copiedTexts = [];
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: {
          writeText: async (text) => {
            window.__copiedTexts.push(String(text));
          },
        },
      });
    });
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
            expires_at: '2026-12-06T00:00:00Z',
          },
        });
      }
      // Without a readable license the page is read-only and offers no issue card.
      if (p === '/v1/license' && m === 'GET') {
        return route.fulfill({ json: { configured: false, state: 'unlicensed', devices_used: 0 } });
      }
      if (p === '/v1/groups' && m === 'GET') {
        return route.fulfill({
          json: {
            groups: [
              { id: group1, site_id: '00000000-0000-0000-0000-000000000021', name: 'Office Laptops', device_mode: 'dedicated' },
              { id: group2, site_id: '00000000-0000-0000-0000-000000000021', name: 'Warehouse PCs', device_mode: 'dedicated' },
            ],
            next_page_token: '',
          },
        });
      }
      if (p === '/v1/enrollment/config' && m === 'GET') {
        return route.fulfill({ json: currentConfig() });
      }
      if (p === '/v1/enrollment-tokens' && m === 'GET') {
        return route.fulfill({ json: { tokens: state.tokens, next_page_token: '' } });
      }
      if (p === '/v1/enrollment-tokens' && m === 'POST') {
        const body = req.postDataJSON();
        state.issuePayloads.push(body);
        if (state.injectUnsafeTokenOnce) {
          state.injectUnsafeTokenOnce = false;
          const unsafeTok = {
            id: unsafeTokenId,
            group_id: body.group_id,
            server_address: 'https://mdm.example:8443',
            status: 'active',
            expires_at: '2026-12-06T00:00:00Z',
            max_uses: body.max_uses,
            uses_count: 0,
            created_at: '2026-12-05T00:00:00Z',
          };
          state.tokens = [unsafeTok, ...state.tokens];
          return route.fulfill({
            status: 201,
            json: {
              ...unsafeTok,
              token: "unsafe'; Start-Process calc #",
              server_spki_pins: [pin1],
            },
          });
        }
        state.issueSeq += 1;
        const issuedIds = [tokenId, tokenId2, tokenId3, tokenId4];
        const issuedSecrets = [rawToken, rawToken2, rawToken3, rawToken4];
        const issuedId = issuedIds[state.issueSeq - 1] || `e5f6a7b8-0000-4000-8000-00000000060${state.issueSeq + 1}`;
        const issuedSecret = issuedSecrets[state.issueSeq - 1] || `cdx-test-win-token-0${state.issueSeq}`;
        const tok = {
          id: issuedId,
          group_id: body.group_id,
          server_address: 'https://mdm.example:8443',
          status: 'active',
          expires_at: '2026-12-06T00:00:00Z',
          max_uses: body.max_uses,
          uses_count: 0,
          created_at: '2026-12-05T00:00:00Z',
        };
        state.tokens = [tok, ...state.tokens];
        return route.fulfill({
          status: 201,
          json: {
            ...tok,
            token: issuedSecret,
            server_spki_pins: [pin1, pin2],
          },
        });
      }
      const revokeMatch = p.match(/^\/v1\/enrollment-tokens\/([^/]+)\/revoke$/);
      if (revokeMatch && m === 'POST') {
        const revId = revokeMatch[1];
        state.revokeCalls.push(revId);
        state.tokens = state.tokens.map((t) => (t.id === revId ? { ...t, status: 'revoked' } : t));
        const existing = state.tokens.find((t) => t.id === revId);
        return route.fulfill({
          json: {
            id: revId,
            group_id: existing ? existing.group_id : group2,
            server_address: 'https://mdm.example:8443',
            status: 'revoked',
            expires_at: '2026-12-06T00:00:00Z',
            max_uses: 1,
            uses_count: 0,
            created_at: '2026-12-05T00:00:00Z',
          },
        });
      }
      return route.fulfill({ status: 404, json: { status: 'not_found', reason: `unhandled stub ${m} ${p}` } });
    });

    // Helper: assert raw token is absent from storage and URL.
    async function assertNoTokenInStorageOrUrl(secret) {
      const leak = await page.evaluate((tok) => {
        const ls = Object.entries(localStorage).map(([k, v]) => `${k}=${v}`).join('\n');
        const ss = Object.entries(sessionStorage).map(([k, v]) => `${k}=${v}`).join('\n');
        return {
          inLocalStorage: ls.includes(tok),
          inSessionStorage: ss.includes(tok),
          inUrl: window.location.href.includes(tok),
        };
      }, secret);
      assert.deepEqual(leak, { inLocalStorage: false, inSessionStorage: false, inUrl: false });
    }

    async function openWindowsPanel() {
      await page.getByTestId('enroll-advanced-from-start').locator('summary').first().click();
      await page.getByRole('radio', { name: 'Windows', exact: true }).click();
    }

    // 1. Fail-closed check: localhost URL blocks issuance and shows link to /settings.
    state.configMode = 'localhost';
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/enrollment`, { waitUntil: 'domcontentloaded' });
    await openWindowsPanel();
    await page.getByTestId('windows-enrollment-tab').waitFor({ timeout: 15000 });
    await page.getByTestId('windows-msi-blocker-banner').waitFor({ timeout: 10000 });
    const localhostBanner = page.getByTestId('windows-readiness-banner');
    await localhostBanner.waitFor({ timeout: 10000 });
    assert.ok(await localhostBanner.locator('a[href*="settings"]').count() >= 1, 'missing /settings link in readiness banner');
    assert.equal(await page.getByTestId('windows-issue-button').isDisabled(), true);
    console.log('ok: localhost agent_public_url blocks Windows token issuance and links to /settings');

    // 2. Fail-closed check: missing SPKI pins blocks issuance and shows link to /settings.
    state.configMode = 'no_pins';
    await page.reload({ waitUntil: 'domcontentloaded' });
    await openWindowsPanel();
    const noPinsBanner = page.getByTestId('windows-readiness-banner');
    await noPinsBanner.waitFor({ timeout: 10000 });
    assert.match(await noPinsBanner.innerText(), /certificate fingerprint/i);
    assert.ok(await noPinsBanner.locator('a[href*="settings"]').count() >= 1);
    assert.equal(await page.getByTestId('windows-issue-button').isDisabled(), true);
    console.log('ok: missing SPKI pins blocks Windows token issuance');

    // 3. Ready even when Android APK URL & checksum are completely empty.
    state.configMode = 'ready_no_apk';
    await page.reload({ waitUntil: 'domcontentloaded' });
    await openWindowsPanel();
    await page.locator('[data-testid="windows-issue-button"]:not([disabled])').waitFor({ timeout: 10000 });
    assert.equal(await page.getByTestId('windows-readiness-banner').count(), 0);
    assert.equal(await page.getByTestId('windows-issue-button').isDisabled(), false);
    console.log('ok: Windows readiness remains active when Android APK URL and checksum are empty');

    // Verify MSI unsigned blocker banner text.
    const msiBannerText = await page.getByTestId('windows-msi-blocker-banner').innerText();
    assert.match(msiBannerText, /cendoryx-agent-<vers(ion|i)>-x64\.msi/);
    assert.match(msiBannerText, /unsigned/i);
    assert.match(msiBannerText, /working directory/i);

    // 4. Fail-closed check when API returns unsafe/injected token string; inline revoke button remains visible & usable.
    state.injectUnsafeTokenOnce = true;
    await page.getByTestId('windows-issue-button').click();
    await page.getByTestId('windows-payload-error').waitFor({ timeout: 10000 });
    assert.equal(await page.getByTestId('windows-enroll-commands').count(), 0);
    assert.equal(await page.getByTestId('windows-issued-id').innerText(), unsafeTokenId);
    assert.equal(await page.getByTestId('windows-revoke-token').isVisible(), true);
    assert.equal(await page.getByTestId('windows-revoke-token').isDisabled(), false);
    await page.getByTestId('windows-revoke-token').click();
    await page.getByTestId('windows-revoked-notice').waitFor({ timeout: 10000 });
    assert.deepEqual(state.revokeCalls, [unsafeTokenId]);
    console.log('ok: unsafe server token payload fails closed while inline revoke remains available');

    // 5. Issue real Windows token with selected group & TTL (default 1h -> select 24h -> 7d -> 24h), no Wi-Fi fields.
    const ttlSelect = page.getByTestId('windows-ttl-select');
    assert.equal(await ttlSelect.inputValue(), '3600');
    const ttlOptions = await ttlSelect.locator('option').evaluateAll((els) => els.map((e) => e.value));
    assert.deepEqual(ttlOptions, ['3600', '86400', '604800']);

    await page.getByTestId('windows-group-select').selectOption(group2);
    await ttlSelect.selectOption('86400');
    await page.getByTestId('windows-issue-button').click();

    await page.getByTestId('windows-enroll-commands').waitFor({ timeout: 10000 });
    const sent = state.issuePayloads[state.issuePayloads.length - 1];
    assert.deepEqual(sent, { group_id: group2, ttl_seconds: 86400, max_uses: 1 });
    assert.equal('wifi_ssid' in sent, false);
    assert.equal('wifi_password' in sent, false);
    console.log('ok: Windows token issuance sends max_uses=1, selected group/TTL, and no Wi-Fi fields');

    // 6. Verify rendered commands & flags (including waiting on msiexec via | Out-Null).
    const cmdText = await page.getByTestId('windows-enroll-commands').innerText();
    const lines = cmdText.split(/\r?\n/).map((l) => l.trim()).filter(Boolean);
    assert.ok(lines[0].endsWith(MSI_RUN));
    assert.ok(!lines[0].includes(rawToken) && !lines[0].includes(pin1), 'msiexec line must not include token or pin');
    assert.ok(lines[1].includes('& "C:\\Program Files\\Cendoryx Agent\\cendoryx-agent-windows.exe" enroll'));
    assert.ok(lines[1].includes(`-server 'https://mdm.example:8443'`));
    assert.ok(lines[1].includes(`-token '${rawToken}'`));
    assert.ok(lines[1].includes(`-pin '${pin1},${pin2}'`));
    assert.ok(!cmdText.includes('-allow-insecure-http'));
    assert.ok(!cmdText.includes('-system-trust'));
    console.log('ok: rendered PowerShell commands match agent-windows CLI & pinned TLS rules');

    // 7. Copy button copies the command, Download .ps1 emits valid script, delete warning visible.
    await page.getByTestId('windows-copy-commands').click();
    const copied = await page.evaluate(() => window.__copiedTexts);
    assert.equal(copied.length, 1);
    assert.ok(copied[0].includes(MSI_RUN));
    assert.ok(copied[0].includes(`-token '${rawToken}'`));

    const [download] = await Promise.all([
      page.waitForEvent('download'),
      page.getByTestId('windows-download-ps1').click(),
    ]);
    assert.equal(download.suggestedFilename(), 'enroll-windows-a1b2c3d4.ps1');
    const ps1 = await readDownloadText(download);
    assert.ok(ps1.startsWith('#Requires -RunAsAdministrator'));
    assert.ok(ps1.includes(MSI_RUN));
    assert.ok(ps1.includes('$LASTEXITCODE -ne 0 -and $LASTEXITCODE -ne 3010'));
    assert.ok(ps1.includes(`-server 'https://mdm.example:8443' -token '${rawToken}' -pin '${pin1},${pin2}'`));
    assert.ok(!ps1.includes('-allow-insecure-http') && !ps1.includes('-system-trust'));

    const delWarn = await page.getByTestId('windows-ps1-delete-warning').innerText();
    assert.match(delWarn, /enroll-windows-a1b2c3d4\.ps1/);
    assert.match(delWarn, /delete/i);
    console.log('ok: copy button, .ps1 download, and delete-after-enrollment warning verified');

    // 8. Check no raw token persisted in storage or URL before revoke.
    await assertNoTokenInStorageOrUrl(rawToken);

    // 9a. Revoking the same token from the left-hand token table updates the Windows card status & actions.
    const tokenRow = page.locator('table tbody tr', { hasText: 'a1b2c3d4' }).first();
    await tokenRow.getByRole('button', { name: 'Revoke' }).click();
    const confirmInput = page.locator('table tbody input').first();
    await confirmInput.fill('a1b2c3d4');
    await page.locator('table tbody tr').filter({ hasText: 'Type a1b2c3d4' }).getByRole('button', { name: 'Revoke' }).click();
    await page.getByTestId('windows-revoked-notice').waitFor({ timeout: 10000 });
    assert.ok(state.revokeCalls.includes(tokenId), 'Table revoke must call API for tokenId');
    assert.equal(await page.getByTestId('windows-copy-commands').isDisabled(), true);
    assert.equal(await page.getByTestId('windows-download-ps1').isDisabled(), true);
    assert.equal(await page.getByTestId('windows-revoke-token').isDisabled(), true);
    await assertNoTokenInStorageOrUrl(rawToken);
    console.log('ok: revoking token from token table updates Windows card status and disables actions');

    // 9b. Issue a second token and test inline Revoke token button calls POST /v1/enrollment-tokens/{id}/revoke.
    await page.getByTestId('windows-issue-button').click();
    await page.locator('[data-testid="windows-copy-commands"]:not([disabled])').waitFor({ timeout: 10000 });
    await page.getByTestId('windows-revoke-token').click();
    await page.getByTestId('windows-revoked-notice').waitFor({ timeout: 10000 });
    assert.match(await page.getByTestId('windows-revoked-notice').innerText(), /revoked/i);
    assert.ok(state.revokeCalls.includes(tokenId2), 'Inline revoke button must call API for tokenId2');
    assert.equal(await page.getByTestId('windows-copy-commands').isDisabled(), true);
    assert.equal(await page.getByTestId('windows-download-ps1').isDisabled(), true);
    assert.equal(await page.getByTestId('windows-revoke-token').isDisabled(), true);
    await assertNoTokenInStorageOrUrl(rawToken2);
    console.log('ok: Revoke token button calls API and disables active actions');

    // 9c. Exhausted token status displays exhausted copy (EN + ID) instead of revoked copy.
    await page.getByTestId('windows-issue-button').click();
    await page.locator('[data-testid="windows-copy-commands"]:not([disabled])').waitFor({ timeout: 10000 });
    assert.equal(await page.getByTestId('windows-issued-id').innerText(), tokenId3);
    state.tokens = state.tokens.map((t) => (t.id === tokenId3 ? { ...t, status: 'exhausted', uses_count: 1 } : t));
    await page.getByRole('button', { name: 'Reload' }).click();
    await page.getByTestId('windows-status-notice').waitFor({ timeout: 10000 });
    const exhaustedEn = await page.getByTestId('windows-status-notice').innerText();
    assert.match(exhaustedEn, /used up/i);
    assert.doesNotMatch(exhaustedEn, /revoked/i);
    assert.equal(await page.getByTestId('windows-copy-commands').isDisabled(), true);
    assert.equal(await page.getByTestId('windows-download-ps1').isDisabled(), true);
    await page.getByRole('button', { name: 'Preferences' }).click();
    await page.getByRole('radio', { name: 'Indonesia', exact: true }).click();
    await page.keyboard.press('Escape');
    const exhaustedId = await page.getByTestId('windows-status-notice').innerText();
    assert.match(exhaustedId, /habis dipakai/i);
    assert.doesNotMatch(exhaustedId, /dicabut/i);
    console.log('ok: exhausted token status displays localized exhausted notice (EN + ID)');

    // 9d. Expired token status displays expired copy (ID + EN) instead of revoked copy.
    await page.getByTestId('windows-issue-button').click();
    await page.locator('[data-testid="windows-copy-commands"]:not([disabled])').waitFor({ timeout: 10000 });
    assert.equal(await page.getByTestId('windows-issued-id').innerText(), tokenId4);
    state.tokens = state.tokens.map((t) => (t.id === tokenId4 ? { ...t, status: 'expired' } : t));
    await page.getByRole('button', { name: 'Muat ulang' }).click();
    await page.getByTestId('windows-status-notice').waitFor({ timeout: 10000 });
    const expiredId = await page.getByTestId('windows-status-notice').innerText();
    assert.match(expiredId, /kedaluwarsa/i);
    assert.doesNotMatch(expiredId, /dicabut/i);
    await page.getByRole('button', { name: 'Preferensi' }).click();
    await page.getByRole('radio', { name: 'English', exact: true }).click();
    await page.keyboard.press('Escape');
    const expiredEn = await page.getByTestId('windows-status-notice').innerText();
    assert.match(expiredEn, /expired/i);
    assert.doesNotMatch(expiredEn, /revoked/i);
    assert.equal(await page.getByTestId('windows-copy-commands').isDisabled(), true);
    assert.equal(await page.getByTestId('windows-download-ps1').isDisabled(), true);
    console.log('ok: expired token status displays localized expired notice (ID + EN)');

    // 10. Reload discards ephemeral token completely.
    await page.reload({ waitUntil: 'domcontentloaded' });
    await openWindowsPanel();
    assert.equal(await page.getByTestId('windows-issued-card').count(), 0);
    await assertNoTokenInStorageOrUrl(rawToken);
    console.log('ok: reload discards ephemeral token and nothing leaks to storage or URL');

    assert.deepEqual(pageErrors, []);
    console.log('windows-enrollment e2e: all checks passed');
  } finally {
    await browser.close();
    server.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
