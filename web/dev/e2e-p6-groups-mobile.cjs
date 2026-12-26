/*
 * P6 E2E harness: Group Detail Hub (5 tabs + 409 conflict + RBAC) and 375x812 mobile responsiveness.
 * Runs against built web/dist with an embedded local mock API server on 127.0.0.1.
 */
const assert = require('node:assert/strict')
const fs = require('node:fs')
const http = require('node:http')
const path = require('node:path')
const { chromium } = require('playwright-core')

const DIST = path.resolve(__dirname, '../dist')
const SCREENSHOT_DIR = process.env.P6_SCREENSHOT_DIR ? path.resolve(process.env.P6_SCREENSHOT_DIR) : ''

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
}

function createState() {
  return {
    role: 'owner',
    groupMode: 'kiosk',
    groupName: 'Packing Line',
    policyRevision: 3,
    publishedVersion: 2,
    hasDraft: false,
    injectConflictOnce: false,
    injectPublishPreflight422: false,
    delayDraftSaveMs: 0,
    publishedRules: {
      kiosk: {
        allowlist: ['com.company.wms'],
        items: [{ type: 'package', package: 'com.company.wms' }],
      },
      web_filter: { mode: 'off', domains: [] },
      apps: { blocked: [] },
    },
    draftRules: {
      kiosk: {
        allowlist: ['com.company.wms'],
        items: [{ type: 'package', package: 'com.company.wms' }],
      },
      web_filter: { mode: 'off', domains: [] },
      apps: { blocked: [] },
    },
    devices: [
      {
        id: 'dev-1',
        tenant_id: 'ten-1',
        site_id: 'site-1',
        group_id: 'grp-1',
        name: 'Scanner-01',
        serial_number: 'SN-001',
        platform: 'android',
        connection_state: 'online',
        policy_apply_state: 'applied',
        applied_policy_version: 2,
        policy_version_seen: 2,
        kiosk_paused_until: new Date(Date.now() + 15 * 60_000).toISOString(),
        last_seen_at: new Date().toISOString(),
        retired_at: null,
        control_available: true,
      },
      {
        id: 'dev-2',
        tenant_id: 'ten-1',
        site_id: 'site-1',
        group_id: 'grp-1',
        name: 'Tablet-02',
        serial_number: 'SN-002',
        platform: 'android',
        connection_state: 'offline',
        policy_apply_state: 'partial',
        policy_apply_error: 'policy_apply_pending',
        applied_policy_version: 1,
        policy_version_seen: 2,
        kiosk_paused_until: null,
        last_seen_at: new Date(Date.now() - 3600_000).toISOString(),
        retired_at: null,
        control_available: false,
      },
    ],
    commandsSent: [],
  }
}

function buildPolicyDetail(st) {
  const versions = []
  if (st.hasDraft) {
    versions.push({
      id: 'ver-draft',
      version_number: st.publishedVersion + 1,
      state: 'draft',
      rules: st.draftRules,
      created_at: '2026-06-01T00:00:00Z',
    })
  }
  versions.push({
    id: 'ver-pub',
    version_number: st.publishedVersion,
    state: 'published',
    rules: st.publishedRules,
    created_at: '2026-05-01T00:00:00Z',
  })
  return {
    id: 'pol-1',
    tenant_id: 'ten-1',
    group_id: 'grp-1',
    name: 'Packing Policy',
    revision: st.policyRevision,
    published_version: st.publishedVersion,
    has_draft: st.hasDraft,
    versions,
  }
}

