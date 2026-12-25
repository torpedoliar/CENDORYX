#!/usr/bin/env node
// Self-contained Playwright harness (stubbed API): on an Essential license every Professional
// screen says which edition opens it; on Professional none of those notes appear.
//
// Usage (from web/, after `VITE_API_BASE=. pnpm build`):  node dev/e2e-edition-lock.cjs
const assert = require('node:assert/strict')
const fs = require('node:fs')
const http = require('node:http')
const path = require('node:path')
const { chromium } = require('playwright-core')

const DIST = path.resolve(__dirname, '../dist')
const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.woff': 'font/woff' }
const PRO = ['kiosk_multi', 'app_catalog', 'web_filter', 'shift_mode', 'oem_config', 'location', 'file_push', 'export', 'windows_agent']

let locked = []
let state = 'valid'
const group = { id: 'grp-1', tenant_id: 'ten-1', site_id: 'site-1', name: 'Packing', device_mode: 'dedicated', created_at: '2026-01-01T00:00:00Z' }
const policy = { id: 'pol-1', group_id: 'grp-1', name: 'Packing', revision: 1, published_version: 1, has_draft: false }
const rules = { kiosk: { allowlist: ['com.company.wms'], items: [{ type: 'package', package: 'com.company.wms' }], layout: { mode: 'single' } } }
// What a Professional customer had published before moving down: it can be removed, not typed.
const kept = { web_filter: { mode: 'blocklist', domains: ['a.example.com', 'b.example.com'] }, oem_config: { package: 'com.zebra.oemconfig.common', restrictions: { scan: true } } }
let published = rules

function answer(p) {
  if (p === '/v1/auth/me') return { admin: { id: 'a1', email: 'o@example.com', display_name: 'Owner', role: 'owner', tenant_id: 'ten-1', tenant_name: 'PT Uji' } }
  if (p === '/v1/license') return { configured: true, state, edition: locked.length > 2 ? 'essential' : 'professional', devices_used: 0, locked_features: locked }
  if (p === '/v1/tenant') return { id: 'ten-1', name: 'PT Uji' }
  if (p === '/v1/sites') return { sites: [{ id: 'site-1', tenant_id: 'ten-1', name: 'Gudang', time_zone: 'Asia/Jakarta' }], next_page_token: '' }
  if (p === '/v1/groups') return { groups: [group], next_page_token: '' }
  if (p === '/v1/policies') return { policies: [policy], next_page_token: '' }
  if (p === '/v1/policies/pol-1') return { ...policy, versions: [{ id: 'v1', version_number: 1, state: 'published', rules: published, created_at: '2026-01-01T00:00:00Z' }] }
  if (p === '/v1/devices') return { devices: [], next_page_token: '' }
  if (p === '/v1/operators') return { operators: [], next_page_token: '' }
  if (p === '/v1/apps') return { releases: [], apps: [], next_page_token: '' }
  return null
}

const server = http.createServer((req, res) => {
  const p = new URL(req.url, 'http://x').pathname
  if (p.startsWith('/v1/')) {
    const body = answer(p)
    res.writeHead(body ? 200 : 404, { 'Content-Type': 'application/json' })
    return res.end(JSON.stringify(body ?? { status: 'not_found', reason: 'not found' }))
  }
  let file = path.join(DIST, p)
  if (!file.startsWith(DIST) || !fs.existsSync(file) || fs.statSync(file).isDirectory()) file = path.join(DIST, 'index.html')
  res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] ?? 'application/octet-stream' })
  fs.createReadStream(file).pipe(res)
})

// page path -> notes that must be there on Essential
const SCREENS = [
  ['/groups', ['shift_mode']],
  ['/groups/grp-1?tab=kiosk', ['kiosk_multi']],
  ['/groups/grp-1?tab=web', ['web_filter']],
  ['/groups/grp-1?tab=security', ['location', 'oem_config']],
  ['/web-filter', ['web_filter']],
  ['/custody', ['shift_mode']],
  ['/reports', ['shift_mode', 'export']],
  ['/operators', ['shift_mode']],
  ['/releases', ['app_catalog']],
  ['/enrollment', ['windows_agent']],
  ['/organization', ['geofence']],
]

