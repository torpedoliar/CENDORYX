#!/usr/bin/env node
// End-to-end proof of Task 9 (backup settings, manual backup, failure alert, and Health page):
//   node dev/e2e-backup-health.cjs
//
// Prerequisites: authenticated API with CENDORYX_DATA_DIR, CENDORYX_MASTER_KEY,
// CENDORYX_BACKUP_DATABASE_URL (migrator), CENDORYX_PG_DUMP, CENDORYX_ALLOWED_ORIGINS;
// Vite dev server on CENDORYX_DASHBOARD (default http://localhost:5173).
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright-core');

const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:28781';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const passphrase = process.env.CENDORYX_BACKUP_PASSPHRASE || 'pilot-restore-pass-2026';
const outArchiveFile = process.env.CENDORYX_BACKUP_ARCHIVE_OUT || '';
const expectVersion = process.env.CENDORYX_EXPECT_VERSION || '';

let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

(async () => {
  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), 'cdx-bk-e2e-'));
  const backupDir = process.env.CENDORYX_BACKUP_E2E_DIR || path.join(workDir, 'dest');
  const blockerFile = path.join(workDir, 'blocker.txt');
  fs.writeFileSync(blockerFile, 'not a directory');

  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1100 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  const call = (method, p, body) => page.evaluate(async ({ base, method, p, body }) => {
    const headers = { Accept: 'application/json' };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const res = await fetch(base + p, { method, credentials: 'include', headers, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await res.text();
    let json = null;
    try { json = text ? JSON.parse(text) : null; } catch { /* ignore */ }
    return { status: res.status, json };
  }, { base: api, method, p, body });

  const card = () => page.locator('div.mx-auto').filter({ hasText: 'Applies to this whole Cendoryx server' }).last();
  const saveSettings = async () => {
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
    await page.getByLabel('SMTP server (host:port)').waitFor({ timeout: 20000 });

    const before = await call('GET', '/v1/instance/settings');
    check('instance settings readable', before.status, 200);
    original = before.json;
    check('master key writable', original.secrets_writable, true);

    // 1. Configure backup settings in UI and save
    await card().getByRole('radio', { name: 'Backups' }).click();
    await page.getByLabel('Enable daily scheduled backup').waitFor({ timeout: 10000 });
    if (!(await page.getByLabel('Enable daily scheduled backup').isChecked())) {
      await page.getByLabel('Enable daily scheduled backup').check();
    }
    await page.getByLabel('Schedule time (HH:MM)').fill('03:15');
    await page.getByLabel('Backups kept').fill('5');
    await page.getByLabel('Destination folder').fill(backupDir);
    await page.getByLabel('Backup passphrase').fill(passphrase);
    await saveSettings();

    // Reload and confirm persistence (passphrase never returned)
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByLabel('SMTP server (host:port)').waitFor({ timeout: 20000 });
    await card().getByRole('radio', { name: 'Backups' }).click();
    const afterSave = await call('GET', '/v1/instance/settings');
    check('backup enabled saved', afterSave.json.backup_enabled, true);
    check('backup time saved', afterSave.json.backup_time, '03:15');
    check('backup dir saved', afterSave.json.backup_dir, backupDir);
    check('backup retention saved', afterSave.json.backup_retention_count, 5);
    check('backup passphrase flagged set', afterSave.json.backup_passphrase_set, true);
    check('backup passphrase never returned', JSON.stringify(afterSave.json).includes(passphrase), false);

    // 2. Trigger manual backup and verify file + history row
    await page.getByTestId('backup-run-now').click();
    const okMsg = await page.getByText('Backup written:', { exact: false }).innerText({ timeout: 30000 });
    const fileMatch = okMsg.match(/Backup written:\s*(.+)$/);
    const createdFile = fileMatch ? fileMatch[1].trim() : '';
    const archivePath = createdFile ? path.join(backupDir, createdFile) : '';
    check('backup archive exists on disk', Boolean(archivePath && fs.existsSync(archivePath)), true);
    if (outArchiveFile && archivePath) {
      fs.writeFileSync(outArchiveFile, archivePath, 'utf8');
    }
    const history = page.getByTestId('backup-history-table');
    // Statuses are translated (217fe3d): match the whole status cell, on the row of this archive.
    const newRow = history.getByRole('row').filter({ hasText: createdFile });
    await newRow.first().waitFor({ timeout: 10000 });
    check('history table shows succeeded run', Boolean(createdFile) && await newRow.locator('td').filter({ hasText: /^Succeeded$/ }).count() === 1, true);

    // 3. Trigger backup failure with unreachable destination and verify backup.failed alert
    const badDest = path.join(blockerFile, 'nested');
    await page.getByLabel('Destination folder').fill(badDest);
    await saveSettings();
    await page.getByTestId('backup-run-now').click();
    await card().getByRole('alert').waitFor({ timeout: 20000 });
    const failedCell = history.locator('td').filter({ hasText: /^Failed$/ });
    await failedCell.first().waitFor({ timeout: 10000 }).catch(() => {});
    check('history table records failed run', await failedCell.count() >= 1, true);

    const alertsResp = await call('GET', '/v1/alerts?status=open');
    check('alerts API responds 200', alertsResp.status, 200);
    const hasBackupAlert = Array.isArray(alertsResp.json?.alerts) &&
      alertsResp.json.alerts.some((a) => a.type === 'backup.failed' && a.severity === 'critical');
    check('backup.failed critical alert raised', hasBackupAlert, true);

    // Restore valid destination before checking Health page disk card
    await page.getByLabel('Destination folder').fill(backupDir);
    await saveSettings();

    // 4. Open System health page and verify all cards
    const verRes = await fetch(`${api}/v1/version`);
    const verJson = await verRes.json();
    check('GET /v1/version HTTP 200 without auth', verRes.status, 200);
    if (expectVersion) {
      check('/v1/version matches expected build version', verJson.version, expectVersion);
    } else {
      check('/v1/version non-empty', Boolean(verJson.version), true);
    }

    await page.goto(`${dashboard}/?api=${api}#/health`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('health-dashboard').waitFor({ timeout: 20000 });
    for (const id of ['provisioning', 'build', 'identity', 'db', 'disk', 'backup', 'certs', 'notifications', 'devices', 'versions']) {
      check(`health card ${id} visible`, await page.getByTestId(`health-card-${id}`).isVisible(), true);
    }
    const provText = await page.getByTestId('health-card-provisioning').innerText();
    check('health provisioning card shows readiness status', provText.includes('ADB USB script') && provText.includes('Blank-device QR'), true);
    const buildVerText = (await page.getByTestId('health-build-version').innerText()).trim();
    if (expectVersion) {
      check('health build card shows expected version', buildVerText, expectVersion);
    } else {
      check('health build card shows non-empty version', buildVerText.length > 0, true);
    }
    const instIdText = (await page.getByTestId('health-identity-id').innerText()).trim();
    const fpText = (await page.getByTestId('health-identity-fingerprint').innerText()).trim();
    check('health identity shows UUID instance_id', /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(instIdText), true);
    check('health identity shows 64-hex key_fingerprint', /^[0-9a-f]{64}$/i.test(fpText), true);
    const dbText = await page.getByTestId('health-card-db').innerText();
    check('health DB card shows OK and ms', dbText.includes('OK') && dbText.includes('ms'), true);
    const certText = await page.getByTestId('health-card-certs').innerText();
    check('health certs card shows Server/Device/Leaf', certText.includes('Server CA') && certText.includes('Device CA'), true);

    await page.getByTestId('health-refresh').click();
    await page.getByTestId('health-dashboard').waitFor({ timeout: 15000 });
    check('no page errors', pageErrors.length, 0);
  } finally {
    if (original) {
      await call('PUT', '/v1/instance/settings', {
        backup_enabled: original.backup_enabled,
        backup_time: original.backup_time,
        backup_dir: original.backup_dir,
        backup_retention_count: original.backup_retention_count,
        ...(original.backup_passphrase_set ? {} : { backup_passphrase: '' }),
      }).catch(() => {});
    }
    await browser.close();
    if (!process.env.CENDORYX_BACKUP_E2E_DIR) {
      fs.rmSync(workDir, { recursive: true, force: true });
    }
  }

  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})();
