#!/usr/bin/env node
// Functional E2E verification for RuleEditor exposing, editing, and saving
// `web_filter` and `location` rules with synthetic API fixtures (no backend/devices).
//
//   pnpm build && node dev/e2e-ruleeditor-webfilter-location.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright-core');

const DIST_DIR = path.resolve(__dirname, '../dist');
const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.json': 'application/json; charset=utf-8',
};

function startStaticServer(dir) {
  return new Promise((resolve, reject) => {
    const server = http.createServer((req, res) => {
      const pathname = decodeURIComponent(new URL(req.url, 'http://127.0.0.1').pathname);
      const rel = pathname.replace(/^\/+/, '');
      const file = path.join(dir, rel || 'index.html');
      if (!file.startsWith(dir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
        res.writeHead(404).end('not found');
        return;
      }
      res.writeHead(200, { 'content-type': MIME[path.extname(file)] || 'application/octet-stream' });
      fs.createReadStream(file).pipe(res);
    });
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve({ server, url: `http://127.0.0.1:${addr.port}` });
    });
  });
}

// Mirrors server/internal/policyrules/policyrules.go validDomain + validateWebFilter + validateLocation.
function validDomain(d) {
  if (typeof d !== 'string' || d === '' || d.length > 253) return false;
  const labels = d.split('.');
  if (labels.length < 2) return false;
  return labels.every((l) => l.length >= 1 && l.length <= 63 && /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(l));
}

function validateServerRules(rules) {
  if (!rules || typeof rules !== 'object' || Array.isArray(rules)) return 'rules must be a single JSON object';
  if ('wifi' in rules) return 'unknown rule "wifi"';
  if ('location' in rules) {
    const loc = rules.location;
    if (!loc || typeof loc !== 'object' || Array.isArray(loc)) return 'location must be a JSON object';
    const keys = Object.keys(loc);
    if (keys.some((k) => k !== 'mode')) return `location unknown field "${keys.find((k) => k !== 'mode')}"`;
    if (loc.mode !== 'on' && loc.mode !== 'off') return 'location mode must be on or off';
  }
  if ('web_filter' in rules) {
    const wf = rules.web_filter;
    if (!wf || typeof wf !== 'object' || Array.isArray(wf)) return 'web_filter must be a JSON object';
    const keys = Object.keys(wf);
    if (keys.some((k) => k !== 'mode' && k !== 'domains')) return `web_filter unknown field "${keys.find((k) => k !== 'mode' && k !== 'domains')}"`;
    if (wf.mode !== 'off' && wf.mode !== 'blocklist' && wf.mode !== 'allowlist') return 'web_filter mode must be off, blocklist or allowlist';
    if (!Array.isArray(wf.domains)) return 'web_filter domains is required (an empty array means no list)';
    if (wf.domains.length > 100) return 'web_filter domains must hold at most 100 entries';
    for (const d of wf.domains) {
      if (!validDomain(d)) return `web_filter domain "${d}" is not a valid domain name`;
    }
  }
  return null;
}

