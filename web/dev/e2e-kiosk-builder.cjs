#!/usr/bin/env node
// E2E check for Task A4: live Kiosk Builder -> save draft -> review impact -> publish -> reload persistence.
//   node dev/e2e-kiosk-builder.cjs
const assert = require('node:assert/strict');
const { chromium } = require('playwright-core');

const dashboard = process.env.CENDORYX_KIOSK_TEST_URL || 'http://127.0.0.1:18935';

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    const groupA = '00000000-0000-0000-0000-000000000031';
    const groupB = '00000000-0000-0000-0000-000000000032';
    const policyB = '00000000-0000-0000-0000-000000000042';

    const state = {
      revision: 1,
      publishedVersion: 1,
      hasDraft: false,
      rulesB: {
        camera: { disabled: true },
        kiosk: {
          allowlist: ['id.cendoryx.agent', 'com.android.chrome'],
          exit_pin: { salt: 'AAECAwQFBgcICQoLDA0ODw==', hash: 'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=', iterations: 120000 },
          layout: { mode: 'multi', columns: 2, tile: 'm', wallpaper: 'paper', header_title: 'Warehouse', show_logo: true, strip: { operator: true, battery: true, wifi: true, clock: true, end_shift: true } },
        },
      },
      draftSaves: 0,
      publishes: 0,
    };

    await page.route('**/v1/**', async (route) => {
      const req = route.request();
      const url = new URL(req.url());
      const path = url.pathname;
      const method = req.method();
      if (path === '/v1/auth/me') {
        return route.fulfill({ json: { admin: { id: 'a1', tenant_id: 't1', role: 'owner', email: 'owner@example.invalid', display_name: 'Owner' } } });
      }
      if (path === '/v1/kiosk-profiles' && method === 'GET') {
        const kb = state.rulesB.kiosk;
        return route.fulfill({ json: { profiles: [
          { group_id: groupA, group_name: 'Staging Default', device_count: 1, policy_id: '00000000-0000-0000-0000-000000000041', revision: 1, published_version: 1, has_draft: false, allowlist: ['id.cendoryx.agent', 'com.android.chrome'], updated_at: '2026-11-26T00:00:00Z' },
          { group_id: groupB, group_name: 'QC Tablet', device_count: 4, policy_id: policyB, revision: state.revision, published_version: state.publishedVersion, has_draft: state.hasDraft, allowlist: kb.allowlist, layout: kb.layout, updated_at: '2026-11-26T00:00:00Z' },
        ] } });
      }
      if (path === '/v1/policies/00000000-0000-0000-0000-000000000041' && method === 'GET') {
        return route.fulfill({ json: {
          id: '00000000-0000-0000-0000-000000000041', group_id: groupA, name: 'Default Policy', revision: 1, published_version: 1, has_draft: false, created_at: '2026-11-26T00:00:00Z',
          versions: [{ id: 'v1a', version_number: 1, state: 'published', rules: { kiosk: { allowlist: ['id.cendoryx.agent', 'com.android.chrome'] } }, created_at: '2026-11-26T00:00:00Z' }],
        } });
      }
      if (path === '/v1/policies/' + policyB && method === 'GET') {
        return route.fulfill({ json: {
          id: policyB, group_id: groupB, name: 'QC Policy', revision: state.revision, published_version: state.publishedVersion, has_draft: state.hasDraft, created_at: '2026-11-26T00:00:00Z',
          versions: [{ id: 'v1', version_number: state.publishedVersion, state: state.hasDraft ? 'draft' : 'published', rules: state.rulesB, created_at: '2026-11-26T00:00:00Z' }],
        } });
      }
      if (path === '/v1/policies/' + policyB + '/draft' && method === 'PUT') {
        state.draftSaves++;
        state.rulesB = req.postDataJSON().rules;
        state.revision++;
        state.hasDraft = true;
        return route.fulfill({ json: { id: policyB, group_id: groupB, name: 'QC Policy', revision: state.revision, published_version: state.publishedVersion, has_draft: true, created_at: '2026-11-26T00:00:00Z', versions: [{ id: 'd1', version_number: state.publishedVersion + 1, state: 'draft', rules: state.rulesB, created_at: '2026-11-26T00:00:00Z' }] } });
      }
      if (path === '/v1/policies/' + policyB + '/publish' && method === 'POST') {
        state.publishes++;
        state.publishedVersion++;
        state.revision++;
        state.hasDraft = false;
        return route.fulfill({ json: { id: policyB, group_id: groupB, name: 'QC Policy', revision: state.revision, published_version: state.publishedVersion, has_draft: false, created_at: '2026-11-26T00:00:00Z', versions: [{ id: 'v2', version_number: state.publishedVersion, state: 'published', rules: state.rulesB, created_at: '2026-11-26T00:00:00Z' }] } });
      }
      return route.fulfill({ json: { status: 'ok' } });
    });

    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/kiosk`, { waitUntil: 'domcontentloaded' });
    await page.getByLabel('Target group').waitFor({ timeout: 20000 });
    await page.getByLabel('Target group').selectOption(groupB);
    await page.getByText('4 devices', { exact: false }).waitFor();

    // Change columns -> 3, tile -> Large, wallpaper -> Blueprint, header_title -> "Quality Control"
    await page.getByRole('radiogroup', { name: 'Columns' }).getByRole('radio', { name: '3' }).click();
    await page.getByRole('radiogroup', { name: 'Tile size' }).getByRole('radio', { name: 'Large' }).click();
    await page.getByRole('button', { name: 'Blueprint' }).click();
    await page.getByLabel('Header title').fill('Quality Control');

    await page.getByRole('button', { name: 'Save draft' }).click();
    await page.getByText('Draft saved to server.').waitFor({ timeout: 10000 });
    assert.equal(state.draftSaves, 1);
    assert.equal(state.rulesB.kiosk.layout.columns, 3);
    assert.equal(state.rulesB.kiosk.layout.wallpaper, 'blueprint');
    assert.equal(state.rulesB.kiosk.layout.header_title, 'Quality Control');
    assert.deepEqual(state.rulesB.camera, { disabled: true }, 'unrelated rules preserved');
    assert.ok(state.rulesB.kiosk.exit_pin, 'exit_pin preserved');

    // Review & publish
    await page.getByRole('button', { name: 'Review & publish' }).click();
    const review = page.getByRole('region', { name: 'Review kiosk policy impact' });
    await review.waitFor();
    await review.getByText('QC Tablet', { exact: false }).waitFor();
    await review.getByText('4 active devices', { exact: false }).waitFor();
    assert.equal(state.publishes, 0, 'review does not publish yet');
    await review.getByRole('button', { name: 'Confirm publish' }).click();
    await page.getByText(/Kiosk v2 published/).waitFor({ timeout: 10000 });
    assert.equal(state.publishes, 1);

    // Reload page -> verify persisted layout comes back from server
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByLabel('Target group').selectOption(groupB);
    assert.equal(await page.getByLabel('Header title').inputValue(), 'Quality Control');
    assert.equal(await page.getByRole('button', { name: 'Blueprint' }).getAttribute('aria-pressed'), 'true');
    assert.equal(pageErrors.length, 0);
  } finally {
    await browser.close();
  }
  console.log('kiosk builder e2e: all checks passed');
})().catch((e) => { console.error(e); process.exitCode = 1; });
