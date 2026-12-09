// Run from repo root: node web/dev/license-console-smoke.cjs
const { chromium } = require('playwright-core');
const assert = require('node:assert/strict');
const path = require('node:path');
const ui = path.resolve(__dirname, '../../server/internal/licenseserver/ui');

(async () => {
  const browser = await chromium.launch({ channel: 'chrome' });
  try {
    const page = await browser.newPage({ viewport: { width: 390, height: 850 } });
    let role = 'owner', customers = [], fail = false, offlinePosts = 0, reject = false;
    let keysList = [
      { key_id: 'k1', public_key: 'PUB_K1', active: true, state: 'active', created_at: '2026-11-23T10:00:00Z' },
      { key_id: 'k2', public_key: 'PUB_K2', active: false, state: 'staged', min_mdm_version: '0.3.0', created_at: '2026-11-24T10:00:00Z' }
    ];
    let lastRotatePayload = null;
    const fleetNotReady409 = {
      status: 'fleet_not_ready',
      message: 'installation fleet is not ready for authority key activation; distribute embedded keys or pass force=true with force_reason',
      counts: { total_evaluated: 4, ready: 1, not_trusted: 1, n_minus_1_or_stale: 1, offline_unverified: 1 },
      blockers: [
        { id: 'inst-1', name: 'MDM Alpha', bucket: 'not_trusted', reason: 'target authority key k2 is not in trusted_key_ids' },
        { id: 'inst-2', name: 'MDM Beta', bucket: 'n_minus_1_or_stale', reason: 'N-1 MDM binary (no signed trust capabilities reported)' },
        { id: 'inst-3', name: 'MDM Airgap', bucket: 'offline_unverified', reason: 'no online check-in recorded (offline/air-gapped)' }
      ],
      readiness: {
        key_id: 'k2',
        state: 'staged',
        ready_to_activate: false,
        counts: { total_evaluated: 4, ready: 1, not_trusted: 1, n_minus_1_or_stale: 1, offline_unverified: 1 },
        blockers: [
          { id: 'inst-1', name: 'MDM Alpha', bucket: 'not_trusted', reason: 'target authority key k2 is not in trusted_key_ids' },
          { id: 'inst-2', name: 'MDM Beta', bucket: 'n_minus_1_or_stale', reason: 'N-1 MDM binary (no signed trust capabilities reported)' },
          { id: 'inst-3', name: 'MDM Airgap', bucket: 'offline_unverified', reason: 'no online check-in recorded (offline/air-gapped)' }
        ]
      }
    };
    const errors = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await page.route('http://license.test/**', async (route) => {
      const url = new URL(route.request().url()).pathname;
      if (url === '/' || url.startsWith('/assets/')) return route.fulfill({ path: path.join(ui, path.basename(url) || 'index.html') });
      if (url === '/v1/customers' && fail) return route.fulfill({ status: 503, json: {} });
      if (route.request().method() === 'POST' && url === '/v1/offline/sign') {
        offlinePosts++;
        return route.fulfill(reject ? { status: 422, json: { reason: 'Permintaan ditolak' } } : { json: { license: { license: {}, signature: 'fixture' } } });
      }
      if (route.request().method() === 'POST' && url === '/v1/activation-codes') return route.fulfill({ json: { code: 'FIXTURE-CODE' } });
      if (url === '/v1/authority-keys') return route.fulfill({ json: { keys: keysList, active_key_id: 'k1', embedded_license_keys: 'k1:PUB_K1,k2:PUB_K2' } });
      if (url === '/v1/authority-keys/k2/readiness') return route.fulfill({ json: fleetNotReady409.readiness });
      if (route.request().method() === 'POST' && url === '/v1/authority-keys/k2/activate') {
        const body = route.request().postDataJSON();
        if (!body || !body.force) return route.fulfill({ status: 409, json: fleetNotReady409 });
        return route.fulfill({ json: { key: keysList[1], active_key_id: 'k2', readiness: fleetNotReady409.readiness } });
      }
      if (route.request().method() === 'POST' && url === '/v1/authority-keys/rotate') {
        const body = route.request().postDataJSON();
        lastRotatePayload = body;
        if (!body || !body.force) return route.fulfill({ status: 409, json: { ...fleetNotReady409, readiness: { ...fleetNotReady409.readiness, key_id: 'k3' } } });
        return route.fulfill({ status: 201, json: { key_id: 'k3', state: 'active', active: true, readiness: { ...fleetNotReady409.readiness, key_id: 'k3' } } });
      }
      return route.fulfill({ json: url === '/v1/auth/me' ? { operator: { role, email: 'test@example.test', totp_enabled: true } } : url === '/v1/customers' ? { customers } : {} });
    });
    await page.goto('http://license.test/');
    await page.getByRole('heading', { name: 'Ringkasan' }).waitFor({ timeout: 3000 });
    await page.getByRole('button', { name: 'Tambah pelanggan', exact: true }).waitFor();
    fail = true;
    await page.reload();
    await page.getByRole('status').filter({ hasText: 'Data konsol gagal dimuat.' }).waitFor();
    fail = false;
    customers = [{ id: 'test', name: 'Uji', active: true }];
    await page.reload();
    const issue = page.getByRole('button', { name: 'Terbitkan Lisensi', exact: true });
    await issue.focus();
    await page.keyboard.press('Enter');
    await page.getByRole('button', { name: 'Kode aktivasi', exact: true }).click();
    await page.getByRole('button', { name: 'Buat Kode Aktivasi', exact: true }).click();
    await page.getByText('FIXTURE-CODE').waitFor();
    await page.getByRole('button', { name: 'Pilih metode' }).click();
    assert.equal(await page.locator('#generated-code').textContent(), '');
    await page.getByRole('button', { name: 'File offline', exact: true }).click();
    const upload = page.locator('#offline-req-file');
    const submit = page.locator('#offline-form button[type=submit]');
    await upload.setInputFiles({ name: 'request.json', mimeType: 'application/json', buffer: Buffer.from('{') });
    await submit.click();
    await page.getByRole('alert').getByText(/JSON/).waitFor();
    assert.equal(offlinePosts, 0);
    await upload.setInputFiles({ name: 'request.json', mimeType: 'application/json', buffer: Buffer.from('{"instance_id":"fixture"}') });
    reject = true;
    await submit.click();
    await page.getByText('Permintaan ditolak').waitFor();
    assert.equal(await page.locator('#offline-result').isVisible(), false);
    reject = false;
    await submit.click();
    const downloadButton = page.getByRole('button', { name: 'Unduh lisensi', exact: true });
    await downloadButton.waitFor();
    const [download] = await Promise.all([page.waitForEvent('download'), downloadButton.click()]);
    assert.equal(download.suggestedFilename(), 'cendoryx-license.json');
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);

    // Keys tab: verify 409 fleet_not_ready preserves readiness payload and displays all buckets
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.locator('button.tab[data-tab="keys"]').click();
    await page.locator('#keys-table tbody tr').first().waitFor();
    await page.locator('#keys-table tbody tr', { hasText: 'k2' }).getByRole('button', { name: 'Aktifkan', exact: true }).click();
    await page.locator('#key-action-form').waitFor({ state: 'visible' });
    await page.locator('#key-readiness-panel').waitFor({ state: 'visible' });
    // Clear readiness panel first to prove the 409 response itself populates the buckets
    await page.evaluate(() => {
      document.getElementById('key-readiness-panel').classList.add('hidden');
      document.getElementById('key-readiness-counts').textContent = '';
      document.getElementById('key-readiness-blockers').innerHTML = '';
    });
    await page.locator('#key-action-password').fill('owner-pass-1');
    await page.locator('#key-action-totp').fill('123456');
    await page.locator('#key-action-submit').click();
    await page.locator('#global-alert').waitFor({ state: 'visible' });
    await page.locator('#key-readiness-panel').waitFor({ state: 'visible' });
    const actAlert = await page.locator('#global-alert').innerText();
    assert.match(actAlert, /fleet is not ready/i);
    const countsText = await page.locator('#key-readiness-counts').innerText();
    assert.match(countsText, /Total dievaluasi: 4/);
    assert.match(countsText, /Siap: 1/);
    assert.match(countsText, /Belum percaya: 1/);
    assert.match(countsText, /N-1\/Stale: 1/);
    assert.match(countsText, /Offline: 1/);
    const blockersText = await page.locator('#key-readiness-blockers').innerText();
    assert.match(blockersText, /not_trusted/);
    assert.match(blockersText, /n_minus_1_or_stale/);
    assert.match(blockersText, /offline_unverified/);

    // Rotasi Langsung opens step-up/force form, shows 409 readiness buckets, and supports force+reason
    await page.evaluate(() => {
      document.getElementById('key-readiness-panel').classList.add('hidden');
      document.getElementById('key-readiness-counts').textContent = '';
      document.getElementById('key-readiness-blockers').innerHTML = '';
    });
    await page.locator('#rotate-key-btn').click();
    await page.locator('#key-action-form').waitFor({ state: 'visible' });
    await page.locator('#key-action-password').fill('owner-pass-1');
    await page.locator('#key-action-totp').fill('234567');
    await page.locator('#key-action-submit').click();
    await page.locator('#key-readiness-panel').waitFor({ state: 'visible' });
    const rotCountsText = await page.locator('#key-readiness-counts').innerText();
    assert.match(rotCountsText, /Belum percaya: 1/);
    assert.match(rotCountsText, /N-1\/Stale: 1/);
    assert.match(rotCountsText, /Offline: 1/);
    assert.equal(lastRotatePayload.password, 'owner-pass-1');
    assert.equal(lastRotatePayload.totp_code, '234567');

    await page.locator('#key-action-force').check();
    await page.locator('#key-action-reason').fill('Distributed out-of-band');
    await page.locator('#key-action-submit').click();
    await page.locator('#global-alert').waitFor({ state: 'visible' });
    assert.match(await page.locator('#global-alert').innerText(), /dirotasi ke k3/);
    assert.equal(lastRotatePayload.force, true);
    assert.equal(lastRotatePayload.force_reason, 'Distributed out-of-band');

    for (const nextRole of ['operator', 'viewer']) {
      role = nextRole;
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.reload();
      await page.getByRole('heading', { name: 'Ringkasan' }).waitFor();
      assert.equal(await page.getByRole('button', { name: 'Operator', exact: true }).isVisible(), false);
      if (role === 'operator') await issue.waitFor();
      else assert.equal(await issue.isVisible(), false);
      assert.equal(await page.locator('#generated-code').textContent(), '');
    }
    assert.deepEqual(errors, []);
    console.log('License console smoke PASS');
  } finally { await browser.close(); }
})().catch((error) => { console.error(error); process.exitCode = 1; });
