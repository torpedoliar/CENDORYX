// Browser regression for inventory-driven app policy (Tasks 2-4 of the plan).
//   node dev/e2e-inventory-app-policy.cjs
// Requires a running dashboard (CENDORYX_INV_TEST_URL, default http://127.0.0.1:18933).
const assert = require('node:assert/strict');
const { chromium } = require('playwright-core');
const dashboard = process.env.CENDORYX_INV_TEST_URL || 'http://127.0.0.1:18933';
const device = '11111111-2222-4333-8444-555555555555';
const groupId = 'group-gudang';
const policyId = 'policy-gudang';
const chrome = 'com.android.chrome';
const launcher = 'id.cendoryx.agent';

const publishedV1 = {
  kiosk: { allowlist: [launcher, chrome], exit_pin: { salt: 's', hash: 'h', iterations: 1 } },
  camera: { disabled: true },
};

function detail(published, { draft, publishedVersion = 1, hasDraft = false, revision = 1 } = {}) {
  const versions = [{ id: 'v1', version_number: 1, state: 'published', rules: published, created_at: '2026-11-01T00:00:00Z' }];
  if (hasDraft) versions.push({ id: 'd1', version_number: 2, state: 'draft', rules: draft ?? published, created_at: '2026-11-26T00:00:00Z' });
  return {
    id: policyId, group_id: groupId, name: 'Policy Gudang', revision, published_version: publishedVersion,
    has_draft: hasDraft, created_at: '2026-11-01T00:00:00Z', versions,
  };
}

async function withMocks(page, state) {
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  await page.route('**/v1/**', async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    const method = request.method();
    if (path === '/v1/auth/me') {
      return route.fulfill({ json: { admin: { id: 'fixture-admin', tenant_id: 'fixture-tenant', role: state.role || 'owner', email: 'fixture@example.invalid', display_name: 'Fixture' } } });
    }
    if (path === '/v1/devices/' + device && method === 'GET') {
      return route.fulfill({ json: {
        id: device, tenant_id: 'fixture-tenant', group_id: groupId, name: 'TC22-GUDANG-01', platform: 'android',
        serial_number: 'TC22-0001', connection_state: 'online', retired_at: undefined,
      } });
    }
    if (path === '/v1/devices/' + device + '/apps') {
      if (state.inventoryFails) return route.fulfill({ status: 500 });
      return route.fulfill({ json: {
        count: 3,
        apps: [
          { package: chrome, version_name: '131.0', system: false },
          { package: 'com.sli.wms.transfer', version_name: '4.2', system: false },
          { package: 'com.android.settings', version_name: '14', system: true },
        ],
      } });
    }
    if (path === '/v1/devices' && method === 'GET') {
      if (url.searchParams.get('page_token') === 'd2') {
        if (state.scopeFails) return route.fulfill({ status: 500 });
        return route.fulfill({ json: { devices: [{ id: 'd3', group_id: groupId, retired_at: null }], next_page_token: '' } });
      }
      return route.fulfill({ json: {
        devices: state.withOrigin
          ? [{ id: 'd1', group_id: groupId, retired_at: null }, { id: device, group_id: groupId, retired_at: null }, { id: 'd2', group_id: groupId, retired_at: null }]
          : [{ id: 'd1', group_id: groupId, retired_at: null }, { id: 'd2', group_id: groupId, retired_at: null }],
        next_page_token: 'd2',
      } });
    }
    if (path === '/v1/sites') {
      return route.fulfill({ json: { sites: [{ id: 'site-1', name: 'Pabrik', time_zone: 'Asia/Jakarta' }], next_page_token: '' } });
    }
    if (path === '/v1/groups') {
      return route.fulfill({ json: { groups: [{ id: groupId, site_id: 'site-1', name: 'Gudang', device_mode: 'shared_login' }], next_page_token: '' } });
    }
    if (path === '/v1/groups/' + groupId + '/policies') {
      return route.fulfill({ json: { policies: [{ id: policyId, group_id: groupId, name: 'Policy Gudang', revision: 1, has_draft: false, created_at: '2026-11-01T00:00:00Z' }], next_page_token: '' } });
    }
    if (path === '/v1/policies' && method === 'GET') {
      if (state.listFirstPage) {
        return route.fulfill({ json: { policies: [{ id: policyId, group_id: groupId, name: 'Policy Gudang', revision: 1, published_version: 1, has_draft: false, created_at: '2026-11-01T00:00:00Z' }], next_page_token: '' } });
      }
      if (url.searchParams.get('page_token') === 'p2') {
        return route.fulfill({ json: { policies: [{ id: policyId, group_id: groupId, name: 'Policy Gudang', revision: 1, has_draft: false, created_at: '2026-11-01T00:00:00Z' }], next_page_token: '' } });
      }
      return route.fulfill({ json: { policies: [], next_page_token: 'p2' } });
    }
    if (path === '/v1/policies/' + policyId && method === 'GET') {
      return route.fulfill({ json: state.detail ?? detail(publishedV1) });
    }
    if (path === '/v1/policies/' + policyId + '/draft' && method === 'PUT') {
      state.draftBody = request.postDataJSON();
      state.detail = detail(publishedV1, { draft: state.draftBody.rules, publishedVersion: 1, hasDraft: true, revision: 2 });
      return route.fulfill({ json: state.detail });
    }
    if (path === '/v1/policies/' + policyId + '/publish' && method === 'POST') {
      state.publishes = (state.publishes || 0) + 1;
      const rules = state.draftBody?.rules ?? publishedV1;
      state.detail = { ...detail(rules, { publishedVersion: 2, hasDraft: false, revision: 3 }),
        versions: [{ id: 'v2', version_number: 2, state: 'published', rules, created_at: '2026-11-26T00:00:00Z' }] };
      return route.fulfill({ json: state.detail });
    }
    return route.fulfill({ status: 404, json: { status: 'not_found' } });
  });
}

