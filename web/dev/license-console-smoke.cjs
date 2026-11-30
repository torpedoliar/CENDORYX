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
      return route.fulfill({ json: url === '/v1/auth/me' ? { operator: { role, email: 'test@example.test' } } : url === '/v1/customers' ? { customers } : {} });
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