function startMockServer(st) {
  const server = http.createServer((req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1')
    const p = url.pathname

    const send = (code, data) => {
      res.writeHead(code, { 'Content-Type': 'application/json; charset=utf-8' })
      res.end(JSON.stringify(data))
    }

    if (p.startsWith('/v1/')) {
      const chunks = []
      req.on('data', (c) => chunks.push(c))
      req.on('end', () => {
        const raw = Buffer.concat(chunks).toString('utf8')
        let body = {}
        try { body = raw ? JSON.parse(raw) : {} } catch { body = {} }

        if (req.method === 'GET' && p === '/v1/auth/me') {
          return send(200, {
            admin: {
              id: 'adm-1',
              email: 'admin@cendoryx.test',
              display_name: 'Admin P6',
              role: st.role,
              tenant_id: 'ten-1',
              tenant_name: 'PT Logistik Nusantara',
            },
          })
        }
        if (req.method === 'GET' && p === '/v1/tenant') {
          return send(200, { id: 'ten-1', name: 'PT Logistik Nusantara', edition: 'pro' })
        }
        if (req.method === 'GET' && p === '/v1/sites') {
          return send(200, {
            sites: [{
              id: 'site-1',
              tenant_id: 'ten-1',
              name: 'Gudang Bekasi',
              time_zone: 'Asia/Jakarta',
              latitude: -6.2383,
              longitude: 106.9756,
              created_at: '2026-01-01T00:00:00Z',
            }],
          })
        }
        if (req.method === 'GET' && p === '/v1/groups') {
          return send(200, {
            groups: [
              { id: 'grp-1', tenant_id: 'ten-1', site_id: 'site-1', name: st.groupName, device_mode: st.groupMode, created_at: '2026-01-01T00:00:00Z' },
              { id: 'grp-2', tenant_id: 'ten-1', site_id: 'site-1', name: 'Receiving Dock', device_mode: 'work_profile', created_at: '2026-01-02T00:00:00Z' },
            ],
          })
        }
        if (req.method === 'PATCH' && p.startsWith('/v1/groups/')) {
          if (body.name) st.groupName = body.name
          if (body.device_mode) st.groupMode = body.device_mode
          return send(200, { id: 'grp-1', tenant_id: 'ten-1', site_id: 'site-1', name: st.groupName, device_mode: st.groupMode, created_at: '2026-01-01T00:00:00Z' })
        }
        if (req.method === 'GET' && p === '/v1/policies') {
          return send(200, {
            policies: [{
              id: 'pol-1',
              tenant_id: 'ten-1',
              group_id: 'grp-1',
              name: 'Packing Policy',
              revision: st.policyRevision,
              published_version: st.publishedVersion,
              has_draft: st.hasDraft,
            }],
          })
        }
        if (req.method === 'GET' && p === '/v1/policies/pol-1') {
          return send(200, buildPolicyDetail(st))
        }
        if (req.method === 'PUT' && p === '/v1/policies/pol-1/draft') {
          const respondDraft = () => {
            if (st.injectConflictOnce) {
              st.injectConflictOnce = false
              st.policyRevision += 1
              return send(409, { error: { code: 'conflict', message: 'revision conflict' } })
            }
            if (body.revision == null || body.revision !== st.policyRevision) {
              return send(409, { error: { code: 'conflict', message: 'revision conflict' } })
            }
            st.draftRules = body.rules || {}
            st.hasDraft = true
            st.policyRevision += 1
            return send(200, buildPolicyDetail(st))
          }
          if (st.delayDraftSaveMs > 0) {
            return setTimeout(respondDraft, st.delayDraftSaveMs)
          }
          return respondDraft()
        }
        if (req.method === 'POST' && p === '/v1/policies/pol-1/publish') {
          if (body.revision == null || body.revision !== st.policyRevision) {
            return send(409, { error: { code: 'conflict', message: 'revision conflict' } })
          }
          if (st.injectPublishPreflight422) {
            const override = typeof st.injectPublishPreflight422 === 'object' ? st.injectPublishPreflight422 : {}
            st.injectPublishPreflight422 = false
            return send(422, {
              status: 'kiosk_preflight_failed',
              reason: 'kiosk preflight blocked',
              preflight: {
                ready: false,
                target_device_count: 1,
                satisfied_count: 0,
                offline_cached_count: 0,
                publish_blocked_reason: 'no_capable_target_devices',
                unmet_devices: [],
                ...override,
              },
            })
          }
          if (st.hasDraft) {
            st.publishedRules = st.draftRules
          }
          st.publishedVersion += 1
          st.hasDraft = false
          st.policyRevision += 1
          return send(200, buildPolicyDetail(st))
        }
        if (req.method === 'POST' && p === '/v1/policies/pol-1/kiosk-preflight') {
          return send(200, {
            ready: true,
            target_device_count: st.devices.length,
            satisfied_count: st.devices.length,
            offline_cached_count: 0,
            unmet_devices: [],
          })
        }
        if (req.method === 'GET' && p === '/v1/policies/pol-1/managed-config/schemas') {
          return send(200, { apps: [] })
        }
        if (req.method === 'GET' && p === '/v1/devices') {
          const gid = url.searchParams.get('group_id')
          const list = gid ? st.devices.filter((d) => d.group_id === gid) : st.devices
          return send(200, { devices: list, next_page_token: '' })
        }
        if (req.method === 'GET' && /^\/v1\/devices\/[^/]+$/.test(p)) {
          const id = p.split('/').pop()
          const d = st.devices.find((x) => x.id === id) || st.devices[0]
          return send(200, d)
        }
        if (req.method === 'GET' && /^\/v1\/devices\/[^/]+\/apps$/.test(p)) {
          return send(200, {
            apps: [
              { package: 'com.company.wms', label: 'WMS Scanner', version_name: '2.1.0', system: false },
              { package: 'com.whatsapp', label: 'WhatsApp', version_name: '2.24.1', system: false },
            ],
          })
        }
        if (req.method === 'POST' && /^\/v1\/devices\/[^/]+\/commands$/.test(p)) {
          const id = p.split('/')[3]
          st.commandsSent.push({ deviceId: id, type: body.type })
          if (body.type === 'resume_kiosk') {
            const dev = st.devices.find((x) => x.id === id)
            if (dev) dev.kiosk_paused_until = null
          }
          return send(201, { id: 'cmd-' + st.commandsSent.length, type: body.type, status: 'queued' })
        }
        if (req.method === 'GET' && (p === '/v1/apps' || p === '/v1/apps/releases' || p === '/v1/app-releases')) {
          return send(200, { apps: [], releases: [] })
        }
        if (req.method === 'GET' && p === '/v1/overview') {
          return send(200, {
            devices_online: 1,
            devices_offline: 1,
            devices_warning: 0,
            devices_danger: 0,
            devices_total: 2,
            sites_total: 1,
            groups_total: 2,
            alerts_open: 1,
            app_releases: 0,
          })
        }
        if (req.method === 'GET' && p === '/v1/alerts') {
          return send(200, { alerts: [] })
        }
        if (req.method === 'GET' && p.includes('commands')) {
          return send(200, { commands: [], next_page_token: '' })
        }
        if (req.method === 'GET' && p.includes('locations')) {
          return send(200, { device_id: p.split('/')[3] || 'dev-1', locations: [] })
        }
        if (req.method === 'GET' && (p.includes('enrollment') || p === '/v1/enrollment-tokens')) {
          return send(200, { tokens: [] })
        }
        if (req.method === 'GET' && p === '/v1/enrollment/config') {
          return send(200, { server_url: `http://${req.headers.host || '127.0.0.1'}` })
        }
        if (req.method === 'GET' && p === '/v1/license') {
          return send(200, { state: 'unlicensed', devices_used: 2, seats: null })
        }
        if (req.method === 'GET' && p === '/v1/settings') {
          return send(200, { offline_threshold_minutes: null, default_offline_threshold_minutes: 15, alert_email_to: null, alert_telegram_chat_id: null })
        }
        if (req.method === 'GET' && p === '/v1/instance/settings') {
          return send(200, { secrets_writable: false, smtp_password_set: false, telegram_bot_token_set: false, session_hours: 12, login_max_attempts: 5, login_lock_seconds: 60, login_lock_max_seconds: 900, login_ip_burst: 30, login_ip_per_minute: 120, dashboard_url: '', dashboard_internal_url: '', agent_host: '', agent_extra_hosts: '', trusted_proxies: '', enroll_per_token_per_minute: 10, enroll_global_per_minute: 60, custody_retention_days: 365, smtp_addr: '', smtp_from: '', smtp_user: '', alert_email_to: '', alert_telegram_chat_id: '' })
        }
        if (req.method === 'GET' && p === '/v1/instance/network') {
          return send(200, { interfaces: [], urls: [] })
        }
        if (req.method === 'GET' && p === '/v1/instance/agent-apk') {
          return send(200, { configured: false })
        }
        if (req.method === 'GET' && p === '/v1/auth/2fa') {
          return send(200, { two_factor_enabled: false })
        }
        return send(200, {})
      })
      return
    }

    const rel = p === '/' ? 'index.html' : p.replace(/^\/+/, '')
    let filePath = path.join(DIST, rel)
    if (!fs.existsSync(filePath) || fs.statSync(filePath).isDirectory()) {
      filePath = path.join(DIST, 'index.html')
    }
    const ext = path.extname(filePath)
    res.writeHead(200, { 'Content-Type': MIME[ext] || 'application/octet-stream' })
    fs.createReadStream(filePath).pipe(res)
  })

  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address()
      resolve({ server, baseUrl: `http://127.0.0.1:${addr.port}` })
    })
  })
}