(async () => {
  const externalUrl = process.env.CENDORYX_RULEEDITOR_TEST_URL;
  const srv = externalUrl ? null : await startStaticServer(DIST_DIR);
  const dashboard = externalUrl || srv.url;
  const browser = await chromium.launch({ channel: 'chrome', headless: true });

  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    const groupId = '00000000-0000-0000-0000-000000000101';
    const policyId = '00000000-0000-0000-0000-000000000201';
    const state = {
      revision: 2,
      publishedVersion: 1,
      hasDraft: true,
      publishedRules: { camera: { disabled: true } },
      draftRules: {
        camera: { disabled: true },
        location: { mode: 'on' },
        web_filter: { mode: 'blocklist', domains: ['blocked.example'] },
      },
      draftSaves: [],
    };

    const policyDetail = () => ({
      id: policyId,
      group_id: groupId,
      name: 'Warehouse Policy',
      revision: state.revision,
      published_version: state.publishedVersion,
      has_draft: state.hasDraft,
      created_at: '2026-11-26T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
      versions: [
        { id: 'v1', version_number: 1, state: 'published', rules: state.publishedRules, published_at: '2026-11-26T00:00:00Z', created_at: '2026-11-26T00:00:00Z' },
        ...(state.hasDraft ? [{ id: 'd2', version_number: 2, state: 'draft', rules: state.draftRules, created_at: '2026-12-01T00:00:00Z' }] : []),
      ],
    });

    await page.route('**/v1/**', async (route) => {
      const req = route.request();
      const url = new URL(req.url());
      const p = url.pathname;
      const method = req.method();
      if (p === '/v1/auth/me') {
        return route.fulfill({ json: { admin: { id: 'a1', tenant_id: 't1', role: 'owner', email: 'owner@example.invalid', display_name: 'Owner' } } });
      }
      if (p === '/v1/policies' && method === 'GET') {
        return route.fulfill({ json: {
          policies: [{
            id: policyId, group_id: groupId, name: 'Warehouse Policy',
            revision: state.revision, published_version: state.publishedVersion, has_draft: state.hasDraft,
            created_at: '2026-11-26T00:00:00Z', updated_at: '2026-12-01T00:00:00Z',
          }],
          next_page_token: '',
        } });
      }
      if (p === `/v1/policies/${policyId}` && method === 'GET') {
        return route.fulfill({ json: policyDetail() });
      }
      if (p === `/v1/policies/${policyId}/draft` && method === 'PUT') {
        const body = req.postDataJSON();
        assert.equal(body.revision, state.revision, 'PUT /draft must send current revision');
        const err = validateServerRules(body.rules);
        if (err) {
          return route.fulfill({ status: 400, json: { status: 'invalid_request', reason: `rules rejected: ${err}` } });
        }
        state.revision++;
        state.hasDraft = true;
        state.draftRules = body.rules;
        state.draftSaves.push(body.rules);
        return route.fulfill({ status: 200, json: policyDetail() });
      }
      return route.fulfill({ json: { status: 'ok' } });
    });

    // 1. Existing draft policy with location + web_filter loads cleanly in RuleEditor.
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}#/policies`, { waitUntil: 'domcontentloaded' });
    const locGroup = page.getByRole('radiogroup', { name: 'Location collection', exact: true });
    const wfGroup = page.getByRole('radiogroup', { name: 'Web filter (DNS)', exact: true });
    const domainsBox = page.getByLabel('Domains, one per line', { exact: true });
    const summary = page.getByRole('region', { name: 'In plain words' });

    await locGroup.waitFor({ timeout: 15000 });
    assert.equal(await locGroup.getByRole('radio', { name: 'Collect', exact: true }).getAttribute('aria-checked'), 'true');
    assert.equal(await wfGroup.getByRole('radio', { name: 'Block list', exact: true }).getAttribute('aria-checked'), 'true');
    assert.equal(await domainsBox.inputValue(), 'blocked.example');
    assert.equal(await page.getByText('keys this editor does not know', { exact: false }).count(), 0, 'web_filter and location must not fall into rawPreserved');
    await summary.getByText('Location is collected', { exact: true }).waitFor();
    await summary.getByText('Web access is blocked for 1 domains', { exact: true }).waitFor();

    // 2. Edit domains interactively with Enter + scheme/path normalization, switch to Allow list, and toggle Location -> Do not collect.
    await domainsBox.click();
    await page.keyboard.press('End');
    await page.keyboard.press('Enter');
    await page.keyboard.type('https://Wikipedia.org/wiki/Main');
    await wfGroup.getByRole('radio', { name: 'Allow list', exact: true }).click();
    await locGroup.getByRole('radio', { name: 'Do not collect', exact: true }).click();

    await summary.getByText('no location tracking', { exact: true }).waitFor();
    await summary.getByText('web limited to 2 domains', { exact: true }).waitFor();

    // 3. Save draft -> HTTP 200, rules persisted, Publish enabled.
    await page.getByRole('button', { name: 'Save draft', exact: true }).click();
    await page.getByText('Draft saved.', { exact: true }).waitFor({ timeout: 10000 });
    assert.equal(state.draftSaves.length, 1);
    assert.deepEqual(state.draftSaves[0], {
      camera: { disabled: true },
      location: { mode: 'off' },
      web_filter: { mode: 'allowlist', domains: ['blocked.example', 'wikipedia.org'] },
    });
    assert.equal('wifi' in state.draftSaves[0], false, 'wifi must not be exposed or saved');
    assert.equal(await page.getByRole('button', { name: 'Publish', exact: true }).isDisabled(), false);

    // 4. Reload -> persisted draft reloads accurately.
    await page.reload({ waitUntil: 'domcontentloaded' });
    await locGroup.waitFor({ timeout: 15000 });
    assert.equal(await locGroup.getByRole('radio', { name: 'Do not collect', exact: true }).getAttribute('aria-checked'), 'true');
    assert.equal(await wfGroup.getByRole('radio', { name: 'Allow list', exact: true }).getAttribute('aria-checked'), 'true');
    assert.equal(await domainsBox.inputValue(), 'blocked.example\nwikipedia.org');

    // 5. Remove both rules, save -> absent; then re-enable from Device default and save.
    const locRow = locGroup.locator('xpath=ancestor::div[contains(@class,"min-h-")]').first();
    const wfRow = wfGroup.locator('xpath=ancestor::div[contains(@class,"min-h-")]').first();
    await locRow.getByRole('button', { name: 'Remove', exact: true }).click();
    await wfRow.getByRole('button', { name: 'Remove', exact: true }).click();
    await page.getByRole('button', { name: 'Save draft', exact: true }).click();
    await page.getByText('Draft saved.', { exact: true }).waitFor({ timeout: 10000 });
    assert.deepEqual(state.draftSaves[1], { camera: { disabled: true } });

    await locGroup.getByRole('radio', { name: 'Collect', exact: true }).click();
    await wfGroup.getByRole('radio', { name: 'Block list', exact: true }).click();
    await domainsBox.fill('ads.example.com');
    await page.getByRole('button', { name: 'Save draft', exact: true }).click();
    await page.getByText('Draft saved.', { exact: true }).waitFor({ timeout: 10000 });
    assert.deepEqual(state.draftSaves[2], {
      camera: { disabled: true },
      location: { mode: 'on' },
      web_filter: { mode: 'blocklist', domains: ['ads.example.com'] },
    });

    // 6. Server validation rejection (wildcard) surfaces in role="alert" without mutating stored draft.
    await domainsBox.fill('*.example.com');
    await page.getByRole('button', { name: 'Save draft', exact: true }).click();
    await page.getByRole('alert').filter({ hasText: 'not a valid domain name' }).waitFor({ timeout: 10000 });
    assert.equal(state.draftSaves.length, 3);

    assert.equal(pageErrors.length, 0, `unexpected page errors: ${pageErrors.join('; ')}`);
    console.log('ruleeditor web_filter + location e2e: all checks passed');
  } finally {
    await browser.close();
    if (srv) await new Promise((resolve) => srv.server.close(resolve));
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