;(async () => {
  assert.ok(fs.existsSync(path.join(DIST, 'index.html')), 'build web/dist first')
  await new Promise((r) => server.listen(0, '127.0.0.1', r))
  const origin = 'http://127.0.0.1:' + server.address().port
  const browser = await chromium.launch()
  let failures = 0
  try {
    for (const [edition, list] of [['essential', [...PRO, 'remote_view', 'geofence']], ['professional', ['remote_view', 'geofence']]]) {
      locked = list
      const page = await (await browser.newContext({ viewport: { width: 1280, height: 900 } })).newPage()
      const errors = []
      page.on('pageerror', (e) => errors.push(e.message))
      for (const [screen, notes] of SCREENS) {
        await page.goto(`${origin}/?api=${encodeURIComponent(origin)}#${screen}`, { waitUntil: 'networkidle' })
        for (const feature of notes) {
          const want = locked.includes(feature)
          const note = page.getByTestId('edition-lock-' + feature).first()
          if (want) await note.waitFor({ timeout: 5000 }).catch(() => {})
          const got = await note.isVisible()
          if (got !== want) failures++
          console.log(`${got === want ? 'ok  ' : 'FAIL'} ${edition} ${screen} ${feature} note=${got}`)
        }
      }
      if (errors.length) { failures++; console.log('FAIL page errors:', errors.slice(0, 3)) }
      await page.context().close()
    }

    const fresh = async () => (await browser.newContext({ viewport: { width: 1280, height: 900 } })).newPage()
    let page = await fresh()
    const open = (screen) => page.goto(`${origin}/?api=${encodeURIComponent(origin)}#${screen}`, { waitUntil: 'networkidle' })
    const check = (ok, name) => { if (!ok) failures++; console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}`) }
    published = kept
    locked = [...PRO, 'remote_view', 'geofence']
    await open('/groups/grp-1?tab=web')
    const list = page.getByTestId('locked-domains')
    await list.waitFor({ timeout: 5000 }).catch(() => {})
    check(await list.locator('li').count() === 2 && await page.locator('textarea').count() === 0, 'locked domains are listed, not typed')
    if (await list.count()) await list.locator('button').first().click()
    check(await list.locator('li').count() === 1, 'a locked domain can be removed')
    // A new page: the unsaved domain removal would otherwise hold the navigation.
    await page.context().close()
    page = await fresh()
    await open('/groups/grp-1?tab=security')
    const oem = page.getByRole('textbox', { name: /Aturan JSON datar|Restrictions JSON/ })
    await oem.waitFor({ timeout: 5000 }).catch(() => {})
        check(await oem.getAttribute('readonly', { timeout: 1000 }).catch(() => null) !== null, 'locked OEMConfig cannot be typed')

    // A license in force names the edition; a lapsed one names its own problem.
    const lapsed = { expired: /Lisensi sudah berakhir|license has ended/, revoked: /sudah dibatalkan|been cancelled/, invalid: /tidak sah|not valid/, unlicensed: /Belum ada lisensi|no active license/ }
    published = rules
    for (const [name, text] of [['valid', /Professional/], ['grace', /Professional/], ...Object.entries(lapsed)]) {
      state = name
      locked = name in lapsed ? ['app_catalog', 'file_push', 'remote_view', 'geofence', 'shift_mode'] : [...PRO, 'remote_view', 'geofence']
      await page.context().close()
      page = await fresh()
      await open('/releases')
      const note = page.getByTestId('edition-lock-app_catalog').first()
      await note.waitFor({ timeout: 5000 }).catch(() => {})
      const said = await note.innerText({ timeout: 1000 }).catch(() => '')
      check(text.test(said) && (name in lapsed) === !/Professional|Enterprise/.test(said), `${name}: note says "${said}"`)
      await open('/groups')
      const option = page.locator('option[value="shared_login"]').first()
      await option.waitFor({ state: 'attached', timeout: 5000 }).catch(() => {})
      const label = await option.textContent({ timeout: 1000 }).catch(() => '')
      check((name in lapsed) === !/Professional/.test(label), `${name}: shared mode option says "${label}"`)
      if (name in lapsed) {
        // Reading history stays open on a lapsed license.
        for (const screen of ['/custody', '/reports']) {
          await open(screen)
          check(await page.getByTestId('edition-lock-shift_mode').count() === 0, `${name} license keeps ${screen} readable`)
        }
      }
    }
    await page.context().close()
  } finally {
    await browser.close()
    server.close()
  }
  if (failures) { console.log(`edition-lock e2e: ${failures} failures`); process.exit(1) }
  console.log('edition-lock e2e: all checks passed')
})()