async function main() {
  const st = createState()
  const { server, baseUrl } = await startMockServer(st)
  const browser = await chromium.launch()

  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 860 } })
    await context.addInitScript(() => {
      localStorage.setItem('cendoryx.mode', 'api')
      localStorage.setItem('cendoryx.lang', 'id')
    })
    const page = await context.newPage()
    const urlFor = (hashPath) => `${baseUrl}/?api=${encodeURIComponent(baseUrl)}#${hashPath}`

    // 1. Groups list -> click row -> Group Detail Hub + Sidebar nav tidy verification
    await page.goto(urlFor('/groups'), { waitUntil: 'networkidle' })
    const navText = await page.locator('aside').innerText()
    assert.ok(navText.includes('Grup & Aplikasi'), 'Sidebar must include Grup & Aplikasi')
    assert.ok(navText.includes('Perangkat'), 'Sidebar must include Perangkat')
    assert.equal(await page.locator('aside a[href="#/policies"]').count(), 0, 'Legacy /policies hidden from api nav')
    assert.equal(await page.locator('aside a[href="#/kiosk"]').count(), 0, 'Legacy /kiosk hidden from api nav')
    assert.equal(await page.locator('aside a[href="#/web-filter"]').count(), 0, 'Legacy /web-filter hidden from api nav')

    await page.getByRole('link', { name: /Packing Line/ }).click()
    await page.waitForSelector('h1:has-text("Packing Line")')
    assert.ok(page.url().includes('/groups/grp-1'), 'Navigated to /groups/grp-1')
    assert.ok(await page.getByText('Gudang Bekasi').first().isVisible(), 'Site shown in header')
    assert.ok(await page.getByRole('button', { name: 'Ubah nama' }).isVisible(), 'Owner sees Rename button')

    // 2. Kiosk tab: Mode lanjutan collapsed by default + save-then-publish 422 preflight stays visible
    const kioskAdv = page.getByTestId('kiosk-advanced-mode')
    await kioskAdv.waitFor()
    assert.equal(await kioskAdv.getAttribute('open'), null, 'Kiosk Mode lanjutan collapsed by default')
    await kioskAdv.locator('summary').click()
    assert.notEqual(await kioskAdv.getAttribute('open'), null, 'Kiosk Mode lanjutan expands on click')

    // Item 2: discard() resets rawAllowText in Mode lanjutan back to saved allowlist
    const rawAllowInput = page.getByLabel('Daftar aplikasi yang diizinkan (satu per baris)')
    assert.equal(await rawAllowInput.inputValue(), 'com.company.wms', 'Initial rawAllowText matches saved allowlist')
    await rawAllowInput.fill('com.company.wms\ncom.extra.scanner')
    assert.equal(await page.getByRole('button', { name: 'Buang', exact: true }).isDisabled(), false, 'Discard enabled after rawAllowText edit')
    await page.getByRole('button', { name: 'Buang', exact: true }).click()
    assert.equal(await rawAllowInput.inputValue(), 'com.company.wms', 'Discard resets rawAllowText to saved allowlist')
    assert.equal(await page.getByRole('button', { name: 'Buang', exact: true }).isDisabled(), true, 'Discard disabled after reset')

    // A one-app kiosk without an exit PIN warns in the review panel; typing a PIN removes it.
    // This group's one app already reads as single mode; a title edit makes the review available.
    await page.getByLabel('Header title').or(page.getByLabel('Judul header')).fill('PIN check')
    await page.getByRole('button', { name: /Tinjau & terbitkan/ }).click()
    await page.getByTestId('kiosk-no-exit-pin-warn').waitFor()
    await page.locator('input[type="password"]').fill('4321')
    await page.getByTestId('kiosk-no-exit-pin-warn').waitFor({ state: 'detached' })
    await page.getByRole('region', { name: /Tinjau dampak perubahan kiosk/i }).getByRole('button', { name: 'Batal' }).click()
    await page.getByRole('button', { name: 'Buang', exact: true }).click()

    // Medium 1: modify kiosk title, trigger Review -> Confirm publish -> Publish modal, server rejects 422 after draft save bumps revision.
    st.injectPublishPreflight422 = true
    const headerTitleInput = page.getByLabel('Header title').or(page.getByLabel('Judul header'))
    await headerTitleInput.fill('Station Alpha')
    await page.getByRole('button', { name: /Tinjau & terbitkan/ }).click()
    const reviewRegion = page.getByRole('region', { name: /Tinjau dampak perubahan kiosk/i })
    await reviewRegion.waitFor()
    await reviewRegion.getByRole('button', { name: /Konfirmasi terbitkan/i }).click()
    const kioskConfirmModal = page.getByRole('dialog', { name: /Terbitkan perubahan kebijakan/i })
    await kioskConfirmModal.waitFor()
    assert.ok(await kioskConfirmModal.getByTestId('publish-diff-sections').getByText('Kiosk').isVisible(), 'Publish modal lists Kiosk section')
    await kioskConfirmModal.getByRole('button', { name: 'Terbitkan kebijakan' }).click()
    const preflightAlert = page.getByRole('alert').filter({ hasText: /Belum ada perangkat Android aktif/i }).first()
    await preflightAlert.waitFor()
    await page.waitForTimeout(250)
    assert.equal(await preflightAlert.isVisible(), true, 'Preflight 422 alert must stay visible after save-then-publish revision bump')
    // Reset server draft to published baseline before testing cross-tab Apps + Web diff
    st.draftRules = JSON.parse(JSON.stringify(st.publishedRules))
    st.hasDraft = false
    st.policyRevision += 1
    await page.goto(urlFor('/groups/grp-1?tab=apps'), { waitUntil: 'networkidle' })
    await page.reload({ waitUntil: 'networkidle' })

    // 3. Apps tab: blocklist add + save draft + catalog shortcut
    const pkgInput = page.getByPlaceholder('com.example.aplikasi')
    await pkgInput.fill('com.example.game')
    await page.getByRole('button', { name: 'Blokir aplikasi' }).click()
    assert.ok(await page.getByText('com.example.game').isVisible(), 'Blocked pkg added to list')
    await page.getByRole('link', { name: /Kelola katalog aplikasi/ }).waitFor()
    await page.getByRole('button', { name: 'Simpan draf' }).click()
    await page.waitForTimeout(200)
    assert.deepEqual(st.draftRules.apps.blocked, ['com.example.game'], 'Apps blocked list saved in draft')

    // 4. Web tab: cross-tab draft badge (Apps), validation, publish diff modal (Apps + Web), reload persistence
    await page.getByRole('tab', { name: 'Web' }).click()
    const crossTabBadge = page.getByTestId('cross-tab-draft-badge')
    await crossTabBadge.waitFor()
    assert.ok((await crossTabBadge.innerText()).includes('Aplikasi'), 'Clean Web tab surfaces cross-tab draft in Aplikasi')

    await page.getByRole('radio', { name: 'Blokir domain dalam daftar' }).click()
    const domainBox = page.getByLabel('Daftar domain (satu per baris)')
    await domainBox.fill('*.bad.com')
    assert.ok(await page.getByText(/Baris 1/).isVisible(), 'Invalid domain line rejected')
    assert.equal(await page.getByRole('button', { name: 'Simpan draf' }).isDisabled(), true, 'Save disabled on invalid domain')

    await domainBox.fill('facebook.com\ntiktok.com')
    await page.getByRole('button', { name: 'Simpan draf' }).click()
    await page.waitForTimeout(200)
    // A kiosk 422 on another tab's publish still names the phone and says to update its app.
    st.injectPublishPreflight422 = {
      publish_blocked_reason: 'agent_upgrade_required',
      unmet_devices: [{ device_id: 'dev-1', device_name: 'Scanner-01', agent_version: '0.4.0', connection_state: 'online', reason: 'agent_unsupported', unmet_items: [] }],
    }
    await page.getByRole('button', { name: 'Terbitkan' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Terbitkan kebijakan' }).click()
    const upgradeAlert = page.getByRole('alert').filter({ hasText: /Scanner-01 v0\.4\.0/ })
    await upgradeAlert.waitFor()
    assert.match(await upgradeAlert.innerText(), /Perbarui aplikasi Cendoryx/)
    await page.getByRole('dialog').waitFor({ state: 'detached' })

    await page.getByRole('button', { name: 'Terbitkan' }).click()
    const webConfirmModal = page.getByRole('dialog', { name: /Terbitkan perubahan kebijakan/i })
    await webConfirmModal.waitFor()
    const diffPills = await webConfirmModal.getByTestId('publish-diff-sections').innerText()
    assert.ok(diffPills.includes('Aplikasi') && diffPills.includes('Web'), `Publish confirm modal lists Aplikasi and Web, got: ${diffPills}`)
    await webConfirmModal.getByRole('button', { name: 'Terbitkan kebijakan' }).click()
    await page.waitForTimeout(250)
    assert.equal(st.publishedRules.web_filter.mode, 'blocklist')
    assert.deepEqual(st.publishedRules.web_filter.domains, ['facebook.com', 'tiktok.com'])

    await page.goto(urlFor('/groups/grp-1?tab=web'), { waitUntil: 'networkidle' })
    assert.equal(await page.getByLabel('Daftar domain (satu per baris)').inputValue(), 'facebook.com\ntiktok.com')

    // 5. 409 revision conflict handling + Medium 2b unsaved dirty guard
    const prevRev = st.policyRevision
    st.injectConflictOnce = true
    await page.getByLabel('Daftar domain (satu per baris)').fill('youtube.com')
    await page.getByRole('button', { name: 'Simpan draf' }).click()
    const conflictAlert = page.getByRole('alert').filter({ hasText: /konflik|dimuat ulang/i })
    await conflictAlert.waitFor()
    assert.equal(st.policyRevision, prevRev + 1, 'Server bumped revision on simulated conflict')
    assert.deepEqual(st.publishedRules.web_filter.domains, ['facebook.com', 'tiktok.com'], '409 conflict must not overwrite existing rules')

    // Medium 2b: unsaved edits on Web tab -> switching tab asks Cancel / Discard / Save first
    await page.getByLabel('Daftar domain (satu per baris)').fill('reddit.com')
    await page.getByRole('tab', { name: 'Keamanan' }).click()
    const unsavedDlg = page.getByRole('dialog', { name: /Perubahan belum disimpan/i })
    await unsavedDlg.waitFor()
    await unsavedDlg.getByRole('button', { name: 'Batal' }).click()
    await unsavedDlg.waitFor({ state: 'detached' })
    assert.equal(await unsavedDlg.count(), 0, 'Cancel closes unsaved dialog')
    assert.equal(await page.getByLabel('Daftar domain (satu per baris)').inputValue(), 'reddit.com', 'Cancel preserves unsaved edit on Web tab')

    // Item 1 + Save first proceeds to Security tab cleanly (modal cannot be closed while policy.busy)
    await page.getByRole('tab', { name: 'Keamanan' }).click()
    await unsavedDlg.waitFor()
    st.delayDraftSaveMs = 500
    await unsavedDlg.getByRole('button', { name: 'Simpan dulu' }).click()
    assert.equal(await unsavedDlg.getByRole('button', { name: 'Batal' }).isDisabled(), true, 'Cancel button disabled during Simpan dulu')
    assert.equal(await unsavedDlg.getByRole('button', { name: 'Buang' }).isDisabled(), true, 'Discard button disabled during Simpan dulu')
    assert.equal(await unsavedDlg.getByRole('button', { name: 'Simpan dulu' }).isDisabled(), true, 'Save first button disabled during Simpan dulu')
    assert.equal(await unsavedDlg.getByRole('button', { name: /^(Tutup|Close)$/ }).isDisabled(), true, 'Close X button disabled during Simpan dulu')
    await page.keyboard.press('Escape')
    assert.equal(await unsavedDlg.isVisible(), true, 'Escape must not close unsaved modal while Simpan dulu is busy')
    await page.mouse.click(10, 10)
    assert.equal(await unsavedDlg.isVisible(), true, 'Backdrop click must not close unsaved modal while Simpan dulu is busy')
    await unsavedDlg.waitFor({ state: 'detached' })
    st.delayDraftSaveMs = 0
    assert.deepEqual(st.draftRules.web_filter.domains, ['reddit.com'], 'Save first saved Web draft before switching tab')

    // Also test leaving page guard + Discard
    await page.getByText('Kata sandi layar kunci').waitFor()
    await page.getByRole('radiogroup', { name: 'Tangkapan layar' }).getByRole('radio', { name: 'Blokir', exact: true }).click()
    await page.getByRole('link', { name: 'Grup', exact: true }).first().click()
    await unsavedDlg.waitFor()
    await unsavedDlg.getByRole('button', { name: 'Buang' }).click()
    await page.waitForTimeout(150)
    assert.ok(page.url().endsWith('#/groups') || page.url().includes('#/groups?'), 'Discard leaves group page after confirming')

    // Re-enter Security tab cleanly
    await page.goto(urlFor('/groups/grp-1?tab=security'), { waitUntil: 'networkidle' })
    await page.getByText('Kata sandi layar kunci').waitFor()
    assert.ok(await page.getByText('Kata sandi layar kunci').isVisible(), 'Indonesian term Kata sandi layar kunci visible')
    const secAdv = page.getByTestId('security-advanced-mode')
    assert.equal(await secAdv.getAttribute('open'), null, 'Security Mode lanjutan collapsed by default')
    await secAdv.locator('summary').click()
    assert.notEqual(await secAdv.getAttribute('open'), null, 'Security Mode lanjutan expands on click')

    // Toggle Tangkapan layar (screen_capture) -> Blokir
    await page.getByRole('radiogroup', { name: 'Tangkapan layar' }).getByRole('radio', { name: 'Blokir', exact: true }).click()
    await page.getByRole('button', { name: 'Simpan draf' }).click()
    await page.waitForTimeout(200)
    assert.equal(st.draftRules.screen_capture?.blocked, true, 'screen_capture saved to draft')

    // PR #22 Low: OEMConfig restrictions with __proto__ key preserves own property, serializes cleanly, and does not cause false dirty state
    await page.getByRole('button', { name: 'Aktifkan OEMConfig' }).click()
    await page.getByLabel('ID paket OEMConfig').fill('com.zebra.oemconfig.common')
    await page.getByLabel('Aturan JSON datar').fill('{"__proto__": "legacy", "b": 2, "a": true}')
    await page.getByRole('button', { name: 'Simpan draf' }).click()
    await page.waitForTimeout(200)
    assert.equal(
      Object.prototype.hasOwnProperty.call(st.draftRules.oem_config?.restrictions, '__proto__'),
      true,
      '__proto__ key must be preserved as own property on saved oem_config.restrictions',
    )
    assert.equal(st.draftRules.oem_config?.restrictions?.['__proto__'], 'legacy')

    await page.goto(urlFor('/groups/grp-1?tab=security'), { waitUntil: 'networkidle' })
    await page.getByLabel('Aturan JSON datar').waitFor()
    assert.equal(
      await page.getByRole('button', { name: 'Simpan draf' }).isDisabled(),
      true,
      'Loading saved oem_config with __proto__ must not trigger false dirty state',
    )
    const reloadedRestr = JSON.parse(await page.getByLabel('Aturan JSON datar').inputValue())
    assert.equal(Object.prototype.hasOwnProperty.call(reloadedRestr, '__proto__'), true)
    assert.equal(reloadedRestr['__proto__'], 'legacy')

    // Editing __proto__ value triggers dirty state, and Discard clears it
    await page.getByLabel('Aturan JSON datar').fill('{"__proto__": "updated", "b": 2, "a": true}')
    assert.equal(await page.getByRole('button', { name: 'Simpan draf' }).isDisabled(), false, 'Changing __proto__ value enables Simpan draf')
    await page.getByRole('button', { name: 'Buang' }).click()
    assert.equal(await page.getByRole('button', { name: 'Simpan draf' }).isDisabled(), true, 'Discard restores clean state')

    // 7. Devices tab: list, resume kiosk, move group modal, release device modal, RBAC
    await page.getByRole('tab', { name: 'Perangkat' }).click()
    await page.getByText('Scanner-01').waitFor()
    await page.getByText('Kiosk dijeda').waitFor()
    assert.equal(await page.getByText('Semua rule diterapkan').count(), 0, 'A paused kiosk must not read as fully applied')
    await page.getByRole('button', { name: 'Lanjutkan kiosk' }).click()
    await page.waitForTimeout(200)
    assert.ok(st.commandsSent.some((c) => c.deviceId === 'dev-1' && c.type === 'resume_kiosk'), 'resume_kiosk command dispatched')

    await page.getByRole('button', { name: 'Pindah grup' }).first().click()
    await page.getByRole('dialog').waitFor()
    await page.keyboard.press('Escape')
    await page.waitForTimeout(100)

    await page.getByRole('button', { name: 'Lepas perangkat' }).first().click()
    await page.getByRole('dialog').waitFor()
    await page.keyboard.press('Escape')
    await page.waitForTimeout(100)

    // Verify helpdesk hides org.manage header controls, viewer hides device actions
    st.role = 'helpdesk'
    await page.goto(urlFor('/groups/grp-1?tab=devices'), { waitUntil: 'networkidle' })
    await page.reload({ waitUntil: 'networkidle' })
    assert.equal(await page.getByRole('button', { name: 'Ubah nama' }).count(), 0, 'Helpdesk cannot rename group')
    assert.equal(await page.getByRole('button', { name: 'Hapus' }).count(), 0, 'Helpdesk cannot delete group')
    assert.equal(await page.getByRole('button', { name: 'Lepas perangkat' }).count(), 2, 'Helpdesk sees Release when commandable')

    st.role = 'viewer'
    await page.reload({ waitUntil: 'networkidle' })
    assert.equal(await page.getByRole('button', { name: 'Pindah grup' }).count(), 0, 'Viewer cannot move group')
    assert.equal(await page.getByRole('button', { name: 'Lepas perangkat' }).count(), 0, 'Viewer cannot release device')

    // Low 3: read-only viewer sees readOnlyNotice and disabled ExitPinControl / ManagedConfigEditor
    await page.goto(urlFor('/groups/grp-1?tab=apps'), { waitUntil: 'networkidle' })
    await page.getByText(/Hanya bisa dilihat/).first().waitFor()
    assert.ok(await page.getByText(/Hanya bisa dilihat/).first().isVisible(), 'Viewer sees readOnlyNotice on Apps tab')
    assert.equal(await page.getByLabel(/Perangkat referensi|Pilih perangkat/i).count(), 1, 'ManagedConfigEditor hides interactive device select for read-only viewer')
    await page.goto(urlFor('/groups/grp-1?tab=security'), { waitUntil: 'networkidle' })
    await page.getByText(/Hanya bisa dilihat/).first().waitFor()
    assert.ok(await page.getByText(/Hanya bisa dilihat/).first().isVisible(), 'Viewer sees readOnlyNotice on Security tab')
    assert.equal(await page.getByLabel('PIN keluar', { exact: true }).isDisabled(), true, 'ExitPinControl input disabled for viewer')

    // 8. 375x812 Mobile responsiveness + Drawer + Low 1 (focus outside & >= lg auto-close) + optional screenshots
    st.role = 'owner'
    if (SCREENSHOT_DIR) fs.mkdirSync(SCREENSHOT_DIR, { recursive: true })
    await page.setViewportSize({ width: 375, height: 812 })

    await page.goto(urlFor('/groups/grp-1?tab=kiosk'), { waitUntil: 'networkidle' })
    await page.reload({ waitUntil: 'networkidle' })
    if (SCREENSHOT_DIR) await page.screenshot({ path: path.join(SCREENSHOT_DIR, 'p6-mobile-group-detail.png') })

    const menuBtn = page.locator('button[aria-controls="mobile-nav-drawer"]')
    await menuBtn.waitFor()
    const box = await menuBtn.boundingBox()
    assert.ok(box && box.width >= 44 && box.height >= 44, `Menu button tap target must be >=44x44, got ${JSON.stringify(box)}`)

    await menuBtn.click()
    const drawer = page.locator('#mobile-nav-drawer')
    await drawer.waitFor()
    if (SCREENSHOT_DIR) await page.screenshot({ path: path.join(SCREENSHOT_DIR, 'p6-mobile-drawer.png') })

    // Low 1: CommandPalette open while drawer open -> Tab does not trap inside drawer, Escape closes CommandPalette first
    await page.keyboard.press('Control+k')
    const cmdkDialog = page.getByRole('dialog', { name: /Cari menu|Search menus/ })
    const cmdkInput = cmdkDialog.getByRole('combobox')
    await cmdkInput.waitFor()
    await page.waitForFunction(() => document.activeElement?.getAttribute('role') === 'combobox')
    await page.keyboard.press('Tab')
    const activeInDrawer = await page.evaluate(() => {
      const d = document.getElementById('mobile-nav-drawer')
      return Boolean(d && d.contains(document.activeElement))
    })
    assert.equal(activeInDrawer, false, 'Drawer focus trap must not intercept Tab when focus is outside drawer')
    await page.keyboard.press('Escape')
    await cmdkDialog.waitFor({ state: 'hidden' })
    assert.equal(await drawer.isVisible(), true, 'Drawer must stay open after CommandPalette closes')

    // Low 1: resizing viewport >= 1024px auto-closes drawer
    await page.setViewportSize({ width: 1280, height: 860 })
    await drawer.waitFor({ state: 'detached' })
    assert.equal(await drawer.count(), 0, 'Drawer auto-closes when viewport becomes >= lg')
    await page.setViewportSize({ width: 375, height: 812 })

    // Escape closes drawer
    await menuBtn.click()
    await drawer.waitFor()
    await page.keyboard.press('Escape')
    assert.equal(await drawer.count(), 0, 'Escape closes mobile drawer')

    // Backdrop click closes drawer
    await menuBtn.click()
    await drawer.waitFor()
    await page.mouse.click(350, 400)
    assert.equal(await drawer.count(), 0, 'Backdrop click closes mobile drawer')

    // Clicking nav link navigates & closes drawer
    await menuBtn.click()
    await drawer.waitFor()
    await drawer.getByRole('link', { name: 'Perangkat', exact: true }).click()
    await page.waitForTimeout(150)
    assert.equal(await drawer.count(), 0, 'Nav link click auto-closes mobile drawer')
    assert.ok(page.url().includes('/devices'), 'Drawer nav navigated to /devices')

    // Check zero horizontal overflow across all main pages + all 5 group hub tabs
    const routesToCheck = [
      '/overview',
      '/groups',
      '/groups/grp-1?tab=kiosk',
      '/groups/grp-1?tab=apps',
      '/groups/grp-1?tab=web',
      '/groups/grp-1?tab=security',
      '/groups/grp-1?tab=devices',
      '/devices',
      '/devices/dev-1',
      '/enrollment',
      '/alerts',
      '/settings',
    ]
    for (const r of routesToCheck) {
      await page.goto(urlFor(r), { waitUntil: 'networkidle' })
      const metrics = await page.evaluate(() => ({
        scrollWidth: document.documentElement.scrollWidth,
        innerWidth: window.innerWidth,
        hasCrash: document.body.innerText.includes('Something went wrong!'),
      }))
      assert.equal(metrics.hasCrash, false, `Route crashed with ErrorBoundary on ${r}`)
      assert.ok(
        metrics.scrollWidth <= metrics.innerWidth,
        `Horizontal overflow on ${r}: scrollWidth=${metrics.scrollWidth} > innerWidth=${metrics.innerWidth}`,
      )
    }

    console.log('E2E P6 passed: all 5 group tabs, 409 conflict, RBAC, mobile drawer, and 0-overflow across 12 routes.')
  } finally {
    await browser.close()
    server.close()
  }
}

main().catch((err) => {
  console.error(err)
  process.exit(1)
})
