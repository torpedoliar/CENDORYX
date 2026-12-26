#!/usr/bin/env node
// E2E checks for live kiosk editing (universal categories, model overrides, preflight,
// PR 1 guardrail) and the live policy editor (stub API, no devices).
//   node dev/e2e-kiosk-builder.cjs
const assert = require('node:assert/strict');
const { pbkdf2Sync } = require('node:crypto');
const { chromium } = require('playwright-core');

const dashboard = process.env.CENDORYX_KIOSK_TEST_URL || 'http://127.0.0.1:18935';

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    const groupA = '00000000-0000-0000-0000-000000000031';
    const groupB = '00000000-0000-0000-0000-000000000032';
    const policyB = '00000000-0000-0000-0000-000000000042';
    const devZebra = '00000000-0000-0000-0000-0000000000d1';
    const devSamsung = '00000000-0000-0000-0000-0000000000d2';
    const relApproved = '11111111-1111-4111-8111-111111111111';
    const relUnapproved = '22222222-2222-4222-8222-222222222222';

    const state = {
      role: 'owner',
      revision: 1,
      publishedVersion: 1,
      hasDraft: false,
      releases: [
        {
          id: relApproved,
          package: 'com.sli.qc',
          version_name: '2.1.0',
          version_code: 42,
          sha256: 'a'.repeat(64),
          size_bytes: 18_400_000,
          channel: 'stable',
          min_sdk: 26,
          target_sdk: 34,
          supported_abis: ['arm64-v8a'],
          signing_cert_sha256: 'b'.repeat(64),
          signature_scheme: 3,
          has_launcher_activity: true,
          approved_for_kiosk: true,
          created_at: '2026-12-01T00:00:00Z',
        },
        {
          id: relUnapproved,
          package: 'com.sli.unapproved',
          version_name: '1.0.0',
          version_code: 10,
          sha256: 'c'.repeat(64),
          size_bytes: 5_200_000,
          channel: 'pilot',
          min_sdk: 28,
          target_sdk: 34,
          supported_abis: ['armeabi-v7a'],
          signing_cert_sha256: 'd'.repeat(64),
          signature_scheme: 2,
          has_launcher_activity: true,
          approved_for_kiosk: false,
          created_at: '2026-12-01T00:00:00Z',
        },
      ],
      approvalCalls: [],
      rulesB: {
        camera: { disabled: true },
        kiosk: {
          allowlist: ['id.cendoryx.agent', 'com.android.chrome'],
          exit_pin: { salt: 'AAECAwQFBgcICQoLDA0ODw==', hash: 'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=', iterations: 120000 },
          layout: { mode: 'multi', columns: 2, tile: 'm', wallpaper: 'paper', header_title: 'Warehouse', show_logo: true, strip: { operator: true, battery: true, wifi: true, clock: true, end_shift: true } },
        },
      },
      preflightMode: 'ready', // 'ready' | 'unmet' | 'race422' | 'planned_installs' | 'incompatible_sdk'
      preflightCalls: 0,
      draftSaves: 0,
      publishes: 0,
    };

    const unmetPreflight = {
      ready: false,
      target_device_count: 2,
      satisfied_count: 0,
      offline_cached_count: 0,
      unmet_devices: [
        {
          device_id: devZebra,
          device_name: 'TC52-001',
          manufacturer: 'Zebra Technologies',
          model: 'TC52',
          connection_state: 'offline',
          inventory_reported_at: '2026-11-30T08:00:00Z',
          reason: 'stale_inventory',
          unmet_items: [{ type: 'package', package: 'com.android.chrome', reason: 'stale_inventory' }],
        },
        {
          device_id: devSamsung,
          device_name: 'XCover-002',
          manufacturer: 'Samsung',
          model: 'SM-G736B',
          connection_state: 'online',
          inventory_reported_at: '2026-12-02T09:10:00Z',
          reason: 'unmet_requirements',
          unmet_items: [{ type: 'package', package: 'com.android.chrome', reason: 'missing_package' }],
        },
      ],
    };

    await page.route('**/v1/**', async (route) => {
      const req = route.request();
      const url = new URL(req.url());
      const path = url.pathname;
      const method = req.method();
      if (path === '/v1/auth/me') {
        return route.fulfill({ json: { admin: { id: 'a1', tenant_id: 't1', role: state.role, email: 'owner@example.invalid', display_name: 'Owner' } } });
      }
      if (path === '/v1/apps' && method === 'GET') {
        return route.fulfill({ json: { releases: state.releases, next_page_token: '' } });
      }
      if (path.startsWith('/v1/apps/') && path.endsWith('/kiosk-approval') && method === 'POST') {
        const id = path.split('/')[3];
        const body = req.postDataJSON();
        state.approvalCalls.push({ id, approved: Boolean(body.approved) });
        const rel = state.releases.find((r) => r.id === id);
        if (rel) rel.approved_for_kiosk = Boolean(body.approved);
        return route.fulfill({ json: rel });
      }
      if (path === `/v1/devices/${devZebra}` && method === 'GET') {
        return route.fulfill({ json: {
          id: devZebra, tenant_id: 't1', group_id: groupB, group_name: 'QC Tablet', name: 'TC52-001',
          serial_number: 'TC52-001', platform: 'android', connection_state: 'online',
          manufacturer: 'Zebra Technologies', model: 'TC52', enrolled_at: '2026-11-26T00:00:00Z',
          policy_version_seen: 4, policy_apply_state: 'pending', holder_present: false,
          policy_rule_status: [{ rule: 'kiosk', state: 'waiting', reason: 'waiting_prereq: com.sli.qc (attempt 1/3)' }],
        } });
      }
      if (path === `/v1/devices/${devSamsung}` && method === 'GET') {
        return route.fulfill({ json: {
          id: devSamsung, tenant_id: 't1', group_id: groupB, group_name: 'QC Tablet', name: 'XCover-002',
          serial_number: 'XCover-002', platform: 'android', connection_state: 'online',
          manufacturer: 'Samsung', model: 'SM-G736B', enrolled_at: '2026-11-26T00:00:00Z',
          policy_version_seen: 4, applied_policy_version: 4, policy_apply_state: 'partial', holder_present: false,
          policy_rule_status: [{ rule: 'kiosk', state: 'failed', reason: 'prereq_install_failed: INSTALL_FAILED_UPDATE_INCOMPATIBLE' }],
        } });
      }
      if (path === '/v1/devices' && method === 'GET') {
        const gid = url.searchParams.get('group_id');
        if (gid === groupB) {
          return route.fulfill({ json: {
            devices: [
              { id: devZebra, group_id: groupB, platform: 'android', connection_state: 'online', manufacturer: 'Zebra Technologies', model: 'TC52' },
              { id: devSamsung, group_id: groupB, platform: 'android', connection_state: 'offline', manufacturer: 'Samsung', model: 'SM-G736B' },
            ],
            next_page_token: '',
          } });
        }
        return route.fulfill({ json: { devices: [], next_page_token: '' } });
      }
      if (path === `/v1/devices/${devZebra}/apps` && method === 'GET') {
        return route.fulfill({ json: {
          count: 2,
          reported_at: '2026-12-02T09:00:00Z',
          apps: [
            { package: 'com.zebra.camera', label: 'Zebra Camera', launchable: true, system: true, categories: ['camera'], default_categories: ['camera'] },
            { package: 'com.android.chrome', label: 'Chrome', launchable: true, system: false, categories: ['browser'], default_categories: ['browser'] },
          ],
        } });
      }
      if (path === `/v1/devices/${devSamsung}/apps` && method === 'GET') {
        return route.fulfill({ json: {
          count: 1,
          reported_at: '2026-12-02T09:00:00Z',
          apps: [
            { package: 'com.sec.android.app.camera', label: 'Samsung Camera', launchable: true, system: true, categories: ['camera'], default_categories: ['camera'] },
          ],
        } });
      }
      if (path === '/v1/kiosk-profiles' && method === 'GET') {
        const kb = state.rulesB.kiosk;
        return route.fulfill({ json: { profiles: [
          { group_id: groupA, group_name: 'Staging Default', device_count: 1, policy_id: '00000000-0000-0000-0000-000000000041', revision: 1, published_version: 1, has_draft: false, allowlist: ['id.cendoryx.agent', 'com.android.chrome'], updated_at: '2026-11-26T00:00:00Z' },
          { group_id: groupB, group_name: 'QC Tablet', device_count: 4, policy_id: policyB, revision: state.revision, published_version: state.publishedVersion, has_draft: state.hasDraft, allowlist: kb.allowlist || [], items: kb.items, model_overrides: kb.model_overrides, prerequisites: kb.prerequisites, layout: kb.layout, updated_at: '2026-11-26T00:00:00Z' },
        ] } });
      }
      if (path === '/v1/policies/00000000-0000-0000-0000-000000000041' && method === 'GET') {
        return route.fulfill({ json: {
          id: '00000000-0000-0000-0000-000000000041', group_id: groupA, name: 'Default Policy', revision: 1, published_version: 1, has_draft: false, created_at: '2026-11-26T00:00:00Z',
          versions: [{ id: 'v1a', version_number: 1, state: 'published', rules: { kiosk: { allowlist: ['id.cendoryx.agent', 'com.android.chrome'] } }, created_at: '2026-11-26T00:00:00Z' }],
        } });
      }
      if (path === '/v1/policies' && method === 'GET') {
        return route.fulfill({ json: { policies: [{ id: policyB, group_id: groupB, name: 'QC Policy', revision: state.revision, published_version: state.publishedVersion, has_draft: state.hasDraft, created_at: '2026-11-26T00:00:00Z' }], next_page_token: '' } });
      }
      if (path === '/v1/policies/' + policyB && method === 'GET') {
        return route.fulfill({ json: {
          id: policyB, group_id: groupB, name: 'QC Policy', revision: state.revision, published_version: state.publishedVersion, has_draft: state.hasDraft, created_at: '2026-11-26T00:00:00Z',
          versions: [{ id: 'v1', version_number: state.publishedVersion, state: state.hasDraft ? 'draft' : 'published', rules: state.rulesB, created_at: '2026-11-26T00:00:00Z' }],
        } });
      }
      if (path === '/v1/policies/' + policyB + '/kiosk-preflight' && method === 'POST') {
        state.preflightCalls++;
        if (state.preflightMode === 'no_capable') {
          return route.fulfill({ json: {
            ready: false,
            publish_blocked_reason: 'no_capable_target_devices',
            target_device_count: 0,
            satisfied_count: 0,
            offline_cached_count: 0,
            unmet_devices: [],
          } });
        }
        if (state.preflightMode === 'agent_upgrade') {
          return route.fulfill({ json: {
            ready: false,
            publish_blocked_reason: 'agent_upgrade_required',
            target_device_count: 2,
            satisfied_count: 1,
            offline_cached_count: 1,
            unmet_devices: [{
              device_id: devSamsung,
              device_name: 'XCover-002',
              manufacturer: 'Samsung',
              model: 'SM-G736B',
              agent_version: '0.2.0-pr1',
              agent_version_code: 8,
              connection_state: 'online',
              inventory_reported_at: '2026-12-02T09:10:00Z',
              reason: 'agent_unsupported',
              unmet_items: [{ type: 'category', category: 'camera', reason: 'agent_unsupported' }],
            }],
          } });
        }
        if (state.preflightMode === 'blocked_by_apps') {
          return route.fulfill({ json: {
            ready: false,
            target_device_count: 2,
            satisfied_count: 1,
            offline_cached_count: 0,
            unmet_devices: [{
              device_id: devSamsung,
              device_name: 'XCover-002',
              manufacturer: 'Samsung',
              model: 'SM-G736B',
              connection_state: 'online',
              inventory_reported_at: '2026-12-02T09:10:00Z',
              reason: 'unmet_requirements',
              unmet_items: [{ type: 'category', category: 'camera', reason: 'blocked_by_apps_rule' }],
            }],
          } });
        }
        if (state.preflightMode === 'planned_installs') {
          return route.fulfill({ json: {
            ready: true,
            target_device_count: 2,
            satisfied_count: 2,
            offline_cached_count: 0,
            pending_install_count: 1,
            planned_installs: [{
              device_id: devSamsung,
              device_name: 'XCover-002',
              package: 'com.sli.qc',
              release_id: relApproved,
              version_name: '2.1.0',
              version_code: 42,
              sha256: 'a'.repeat(64),
              size_bytes: 18_400_000,
            }],
            unmet_devices: [],
          } });
        }
        if (state.preflightMode === 'incompatible_sdk') {
          return route.fulfill({ json: {
            ready: false,
            target_device_count: 2,
            satisfied_count: 1,
            offline_cached_count: 0,
            unmet_devices: [{
              device_id: devSamsung,
              device_name: 'XCover-002',
              manufacturer: 'Samsung',
              model: 'SM-G736B',
              connection_state: 'online',
              inventory_reported_at: '2026-12-02T09:10:00Z',
              reason: 'unmet_requirements',
              unmet_items: [{ type: 'package', package: 'com.sli.qc', release_id: relApproved, reason: 'incompatible_sdk' }],
            }],
          } });
        }
        if (state.preflightMode === 'unmet') {
          return route.fulfill({ json: unmetPreflight });
        }
        return route.fulfill({ json: { ready: true, target_device_count: 2, satisfied_count: 2, offline_cached_count: 1, unmet_devices: [] } });
      }
      if (path === '/v1/policies/' + policyB + '/draft' && method === 'PUT') {
        state.draftSaves++;
        state.rulesB = req.postDataJSON().rules;
        state.revision++;
        state.hasDraft = true;
        return route.fulfill({ json: { id: policyB, group_id: groupB, name: 'QC Policy', revision: state.revision, published_version: state.publishedVersion, has_draft: true, created_at: '2026-11-26T00:00:00Z', versions: [{ id: 'd1', version_number: state.publishedVersion + 1, state: 'draft', rules: state.rulesB, created_at: '2026-11-26T00:00:00Z' }] } });
      }
      if (path === '/v1/policies/' + policyB + '/publish' && method === 'POST') {
        if (state.preflightMode === 'race422') {
          return route.fulfill({
            status: 422,
            json: {
              status: 'kiosk_preflight_failed',
              reason: 'some target devices do not satisfy the kiosk app requirements',
              preflight: unmetPreflight,
            },
          });
        }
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

    // com.android.camera2 must be completely gone from the catalog.
    assert.equal(await page.getByText('com.android.camera2').count(), 0, 'com.android.camera2 must not exist');

    // An invalid new PIN must never reach draft or publish writes.
    const pin = page.locator('input[type="password"]');
    await pin.fill('12');
    await page.getByRole('button', { name: 'Save draft' }).click();
    const pinError = page.getByRole('alert').filter({ hasText: 'Use 4 to 8 digits.' });
    await pinError.or(page.getByText('Draft saved to server.')).waitFor({ timeout: 4000 });
    assert.equal(state.draftSaves, 0, 'short PIN must not be saved');

    const review = page.getByRole('region', { name: 'Review kiosk policy impact' });
    await pin.fill('123456789');
    await page.getByRole('button', { name: 'Review & publish' }).click();
    await review.getByRole('button', { name: 'Confirm publish' }).waitFor();
    await page.waitForFunction(() => !document.querySelector('[aria-label="Review kiosk policy impact"] button:disabled'));
    await review.getByRole('button', { name: 'Confirm publish' }).click();
    await page.getByRole('alert').filter({ hasText: 'Use 4 to 8 digits.' }).waitFor({ timeout: 4000 });
    assert.equal(state.draftSaves, 0, 'long PIN must not be saved');
    assert.equal(state.publishes, 0, 'long PIN must not be published');
    await review.getByRole('button', { name: 'Cancel' }).click();
    await pin.fill('');

    // 1. Add universal category Camera + Browser + custom package com.sli.qc, configure model override.
    await page.getByRole('button', { name: /^Camera\b/ }).click();
    await page.getByRole('button', { name: /^Browser\b/ }).click();
    await page.getByPlaceholder('com.example.scanner').fill('com.sli.qc');
    await page.getByRole('button', { name: 'Add', exact: true }).click();

    const zebraCamSelect = page.getByLabel('Zebra Technologies TC52 camera');
    await zebraCamSelect.waitFor({ timeout: 10000 });
    await zebraCamSelect.selectOption('com.zebra.camera');

    const saveAndWait = async () => {
      const resPromise = page.waitForResponse((r) => r.url().endsWith('/draft') && r.request().method() === 'PUT');
      await page.getByRole('button', { name: 'Save draft' }).click();
      await resPromise;
      await page.getByText('Draft saved to server.').first().waitFor({ timeout: 10000 });
    };

    // Save draft with categories + manual packages -> allowlist carries manual packages + launcher, NOT camera2.
    await saveAndWait();
    assert.equal(state.draftSaves, 1);
    assert.ok(state.rulesB.kiosk.items.some((it) => it.type === 'category' && it.category === 'camera'));
    assert.ok(state.rulesB.kiosk.items.some((it) => it.type === 'category' && it.category === 'browser'));
    assert.ok(state.rulesB.kiosk.items.some((it) => it.type === 'package' && it.package === 'com.sli.qc'));
    assert.deepEqual(state.rulesB.kiosk.model_overrides, [
      { manufacturer: 'Zebra Technologies', model: 'TC52', category: 'camera', package: 'com.zebra.camera' },
    ]);
    assert.deepEqual(state.rulesB.kiosk.allowlist, ['id.cendoryx.agent', 'com.android.chrome', 'com.sli.qc']);

    // 2. Category-only draft + Stage 2 preflight gates (no_capable, agent_upgrade, blocked_by_apps) + single-mode category publish.
    await page.locator('li', { hasText: 'com.android.chrome' }).getByRole('button', { name: 'Remove from kiosk' }).click();
    await page.locator('li', { hasText: 'com.android.chrome' }).waitFor({ state: 'detached' });
    await page.locator('li', { hasText: 'Browser' }).getByRole('button', { name: 'Remove from kiosk' }).click();
    await page.locator('li', { hasText: 'Browser' }).waitFor({ state: 'detached' });
    await page.locator('li', { hasText: 'QC Inspect' }).getByRole('button', { name: 'Remove from kiosk' }).click();
    await page.locator('li', { hasText: 'QC Inspect' }).waitFor({ state: 'detached' });
    await saveAndWait();
    assert.equal(state.draftSaves, 2);
    assert.equal(state.rulesB.kiosk.allowlist, undefined, 'category-only draft must NOT sneak in allowlist: ["id.cendoryx.agent"]');
    assert.deepEqual(state.rulesB.kiosk.items, [{ type: 'category', category: 'camera' }]);

    // Stage 2: no_capable_target_devices blocks publish.
    state.preflightMode = 'no_capable';
    await page.getByRole('button', { name: 'Review & publish' }).click();
    await review.getByText(/No active Android devices in this group/).waitFor({ timeout: 10000 });
    assert.equal(await review.getByRole('button', { name: 'Confirm publish' }).isDisabled(), true, 'no capable devices must disable Confirm publish');

    // Stage 2: agent_upgrade_required surfaces device agent_version + blocks publish.
    state.preflightMode = 'agent_upgrade';
    await review.getByRole('button', { name: 'Re-check' }).click();
    await review.getByText(/app on some phones is out of date/).waitFor({ timeout: 10000 });
    await review.getByText('v0.2.0-pr1 (8)').waitFor();
    await review.getByText('XCover-002').waitFor();
    assert.equal(await review.getByRole('button', { name: 'Confirm publish' }).isDisabled(), true, 'agent_unsupported must disable Confirm publish');

    // Stage 2: blocked_by_apps_rule surfaces reason + blocks publish.
    state.preflightMode = 'blocked_by_apps';
    await review.getByRole('button', { name: 'Re-check' }).click();
    await review.getByText(/Blocked by apps rule/).waitFor({ timeout: 10000 });
    assert.equal(await review.getByRole('button', { name: 'Confirm publish' }).isDisabled(), true, 'blocked_by_apps_rule must disable Confirm publish');
    await review.getByRole('button', { name: 'Cancel' }).click();

    // Stage 2: Single app mode with 1 category item prevents adding a 2nd item, sends items without dummy allowlist, and publishes!
    state.preflightMode = 'ready';
    await page.getByRole('radiogroup', { name: 'Mode' }).getByRole('radio', { name: 'Single app' }).click();
    assert.equal(await page.getByRole('button', { name: /^Browser\b/ }).isDisabled(), true, 'single mode at 1 item must disable adding more items');
    await saveAndWait();
    assert.equal(state.rulesB.kiosk.layout.mode, 'single');
    assert.equal(state.rulesB.kiosk.allowlist, undefined, 'single category item must NOT emit dummy allowlist');
    assert.deepEqual(state.rulesB.kiosk.items, [{ type: 'category', category: 'camera' }]);

    await page.getByRole('button', { name: 'Review & publish' }).click();
    await review.getByText('All target devices satisfy kiosk app requirements.').waitFor({ timeout: 10000 });
    await review.getByRole('button', { name: 'Confirm publish' }).click();
    await page.getByText(/Kiosk v2 published/).waitFor({ timeout: 10000 });
    assert.equal(state.publishes, 1);

    // Switch back to Multi-app, remove Camera category and restore Chrome manual package to verify unmet/race422/layout flows.
    await page.getByRole('radiogroup', { name: 'Mode' }).getByRole('radio', { name: 'Multi-app' }).click();
    await page.getByRole('button', { name: 'Remove from kiosk' }).first().click();
    await zebraCamSelect.waitFor({ state: 'detached' }).catch(() => {});
    await page.getByPlaceholder('com.example.scanner').fill('com.android.chrome');
    await page.getByRole('button', { name: 'Add', exact: true }).click();

    // Change columns -> 3, tile -> Large, wallpaper -> Blueprint, header_title -> "Quality Control"
    await page.getByRole('radiogroup', { name: 'Columns' }).getByRole('radio', { name: '3' }).click();
    await page.getByRole('radiogroup', { name: 'Tile size' }).getByRole('radio', { name: 'Large' }).click();
    await page.getByRole('button', { name: 'Blueprint' }).click();
    await page.getByLabel('Header title').fill('Quality Control');

    const oldVerifier = state.rulesB.kiosk.exit_pin;
    await saveAndWait();
    assert.equal(state.rulesB.kiosk.layout.columns, 3);
    assert.equal(state.rulesB.kiosk.layout.wallpaper, 'blueprint');
    assert.equal(state.rulesB.kiosk.layout.header_title, 'Quality Control');
    assert.deepEqual(state.rulesB.camera, { disabled: true }, 'unrelated rules preserved');
    assert.deepEqual(state.rulesB.kiosk.exit_pin, oldVerifier, 'blank PIN preserves the existing verifier');

    // 3. Preflight unmet devices blocks publish.
    state.preflightMode = 'unmet';
    await page.getByRole('button', { name: 'Review & publish' }).click();
    await review.getByText('TC52-001').waitFor({ timeout: 10000 });
    await review.getByText('XCover-002').waitFor();
    assert.equal(await review.getByRole('button', { name: 'Confirm publish' }).isDisabled(), true, 'unmet devices must disable Confirm publish');

    // 4. Race condition: preflight passes, POST /publish returns 422 -> review updates with unmet devices, no success toast.
    state.preflightMode = 'race422';
    await review.getByRole('button', { name: 'Re-check' }).click();
    await review.getByText('All target devices satisfy kiosk app requirements.').waitFor({ timeout: 10000 });
    await review.getByRole('button', { name: 'Confirm publish' }).click();
    await review.getByText('TC52-001').waitFor({ timeout: 10000 });
    assert.equal(state.publishes, 1, '422 race must not count as publish');
    assert.equal(await page.getByText(/Kiosk v3 published/).count(), 0, '422 race must not show success toast');
    await review.getByRole('button', { name: 'Cancel' }).click();

    // 5. Valid replacement + ready preflight publishes successfully.
    state.preflightMode = 'ready';
    const replacement = '0482';
    await pin.fill(replacement);

    const overlaps = await page.getByRole('button', { name: 'Review & publish' }).evaluate(async (button) => {
      button.click();
      for (let i = 0; i < 12; i++) {
        await new Promise(requestAnimationFrame);
        const panel = document.querySelector('[aria-label="Review kiosk policy impact"]');
        const row = document.querySelector('button[aria-label="Drag to reorder"]').closest('li');
        if (panel && row && row.getBoundingClientRect().top < panel.getBoundingClientRect().bottom) return true;
      }
      return false;
    });
    assert.equal(overlaps, false, 'app rows must stay below the review panel during the layout change');
    await review.waitFor();
    await review.getByText('QC Tablet', { exact: false }).waitFor();
    await review.getByText('4 active devices', { exact: false }).waitFor();
    await review.getByText('All target devices satisfy kiosk app requirements.').waitFor({ timeout: 10000 });
    assert.equal(state.publishes, 1, 'review does not publish yet');
    await review.getByRole('button', { name: 'Confirm publish' }).click();
    await page.getByText(/Kiosk v3 published/).waitFor({ timeout: 10000 });
    assert.equal(state.publishes, 2);
    const { salt, hash, iterations } = state.rulesB.kiosk.exit_pin;
    assert.deepEqual(Object.keys(state.rulesB.kiosk.exit_pin).sort(), ['hash', 'iterations', 'salt']);
    assert.equal(iterations, 120000);
    assert.equal(hash, pbkdf2Sync(replacement, Buffer.from(salt, 'base64'), iterations, 32, 'sha256').toString('base64'));

    // Reload page -> verify persisted layout comes back from server.
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByLabel('Target group').selectOption(groupB);
    assert.equal(await page.getByLabel('Header title').inputValue(), 'Quality Control');
    assert.equal(await page.getByRole('button', { name: 'Blueprint' }).getAttribute('aria-pressed'), 'true');

    // Revoking kiosk (removing all items) MUST emit explicit allowlist: [] and items: [] in both Multi-app and Single-app modes.
    await page.getByRole('button', { name: 'Remove from kiosk' }).first().click();
    await saveAndWait();
    assert.deepEqual(state.rulesB.kiosk.allowlist, [], 'multi-app revocation must send allowlist: []');
    assert.deepEqual(state.rulesB.kiosk.items, [], 'multi-app revocation must send items: []');
    await page.getByRole('radiogroup', { name: 'Mode' }).getByRole('radio', { name: 'Single app' }).click();
    await saveAndWait();
    assert.deepEqual(state.rulesB.kiosk.allowlist, [], 'single-app revocation must send allowlist: []');
    assert.deepEqual(state.rulesB.kiosk.items, [], 'single-app revocation must send items: []');

    // The live Policy Editor shows real policies only; demo policies stay in demo mode.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/policies`, { waitUntil: 'domcontentloaded' });
    const policy = page.getByRole('combobox', { name: 'Policy', exact: true });
    await policy.waitFor();
    assert.equal(await policy.inputValue(), policyB);
    const samplePolicy = page.getByRole('button', { name: /Warehouse Scanner Lockdown/ });
    assert.equal(await samplePolicy.count(), 0, 'sample policies must not render below the live editor');
    const summary = page.getByRole('region', { name: 'In plain words' });
    await summary.getByText('Camera: Disable', { exact: true }).waitFor();
    await page.getByRole('radiogroup', { name: 'Camera', exact: true }).getByRole('radio', { name: 'Enable' }).click();
    await summary.getByText('Camera: Enable', { exact: true }).waitFor();

    // Editing kiosk allowlist manually in RuleEditor keeps kiosk.items in sync (package-only 1:1).
    const kioskBox = page.getByLabel('Kiosk app package names, one per line');
    await kioskBox.fill('id.cendoryx.agent\ncom.android.chrome\ncom.sli.qc');
    const draftSaveResp = page.waitForResponse((r) => r.url().endsWith('/draft') && r.request().method() === 'PUT');
    await page.getByRole('button', { name: 'Save draft' }).click();
    await draftSaveResp;
    assert.deepEqual(state.rulesB.kiosk.allowlist, ['id.cendoryx.agent', 'com.android.chrome', 'com.sli.qc']);
    assert.deepEqual(state.rulesB.kiosk.items, [
      { type: 'package', package: 'com.android.chrome' },
      { type: 'package', package: 'com.sli.qc' },
    ]);

    await page.goto(`${dashboard}/#/policies`, { waitUntil: 'domcontentloaded' });
    await samplePolicy.waitFor();

    // Stage 3 E2E: Tenant Releases picker + prerequisites + planned_installs + incompatible_sdk + Releases approval RBAC + Device statuses.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/kiosk`, { waitUntil: 'domcontentloaded' });
    await page.getByLabel('Target group').waitFor({ timeout: 20000 });
    await page.getByLabel('Target group').selectOption(groupB);
    await page.getByRole('radiogroup', { name: 'Mode' }).getByRole('radio', { name: 'Multi-app' }).click();
    assert.equal(await page.getByRole('button', { name: /com\.sli\.unapproved/ }).count(), 0, 'unapproved release must NOT appear in Kiosk Builder');
    await page.getByRole('button', { name: /com\.sli\.qc/ }).click();
    await saveAndWait();
    assert.deepEqual(state.rulesB.kiosk.prerequisites, [{ for_type: 'package', package: 'com.sli.qc', release_id: relApproved }]);

    state.preflightMode = 'planned_installs';
    await page.getByRole('button', { name: 'Review & publish' }).click();
    await review.getByText('1 device(s) will install prerequisites before kiosk activates').waitFor({ timeout: 10000 });
    await review.getByRole('list', { name: 'Planned prerequisite installs' }).getByText('sha256:aaaaaaaaaaaa').waitFor();
    assert.equal(await review.getByRole('button', { name: 'Confirm publish' }).isDisabled(), false, 'planned_installs ready must enable Confirm publish');

    state.preflightMode = 'incompatible_sdk';
    await review.getByRole('button', { name: 'Re-check' }).click();
    await review.getByText('Incompatible device Android SDK').waitFor({ timeout: 10000 });
    assert.equal(await review.getByRole('button', { name: 'Confirm publish' }).isDisabled(), true, 'incompatible_sdk must disable Confirm publish');

    // Releases page: compatibility metadata + Approve/Revoke toggle for owner, hidden for helpdesk.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/releases`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Approved for Kiosk').first().waitFor({ timeout: 10000 });
    await page.getByText('SDK 26+ · arm64-v8a · v3 · Launchable').waitFor();
    await Promise.all([
      page.waitForResponse((r) => r.url().endsWith('/kiosk-approval') && r.request().method() === 'POST'),
      page.getByRole('button', { name: 'Revoke' }).click(),
    ]);
    assert.deepEqual(state.approvalCalls.at(-1), { id: relApproved, approved: false });

    state.role = 'helpdesk';
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.getByText('App catalog').first().waitFor({ timeout: 10000 });
    assert.equal(await page.getByRole('button', { name: 'Approve for Kiosk' }).count(), 0, 'helpdesk must NOT see Approve for Kiosk');
    assert.equal(await page.getByRole('button', { name: 'Revoke' }).count(), 0, 'helpdesk must NOT see Revoke');
    state.role = 'owner';

    // Device Detail: waiting vs failed distinct rendering.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${devZebra}`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Waiting for prerequisite app install', { exact: false }).first().waitFor({ timeout: 10000 });
    await page.locator('[title="waiting_prereq: com.sli.qc (attempt 1/3)"]').waitFor();

    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/devices/${devSamsung}`, { waitUntil: 'domcontentloaded' });
    await page.getByText('Prerequisite install failed: existing app has an incompatible signing certificate', { exact: false }).waitFor({ timeout: 10000 });
    await page.locator('[title="prereq_install_failed: INSTALL_FAILED_UPDATE_INCOMPATIBLE"]').waitFor();

    assert.equal(pageErrors.length, 0);
  } finally {
    await browser.close();
  }
  console.log('kiosk builder e2e: all checks passed');
})().catch((e) => { console.error(e); process.exitCode = 1; });