(async () => {
  const browser = await chromium.launch({ channel: 'chrome' });
  try {
    // A. Inventory labels come from the published policy, found on page two.
    {
      const page = await browser.newPage();
      const state = {};
      await withMocks(page, state);
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${device}`);
      const panel = page.getByTestId('installed-apps');
      await panel.waitFor({ timeout: 20000 });
      await panel.locator('summary').first().click();
      await panel.getByLabel('Search package ID').fill('chrome');
      const row = panel.locator('li', { hasText: chrome }).first();
      await row.waitFor();
      await row.getByText('Allowed in kiosk').waitFor();
      assert.equal(await panel.locator('li', { hasText: 'com.sli.wms.transfer' }).count(), 0, 'search hides non-matching apps');
      await page.close();
    }

    // B. A viewer gets no manage actions.
    {
      const page = await browser.newPage();
      await withMocks(page, { role: 'viewer' });
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${device}`);
      await page.getByTestId('installed-apps').waitFor({ timeout: 20000 });
      await page.getByTestId('installed-apps').locator('summary').first().click();
      await page.getByText(chrome, { exact: false }).first().waitFor();
      assert.equal(await page.getByText('Manage in group policy').count(), 0);
      await page.close();
    }

    // C. Inventory failure is an error, never an empty list.
    {
      const page = await browser.newPage();
      await withMocks(page, { inventoryFails: true });
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${device}`);
      const panel = page.getByTestId('installed-apps');
      await panel.waitFor({ timeout: 20000 });
      await panel.locator('summary').first().click();
      await panel.getByText('Could not load installed apps.').waitFor();
      assert.equal(await panel.getByText('No app inventory data.').count(), 0);
      await page.close();
    }

    // D. Handoff: the intent opens the group policy, saving writes only the app lists and
    //    preserves exit_pin/camera; publishing shows impact and posts exactly once.
    //    The installed-apps "manage" link now opens the group hub (revisi pilot Task 2), but
    //    the legacy /policies intent must keep working for anything still pointing at it.
    {
      const page = await browser.newPage();
      const state = { detail: detail({ kiosk: { allowlist: [launcher], exit_pin: { salt: 's', hash: 'h', iterations: 1 } }, camera: { disabled: true } }) };
      await withMocks(page, state);
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/policies?deviceId=${device}&packageId=${encodeURIComponent(chrome)}&appAction=block`);
      const panel = page.getByTestId('installed-apps');
      await panel.waitFor({ timeout: 20000 }).catch(() => { /* not on this route */ });
      await page.locator('code', { hasText: chrome }).waitFor({ timeout: 20000 });
      assert.equal(state.publishes ?? 0, 0, 'no write before save');

      await page.getByRole('button', { name: 'Save draft' }).click();
      await page.getByText('Draft saved.').waitFor({ timeout: 20000 });
      const body = state.draftBody;
      assert.ok(Array.isArray(body.rules.apps?.blocked) && body.rules.apps.blocked.includes(chrome), 'blocked list carries Chrome');
      assert.deepEqual(body.rules.kiosk?.exit_pin, publishedV1.kiosk.exit_pin, 'exit PIN preserved');
      assert.deepEqual(body.rules.camera, publishedV1.camera, 'unrelated rule preserved');
      assert.deepEqual(body.rules.kiosk?.allowlist, [launcher], 'kiosk list untouched by a block action');

      await page.getByRole('button', { name: 'Publish', exact: true }).click();
      const review = page.getByRole('region', { name: 'Review app policy changes' });
      await review.waitFor();
      await review.getByText('Gudang', { exact: false }).waitFor();
      await review.getByText('3 active devices', { exact: false }).waitFor();
      await review.getByText(`apps + ${chrome}`).waitFor();
      assert.equal(state.publishes ?? 0, 0, 'review alone publishes nothing');
      await review.getByRole('button', { name: 'Confirm publish' }).click();
      await page.waitForFunction(() => true);
      await page.waitForTimeout(500);
      assert.equal(state.publishes, 1, 'confirm posts exactly one publish');
      await page.close();
    }

    // G. The real click route: device screen -> manage -> group hub carries deviceId,
    //    packageId and appAction, and the group tab opens on that device, not the first one.
    {
      const page = await browser.newPage();
      const state = { listFirstPage: true, withOrigin: true, detail: detail({ kiosk: { allowlist: [launcher], exit_pin: { salt: 's', hash: 'h', iterations: 1 } }, camera: { disabled: true } }) };
      await withMocks(page, state);
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${device}`);
      const panel = page.getByTestId('installed-apps');
      await panel.waitFor({ timeout: 20000 });
      await panel.locator('summary').first().click();
      await panel.getByLabel('Search package ID').fill('chrome');
      const row = panel.locator('li', { hasText: chrome }).first();
      await row.waitFor();
      await row.getByText('Manage in group policy').click();
      await page.getByTestId('manage-app-block').click();
      await page.getByTestId('group-apps-handoff').waitFor({ timeout: 20000 });
      const landed = new URL(page.url().replace(/#/, '?__hash=')).searchParams.get('__hash') || page.url();
      for (const part of [`deviceId=${device}`, `packageId=${encodeURIComponent(chrome)}`, 'appAction=block']) {
        assert.ok(landed.includes(part), `the group route must carry ${part}, got ${landed}`);
      }
      // The device list's first entry is d1; the handoff device must win.
      assert.equal(await page.getByTestId('group-apps-device-select').inputValue(), device, 'the origin device is selected');
      assert.equal(await page.getByTestId('group-apps-highlight').innerText().then((text) => text.includes(chrome)), true, 'the package is highlighted');
      await page.close();
    }

    // E. Incomplete device scope blocks publish.
    {
      const page = await browser.newPage();
      const state = { scopeFails: true };
      await withMocks(page, state);
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/policies?deviceId=${device}&packageId=${chrome}&appAction=block`);
      await page.locator('code', { hasText: chrome }).waitFor({ timeout: 20000 });
      await page.getByRole('button', { name: 'Save draft' }).click();
      await page.waitForTimeout(300);
      await page.getByRole('button', { name: 'Publish', exact: true }).click();
      await page.getByText('Could not count affected devices. Publish not started.').waitFor();
      assert.equal(state.publishes ?? 0, 0, 'scope failure never publishes');
      await page.close();
    }

    // F. Inventory add-kiosk syncs both kiosk.allowlist and kiosk.items while preserving categories.
    {
      const page = await browser.newPage();
      const state = {
        detail: detail({
          kiosk: {
            allowlist: [launcher, 'com.sli.wms.transfer'],
            items: [{ type: 'category', category: 'camera' }, { type: 'package', package: 'com.sli.wms.transfer' }],
          },
        }),
      };
      await withMocks(page, state);
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/policies?deviceId=${device}&packageId=${chrome}&appAction=add-kiosk`);
      await page.locator('code', { hasText: chrome }).waitFor({ timeout: 20000 });
      await page.getByRole('button', { name: 'Save draft' }).click();
      await page.getByText('Draft saved.').waitFor({ timeout: 20000 });
      assert.deepEqual(state.draftBody.rules.kiosk.allowlist, [launcher, 'com.sli.wms.transfer', chrome]);
      assert.deepEqual(state.draftBody.rules.kiosk.items, [
        { type: 'category', category: 'camera' },
        { type: 'package', package: 'com.sli.wms.transfer' },
        { type: 'package', package: chrome },
      ]);
      await page.close();
    }
  } finally {
    await browser.close();
  }
  console.log('inventory app policy: all checks passed');
})().catch((error) => { console.error(error); process.exitCode = 1; });
