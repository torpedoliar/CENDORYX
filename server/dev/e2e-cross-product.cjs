#!/usr/bin/env node
// Cross-product E2E: real License Server + real MDM binaries (with the embedded dashboard),
// a throw-away PostgreSQL, real Chrome, no stubbed responses. The only stand-in is the phone:
// it enrolls through the real agent listener over TLS with the issued token.
//
// Everything runs in containers this script creates and removes (names e2ex-*): the License
// Server only issues Kode Koneksi for an https address, so a TLS proxy (dev/devproxy) sits in
// front of it and the MDM trusts its throw-away certificate through SSL_CERT_FILE (Linux).
//
//   E2E_BIN    directory with linux builds: central, mdm (web/dist in webui/site), devproxy
//   E2E_APK    signed test APK (go run ./dev/testapk <out.apk>)
//   E2E_SHOTS  screenshot directory (optional)
//   E2E_IMAGE  image with PostgreSQL 16 and openssl (default postgres:16)
//
//   node dev/e2e-cross-product.cjs
const assert = require('node:assert/strict')
const { execFileSync, spawnSync } = require('node:child_process')
const crypto = require('node:crypto')
const fs = require('node:fs')
const https = require('node:https')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require(path.resolve(__dirname, '../../web/node_modules/playwright-core'))

const { E2E_BIN: bin, E2E_APK: apk, E2E_SHOTS: shots } = process.env
assert.ok(bin && apk, 'set E2E_BIN and E2E_APK')
const image = process.env.E2E_IMAGE || 'postgres:16'
const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cendoryx-e2e-cross-'))
const server = path.resolve(__dirname, '..')
const AGENT_HOST = 'mdm.e2e.test'
const DASHBOARD_HOST = 'app.e2e.test' // a separate host, as behind a public-certificate proxy, so the QR is not locked
const LS_HOST = 'ls.e2e.test'
const run = 'e2ex-' + crypto.randomBytes(3).toString('hex')
const dbPass = 'local-development-only'
const opPass = 'e2e-operator-password-2026'
const adminEmail = 'owner@e2e.example'
const adminPass = 'e2e-mdm-admin-password'
const containers = []
const pageErrors = []
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const ok = (label) => console.log('ok  ', label)
if (shots) fs.mkdirSync(shots, { recursive: true })

// ---------- infrastructure ----------
const docker = (args, options = {}) => execFileSync('docker', args, { encoding: 'utf8', stdio: ['pipe', 'pipe', 'pipe'], ...options }).trim()
// create + cp + start: no bind mounts, so the same commands work on Windows and Linux.
function container(name, { entry, args = [], env = {}, ports = [], files = {}, alias, extra = [] }) {
  const full = `${run}-${name}`
  containers.push(full)
  docker(['create', '--name', full, '--network', run, ...(alias ? ['--network-alias', alias] : []), ...extra,
    ...ports.flatMap(([host, inside]) => ['-p', `127.0.0.1:${host}:${inside}`]),
    ...Object.entries(env).flatMap(([k, v]) => ['-e', `${k}=${v}`]),
    ...(entry ? ['--entrypoint', entry] : []), image, ...args])
  for (const [from, to] of Object.entries(files)) docker(['cp', from, `${full}:${to}`])
  docker(['start', full])
  return full
}
const psql = (db, input) => docker(['exec', '-i', '-e', 'PGOPTIONS=-c client_min_messages=warning', `${run}-pg`, 'psql', '-v', 'ON_ERROR_STOP=1', '-q', '-t', '-A', '-U', 'cendoryx_migrator', '-d', db], { input })
function makeDB(name, migrations, extra = []) {
  psql('postgres', `CREATE DATABASE ${name};`)
  const dir = path.join(server, migrations)
  for (const f of [...fs.readdirSync(dir).filter((f) => f.endsWith('.sql')).sort().map((f) => path.join(dir, f)), ...extra]) psql(name, fs.readFileSync(f))
}
const dbURL = (user, db) => `postgres://${user}:${dbPass}@pg:5432/${db}?sslmode=disable`
async function ready(base) {
  for (let i = 0; i < 120; i++) {
    if ((await fetch(base + '/readyz', { signal: AbortSignal.timeout(1000) }).catch(() => null))?.ok) return
    await sleep(250)
  }
  throw new Error('not ready: ' + base)
}
const cert = path.join(root, 'ls.crt')
const certKey = path.join(root, 'ls.key')
async function startInfra() {
  docker(['network', 'create', run])
  container('pg', { alias: 'pg', env: { POSTGRES_USER: 'cendoryx_migrator', POSTGRES_PASSWORD: dbPass }, extra: ['--tmpfs', '/var/lib/postgresql/data'] })
  for (let i = 0; ; i++) {
    // -h 127.0.0.1: the image's init-time server listens on the socket only.
    try { docker(['exec', `${run}-pg`, 'pg_isready', '-h', '127.0.0.1', '-U', 'cendoryx_migrator']); break } catch (e) { if (i > 60) throw e; await sleep(500) }
  }
  docker(['exec', `${run}-pg`, 'openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-keyout', '/tmp/ls.key', '-out', '/tmp/ls.crt', '-subj', `/CN=${LS_HOST}`, '-addext', `subjectAltName=DNS:${LS_HOST}`])
  docker(['cp', `${run}-pg:/tmp/ls.crt`, cert])
  docker(['cp', `${run}-pg:/tmp/ls.key`, certKey])
  container('proxy', {
    alias: LS_HOST, entry: '/tmp/devproxy', files: { [path.join(bin, 'devproxy')]: '/tmp/devproxy', [cert]: '/tmp/ls.crt', [certKey]: '/tmp/ls.key' },
    args: ['-cert', '/tmp/ls.crt', '-key', '/tmp/ls.key', '-http', `0.0.0.0:8443=http://ls:8080`, '-http', `0.0.0.0:8444=http://ls2:8080`],
  })
}

// ---------- TOTP: every step is single use on the server ----------
function totp(secret, step) {
  const bits = [...secret.replace(/=+$/, '')].map((c) => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')).join('')
  const ctr = Buffer.alloc(8)
  ctr.writeBigUInt64BE(BigInt(step))
  const h = crypto.createHmac('sha1', Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)))).update(ctr).digest()
  return String((h.readUInt32BE(h[19] & 15) & 0x7fffffff) % 1000000).padStart(6, '0')
}
async function nextTotp(ls) {
  const step = Math.max(Math.floor(Date.now() / 30000), ls.lastStep + 1)
  while (step > Math.floor(Date.now() / 30000) + 1) await sleep(1000)
  ls.lastStep = step
  return totp(ls.secret, step)
}

// ---------- browser ----------
let browser
async function newPage(lang) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 }, acceptDownloads: true, locale: 'id-ID' })
  if (lang) await context.addInitScript((l) => localStorage.setItem('cendoryx.lang', l), lang)
  const page = await context.newPage()
  page.setDefaultTimeout(20000)
  page.on('pageerror', (e) => pageErrors.push(e.stack || String(e)))
  return page
}
let shotNo = 0
let current
// The viewport is grown to the page height instead of fullPage, which tears fixed sidebars and dialogs.
async function shot(page, name) {
  if (!shots) return
  const size = page.viewportSize()
  await page.setViewportSize({ width: size.width, height: Math.max(size.height, await page.evaluate(() => document.documentElement.scrollHeight)) })
  await page.screenshot({ path: path.join(shots, `${String(++shotNo).padStart(2, '0')}-${name}.png`) })
  await page.setViewportSize(size)
}
const api = (page, route) => page.evaluate(async (r) => {
  const res = await fetch(r, { credentials: 'include' })
  return { status: res.status, body: await res.json().catch(() => null) }
}, route)

// ---------- License Server ----------
async function startLS(name, port, publicPort) {
  const db = `e2e_x_${name}`
  makeDB(db, 'migrations-central')
  const url = `http://127.0.0.1:${port}`
  const box = container(name, {
    alias: name, entry: '/tmp/central', files: { [path.join(bin, 'central')]: '/tmp/central' }, ports: [[port, 8080]],
    env: {
      CENDORYX_CENTRAL_DATABASE_URL: dbURL('cendoryx_migrator', db),
      CENDORYX_CENTRAL_MASTER_KEY: crypto.randomBytes(32).toString('base64'),
      CENDORYX_CENTRAL_LISTEN_ADDR: '0.0.0.0:8080',
      CENDORYX_CENTRAL_DATA_DIR: '/tmp/data',
    },
  })
  await ready(url)
  // url is what the operator's browser opens; publicURL is what MDM servers are given.
  return { url, publicURL: `https://${LS_HOST}:${publicPort}`, db, box, email: `${name}@e2e.example`, lastStep: 0 }
}
const setupCode = (box) => docker(['exec', box, 'cat', '/tmp/data/setup-code.txt'])

// (a) first-run setup: short form, 2FA mandatory, recovery pack, sign in.
async function setupLS(ls, customer) {
  const page = await newPage()
  current = page
  ls.page = page
  await page.goto(ls.url + '/')
  await page.locator('#wiz-code').fill(setupCode(ls.box))
  await page.locator('#wiz-verify-btn').click()
  await page.locator('#wiz-totp-box').waitFor()
  assert.ok(await page.locator('#wiz-enable-2fa').isChecked() && await page.locator('#wiz-enable-2fa').isDisabled(), '2FA locked on')
  ls.secret = (await page.locator('#wiz-totp-secret').innerText()).split(' ')[0].trim()
  await page.locator('#wiz-email').fill(ls.email)
  await page.locator('#wiz-name').fill('Pemilik E2E')
  await page.locator('#wiz-password').fill(opPass)
  await page.locator('#wiz-public-url').fill(ls.publicURL)
  await page.locator('#wiz-recovery-pass').fill('e2e-recovery-passphrase')
  await Promise.all([page.waitForEvent('download'), page.locator('#wiz-download-pack-btn').click()])
  await page.locator('#wiz-totp-code').fill(totp(ls.secret, Math.floor(Date.now() / 30000)))
  await shot(page, 'ls-setup')
  await page.locator('#wiz-complete-btn').click()
  await page.locator('#login-view').waitFor()
  await page.locator('#login-email').fill(ls.email)
  await page.locator('#login-password').fill(opPass)
  await page.locator('#login-totp').fill(await nextTotp(ls))
  await page.locator('#login-form button[type="submit"]').click()
  await page.locator('#console-view').waitFor()

  await page.locator('button.tab[data-tab="customers"]').click()
  await page.locator('#customer-add-open').click()
  await page.locator('#cust-name').fill(customer)
  await page.locator('#customer-form button[type="submit"]').click()
  await page.locator('#customers-table').getByText(customer, { exact: true }).waitFor()
  ls.customerId = (await api(page, '/v1/customers')).body.customers.find((c) => c.name === customer).id
  ls.key = (await api(page, '/v1/authority-keys')).body.keys[0]
}
async function openCustomer(ls) {
  current = ls.page
  await ls.page.goto(`${ls.url}/#customer/${ls.customerId}`)
  await ls.page.reload()
  await ls.page.locator('#koneksi-open').waitFor()
  await ls.page.waitForLoadState('networkidle')
}
async function connectionCode(ls, label) {
  current = ls.page
  await openCustomer(ls)
  await ls.page.locator('#koneksi-open').click()
  await ls.page.locator('#reg-code-label').fill(label)
  await ls.page.locator('#koneksi-submit').click()
  await ls.page.locator('#koneksi-code').waitFor()
  await shot(ls.page, 'ls-kode-koneksi')
  const code = await ls.page.locator('#koneksi-code').textContent()
  const decoded = JSON.parse(Buffer.from(code.slice(5), 'base64url').toString('utf8'))
  assert.equal(decoded.u, ls.publicURL)
  await ls.page.locator('#koneksi-close').click()
  return { code, ...decoded }
}
const installations = async (ls) => (await api(ls.page, '/v1/installations')).body.installations

// (c) "Beri lisensi": one form, summary first, then send.
async function giveLicense(ls, serverName, seats) {
  const page = ls.page
  current = page
  await openCustomer(ls)
  await page.locator('#installations-by-customer tbody tr', { hasText: serverName }).getByRole('button', { name: 'Beri lisensi' }).click()
  await page.locator('#lw-body input[name="lw-kind"]').first().waitFor({ state: 'attached' })
  await page.waitForLoadState('networkidle')
  const kind = await page.locator('#lw-body input[name="lw-kind"]:checked').getAttribute('value')
  await page.locator('#lw-body input[type="number"]').first().fill(String(seats))
  await page.locator('#lw-next').click()
  await page.locator('#lw-summary h3').waitFor()
  await page.waitForLoadState('networkidle')
  for (const box of await page.locator('#lw-summary input[type="checkbox"]').all()) await box.check()
  await page.locator('#lw-password').fill(opPass)
  await page.locator('#lw-totp').fill(await nextTotp(ls))
  await shot(page, 'ls-beri-lisensi')
  await page.locator('#lw-next').click()
  const outcome = await Promise.race([
    page.locator('#lw-done').waitFor({ state: 'visible' }).then(() => 'sent'),
    page.locator('#lw-error').waitFor({ state: 'visible' }).then(() => page.locator('#lw-error').innerText()),
  ])
  assert.equal(outcome, 'sent', 'Beri lisensi failed')
  return kind
}

// ---------- MDM ----------
function startMDM(name, port, agentPort, key) {
  const db = `e2e_x_${name}`
  makeDB(db, 'migrations', [path.join(server, 'dev/app-role.sql')])
  const box = container(name, {
    entry: '/tmp/mdm', files: { [path.join(bin, 'mdm')]: '/tmp/mdm', [cert]: '/tmp/ls.crt' }, ports: [[port, 8080], [agentPort, 8443]],
    env: {
      CENDORYX_DATABASE_URL: dbURL('cendoryx_app', db),
      CENDORYX_AUTH_ENABLED: '1',
      CENDORYX_LISTEN_ADDR: '0.0.0.0:8080',
      CENDORYX_AGENT_LISTEN_ADDR: '0.0.0.0:8443',
      CENDORYX_DATA_DIR: '/tmp/data',
      CENDORYX_MASTER_KEY: crypto.randomBytes(32).toString('base64'),
      CENDORYX_LICENSE_PUBLIC_KEY: `${key.key_id}:${key.public_key}`,
      SSL_CERT_FILE: '/tmp/ls.crt',
    },
  })
  return { url: `http://127.0.0.1:${port}`, agentPort, box, db }
}

async function setupMDM(mdm, org) {
  await ready(mdm.url)
  const page = await newPage('id')
  current = page
  mdm.page = page
  await page.goto(mdm.url + '/')
  const next = () => page.getByRole('button', { name: 'Lanjut', exact: true }).click()
  await page.getByLabel('Kode setup', { exact: true }).fill(setupCode(mdm.box))
  await next()
  await page.getByLabel('Nama organisasi', { exact: true }).fill(org)
  await page.getByLabel('Lokasi pertama', { exact: true }).fill('Gudang Pusat')
  await page.getByLabel('Grup perangkat pertama', { exact: true }).fill('HP Gudang')
  await next()
  await page.getByLabel('Nama Anda', { exact: true }).fill('Admin E2E')
  await page.getByLabel('Email (untuk login)', { exact: true }).fill(adminEmail)
  await page.getByLabel('Kata sandi', { exact: true }).fill(adminPass)
  await page.getByLabel('Ulangi kata sandi', { exact: true }).fill(adminPass)
  await next()
  // Production has an HTTPS reverse proxy in front of the dashboard; the agent APK address derives from it.
  await page.getByLabel('URL dashboard', { exact: true }).fill(`https://${DASHBOARD_HOST}`)
  await page.getByLabel('Alamat perangkat (host:port)', { exact: true }).fill(`${AGENT_HOST}:${mdm.agentPort}`)
  await next()
  await page.getByRole('button', { name: 'Selesaikan setup' }).click()
  await page.getByRole('button', { name: 'Ke halaman login' }).click()
  await page.locator('input[autocomplete="username"]').fill(adminEmail)
  await page.locator('input[autocomplete="current-password"]').fill(adminPass)
  await page.getByRole('button', { name: 'Lanjutkan', exact: true }).click()
  await page.locator('aside nav').waitFor()
}
const goto = async (mdm, hash) => {
  current = mdm.page
  await mdm.page.goto(`${mdm.url}/#${hash}`)
}
async function licensePage(mdm) {
  await goto(mdm, '/settings?tab=license')
  await mdm.page.reload()
  await mdm.page.getByTestId('license-hero-title').waitFor()
}
const hero = (mdm) => mdm.page.getByTestId('license-hero-title').innerText()
const mdmLicense = async (mdm) => (await api(mdm.page, '/v1/license')).body

async function pasteCode(mdm, code) {
  await licensePage(mdm)
  await mdm.page.getByTestId('connection-code-input').fill(code)
  await shot(mdm.page, 'mdm-tempel-kode')
  await mdm.page.getByTestId('connection-code-check').click()
  await mdm.page.getByTestId('connection-code-review').waitFor()
}
async function confirmCode(mdm) {
  await mdm.page.getByTestId('connection-code-consent').check()
  const response = mdm.page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/v1/instance/license')
  await mdm.page.getByTestId('connection-code-confirm').click()
  return response
}
// Manual check-in is throttled to one per 10 s by the server.
async function checkNow(mdm) {
  await licensePage(mdm)
  await sleep(10500)
  const response = mdm.page.waitForResponse((r) => new URL(r.url()).pathname === '/v1/instance/license/check-now')
  await mdm.page.getByTestId('license-check-now').click()
  assert.equal((await response).status(), 200, 'check now')
  await sleep(1000)
}

// ---------- agent stand-in ----------
function enroll(mdm, issued, serial) {
  const pins = issued.server_spki_pins.map((p) => p.replace(/^sha256\//, ''))
  const body = JSON.stringify({ device: { platform: 'android', serial_number: serial, model: 'E2E-Phone' } }) // the Android agent's shape
  return new Promise((resolve, reject) => {
    const req = https.request({
      host: '127.0.0.1', port: mdm.agentPort, path: '/v1/agent/enroll', method: 'POST', agent: false,
      servername: AGENT_HOST, rejectUnauthorized: false, // trust comes from the SPKI pin below
      headers: { host: `${AGENT_HOST}:${mdm.agentPort}`, authorization: `Bearer ${issued.token}`, 'content-type': 'application/json', 'content-length': Buffer.byteLength(body) },
    }, (res) => {
      let data = ''
      res.on('data', (c) => { data += c })
      res.on('end', () => resolve({ status: res.statusCode, body: JSON.parse(data) }))
    })
    req.on('socket', (socket) => socket.once('secureConnect', () => {
      const seen = []
      for (let c = socket.getPeerCertificate(true); c?.raw && !seen.includes(c.fingerprint256); c = c.issuerCertificate) {
        seen.push(c.fingerprint256)
        const spki = new crypto.X509Certificate(c.raw).publicKey.export({ type: 'spki', format: 'der' })
        const digest = crypto.createHash('sha256').update(spki).digest()
        if (pins.some((p) => Buffer.from(p, 'base64').equals(digest))) return req.end(body)
      }
      req.destroy(new Error('server certificate matches no pin from the token'))
    }))
    req.on('error', reject)
  })
}

// The dashboard keeps a live connection open, so "network idle" never comes: wait for the
// check rows themselves ('…' while loading).
async function checksLoaded(page) {
  await page.getByTestId('enroll-step-1').waitFor()
  for (const id of ['groups', 'seats', 'server', 'agent']) await page.getByTestId(`check-${id}`).filter({ hasNotText: '…' }).waitFor()
  await sleep(500)
}

async function addPhone(mdm, serial) {
  const page = mdm.page
  await goto(mdm, '/enrollment')
  await checksLoaded(page)
  if (await page.getByTestId('enroll-next-step').isDisabled()) {
    await shot(page, 'mdm-tambah-hp-syarat-kurang')
    await page.getByTestId('check-agent').getByRole('link').click()
    await page.getByLabel('File APK agent').setInputFiles(apk)
    await page.getByRole('button', { name: 'Unggah', exact: true }).click()
    await page.getByTestId('agent-apk-checksum').waitFor()
    await page.getByTestId('return-to-enrollment').click()
    await checksLoaded(page)
  }
  await shot(page, 'mdm-tambah-hp-siap')
  await page.getByTestId('enroll-next-step').click()
  await page.getByTestId('enroll-step-2').waitFor()
  const response = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/v1/enrollment-tokens')
  await page.getByTestId('enroll-show-instructions').click()
  const issued = await (await response).json()
  await page.getByTestId('enroll-step-3').waitFor()
  await shot(page, 'mdm-tambah-hp-qr')
  const res = await enroll(mdm, issued, serial)
  assert.equal(res.status, 201, JSON.stringify(res.body))
  await page.getByTestId('enroll-step-4').waitFor({ timeout: 20000 })
  assert.match(await page.getByTestId('enroll-step-4').innerText(), new RegExp(serial))
  await shot(page, 'mdm-tambah-hp-terdaftar')
  return issued
}

// ---------- scenario ----------
async function main() {
  browser = await chromium.launch({ channel: 'chrome', headless: true })

  await startInfra()
  const lsA = await startLS('ls', 18811, 8443)
  await setupLS(lsA, 'PT Uji Gabungan')
  const first = await connectionCode(lsA, 'Server Cikarang')
  ok('(a) License Server: setup with 2FA, customer added, Kode Koneksi created')

  const mdm1 = startMDM('mdm1', 18821, 18831, lsA.key)
  await setupMDM(mdm1, 'PT Uji Gabungan')
  await pasteCode(mdm1, first.code)
  assert.equal(await mdm1.page.getByTestId('connection-code-url').innerText(), lsA.publicURL)
  await shot(mdm1.page, 'mdm-periksa-alamat')
  assert.equal((await confirmCode(mdm1)).status(), 204)
  await mdm1.page.getByTestId('license-connected-pending-note').waitFor()
  assert.equal(await hero(mdm1), 'Menunggu lisensi')
  await shot(mdm1.page, 'mdm-menunggu-lisensi')
  ok('(b) MDM: setup, Kode Koneksi pasted, address checked, connected (waiting for license)')

  const pending = await installations(lsA)
  assert.equal(pending.length, 1)
  const mdm1Inst = pending[0]
  assert.equal(mdm1Inst.id, (await api(mdm1.page, '/v1/instance/health')).body.identity.instance_id)
  const serverName = mdm1Inst.name || mdm1Inst.id.slice(0, 8)
  await giveLicense(lsA, serverName, 5)
  await checkNow(mdm1)
  assert.equal(await hero(mdm1), 'Lisensi aktif')
  let lic = await mdmLicense(mdm1)
  assert.deepEqual([lic.state, lic.seats, lic.devices_used ?? 0], ['valid', 5, 0])
  await shot(mdm1.page, 'mdm-lisensi-aktif')
  await openCustomer(lsA)
  await lsA.page.locator('#installations-by-customer tbody tr', { hasText: '5 jatah' }).waitFor()
  await lsA.page.locator('#lic-hist-msg').filter({ hasText: /Profesional · 5 jatah · berlaku sampai/ }).waitFor()
  await shot(lsA.page, 'ls-server-berlisensi')
  ok('(c) Beri lisensi -> MDM active with 5 seats; License Server shows 5 seats')

  await addPhone(mdm1, 'E2E-HP-0001')
  lic = await mdmLicense(mdm1)
  assert.deepEqual([lic.seats, lic.devices_used], [5, 1])
  await checkNow(mdm1)
  await shot(mdm1.page, 'mdm-jatah-terpakai-1')
  assert.match(await mdm1.page.locator('main').innerText(), /1\s*\/ 5/)
  const reported = (await installations(lsA))[0]
  assert.equal(reported.seats_used, 1, 'License Server seats_used')
  await openCustomer(lsA)
  await shot(lsA.page, 'ls-jatah-terpakai-1')
  await lsA.page.goto(`${lsA.url}/#overview`)
  await lsA.page.reload()
  await lsA.page.waitForLoadState('networkidle')
  await shot(lsA.page, 'ls-beranda')
  await goto(mdm1, '/overview')
  await mdm1.page.locator('main h1').first().waitFor()
  await sleep(2000)
  await shot(mdm1.page, 'mdm-beranda')
  ok('(d) phone enrolled through the real endpoint; 1 of 5 used on both sides')

  // (g) refusals, on a second, still unconnected MDM.
  const mdm2 = startMDM('mdm2', 18822, 18832, lsA.key)
  await setupMDM(mdm2, 'PT Tanpa Internet')
  const lsB = await startLS('ls2', 18812, 8444)
  await setupLS(lsB, 'Pelanggan Lain')
  const foreign = await connectionCode(lsB, 'Server lain')
  const expired = await connectionCode(lsA, 'Kode basi')
  psql(lsA.db, `UPDATE license_registration_code SET expires_at = now() - interval '1 minute' WHERE label = 'Kode basi';`)
  const spare = await connectionCode(lsA, 'Kode cadangan')
  const tampered = 'CDX1.' + Buffer.from(JSON.stringify({ u: spare.u, k: spare.k, f: foreign.f })).toString('base64url')
  const messages = []
  for (const [name, code, status, says] of [
    ['kode-terpakai', first.code, 409, /Kode sudah pernah dipakai\. Minta kode baru/],
    ['kode-kedaluwarsa', expired.code, 422, /Kode sudah kedaluwarsa\./],
    ['ls-lain', foreign.code, 422, /kunci otoritas bawaan instalasi ini tidak mempercayai server tersebut/],
    ['sidik-jari-beda', tampered, 422, /sidik jari otoritas server tidak cocok/],
  ]) {
    current = mdm2.page
    await pasteCode(mdm2, code)
    const response = await confirmCode(mdm2)
    assert.equal(response.status(), status, name)
    const note = mdm2.page.getByTestId('connection-code-error')
    await note.waitFor()
    const text = await note.innerText()
    assert.match(text, says, name)
    const input = mdm2.page.getByTestId('connection-code-input')
    assert.equal(await input.inputValue(), '', `${name}: input must be ready for a new code`)
    assert.ok(await input.evaluate((el) => el === document.activeElement), `${name}: input must have focus`)
    messages.push(`${name}: HTTP ${response.status()} "${text.replace(/\s+/g, ' ')}"`)
    await shot(mdm2.page, `mdm2-ditolak-${name}`)
    await licensePage(mdm2)
    assert.equal(await hero(mdm2), 'Hubungkan ke License Server', `${name}: MDM must stay unconnected`)
  }
  for (const m of messages) console.log('     ', m)
  assert.equal((await installations(lsA)).length, 1, 'a refused code must not create a server')
  assert.equal((await installations(lsB)).length, 0, 'the foreign License Server must not get a server')
  ok('(g) used, expired, foreign and wrong-fingerprint codes refused; nothing registered')

  // (e) offline: request file -> signed by the License Server -> imported.
  current = mdm2.page
  await licensePage(mdm2)
  await mdm2.page.getByTestId('license-other-ways').locator('summary').click()
  await mdm2.page.getByRole('button', { name: 'Tidak ada jaringan? Gunakan mode offline (unggah berkas)' }).click()
  const [request] = await Promise.all([mdm2.page.waitForEvent('download'), mdm2.page.getByRole('link', { name: 'Unduh permintaan offline' }).click()])
  const requestFile = path.join(root, 'request.json')
  await request.saveAs(requestFile)
  await shot(mdm2.page, 'mdm2-offline')
  current = lsA.page
  await openCustomer(lsA)
  await lsA.page.locator('#cpane-codes button[data-go="activate"]').click()
  await lsA.page.locator('button[data-method="offline"]').click()
  await lsA.page.locator('#offline-req-file').setInputFiles(requestFile)
  await lsA.page.locator('#offline-seats').fill('7')
  await lsA.page.locator('#offline-password').fill(opPass)
  await lsA.page.locator('#offline-totp').fill(await nextTotp(lsA))
  // Two clicks: the first only shows what would be signed.
  await lsA.page.locator('#offline-form button[type="submit"]').click()
  await lsA.page.locator('#offline-preview').waitFor()
  assert.match(await lsA.page.locator('#offline-preview').innerText(), /BELUM tercatat[\s\S]*Hasil akhir: 7 jatah/)
  assert.ok(await lsA.page.locator('#offline-result').isHidden(), 'the preview must not sign')
  await shot(lsA.page, 'ls-periksa-tanpa-internet')
  await lsA.page.locator('#offline-form button[type="submit"]').click()
  await lsA.page.locator('#offline-result').waitFor()
  assert.ok(await lsA.page.locator('#offline-v2-note').isHidden(), 'a 0.3.0 MDM must get a v3 file')
  await shot(lsA.page, 'ls-tanpa-internet')
  const [signed] = await Promise.all([lsA.page.waitForEvent('download'), lsA.page.locator('#download-offline-license').click()])
  const licenseFile = path.join(root, 'license.json')
  await signed.saveAs(licenseFile)
  current = mdm2.page
  await mdm2.page.locator('input[type="file"]').setInputFiles(licenseFile)
  await mdm2.page.getByTestId('license-hero-title').filter({ hasText: 'Lisensi aktif' }).waitFor()
  lic = await mdmLicense(mdm2)
  assert.deepEqual([lic.state, lic.seats, lic.server_url ?? ''], ['valid', 7, ''])
  await shot(mdm2.page, 'mdm2-aktif-tanpa-internet')
  ok('(e) offline request signed and imported; 7 seats')

  // (f) revoke on the License Server, then follow the repair steps the MDM shows.
  current = lsA.page
  await openCustomer(lsA)
  await lsA.page.locator('#installations-by-customer tbody tr', { hasText: serverName }).getByRole('button', { name: 'Riwayat' }).click()
  // This server holds a v3 set: its licenses are packages, voided from the server detail.
  await lsA.page.locator('#lic-hist-msg').getByRole('button', { name: 'Buka paket lisensi' }).click()
  await lsA.page.locator('#inst-packages-table').getByRole('button', { name: 'Batalkan' }).click()
  await lsA.page.locator('#void-reason').fill('Tagihan belum dibayar')
  await lsA.page.locator('#void-password').fill(opPass)
  await lsA.page.locator('#void-totp').fill(await nextTotp(lsA))
  await lsA.page.locator('#void-confirm').check()
  await shot(lsA.page, 'ls-batalkan')
  await lsA.page.locator('#void-submit').click()
  await lsA.page.locator('#void-modal').waitFor({ state: 'hidden' })
  await lsA.page.locator('#void-banner-text').filter({ hasText: 'Lisensi kedaluwarsa' }).waitFor()
  await lsA.page.locator('#lic-hist-msg').filter({ hasText: 'Tidak ada paket aktif.' }).waitFor()
  await shot(lsA.page, 'ls-dibatalkan')
  await checkNow(mdm1)
  await shot(mdm1.page, 'mdm-dibatalkan')
  lic = await mdmLicense(mdm1)
  console.log('      after revoke:', JSON.stringify({ state: lic.state, seats: lic.seats, last_result: lic.last_result, writes_blocked: lic.writes_blocked, revoked_reason: lic.revoked_reason }))
  const card = await mdm1.page.locator('main').innerText()
  // ADR 0066: voiding the last v3 package leaves an empty set, which the MDM reads as expired.
  assert.equal(await hero(mdm1), 'Lisensi kedaluwarsa')
  assert.deepEqual([lic.state, lic.writes_blocked], ['expired', true])
  assert.match(card, /dibatalkan operator/)
  assert.match(card, /Minta lisensi baru ke operator License Server/)
  assert.match(card, /Periksa sekarang/)
  await goto(mdm1, '/overview')
  await mdm1.page.locator('main').getByText(/[Ll]isensi/).first().waitFor()
  await sleep(2000)
  await shot(mdm1.page, 'mdm-beranda-dibatalkan')
  await goto(mdm1, '/enrollment')
  await checksLoaded(mdm1.page)
  assert.ok(await mdm1.page.getByTestId('enroll-next-step').isDisabled(), 'adding a phone must be blocked')
  await shot(mdm1.page, 'mdm-tambah-hp-diblokir')
  ok('(f) license voided: MDM turns read-only, shows the repair steps, blocks new phones')

  await giveLicense(lsA, serverName, 5)
  await checkNow(mdm1)
  await shot(mdm1.page, 'mdm-pulih')
  assert.equal(await hero(mdm1), 'Lisensi aktif')
  assert.equal(await mdm1.page.getByText('Lisensi atau paket berakhir').count(), 0, 'no expired banner once a package is active')
  lic = await mdmLicense(mdm1)
  assert.deepEqual([lic.state, lic.seats, lic.devices_used], ['valid', 5, 1])
  ok('(f) following those steps restores the license')

  assert.deepEqual(pageErrors, [], 'browser page errors')
}

main()
  .then(() => console.log('PASS cross-product E2E'))
  .catch(async (e) => {
    console.error('FAIL', e.stack)
    if (pageErrors.length) console.error('page errors:', pageErrors)
    if (current) {
      await shot(current, 'gagal').catch(() => {})
      console.error((await current.locator('body').innerText().catch(() => '')).slice(0, 3000))
    }
    process.exitCode = 1
  })
  .finally(async () => {
    await browser?.close()
    for (const name of containers) {
      if (process.exitCode) { const l = spawnSync('docker', ['logs', name]); fs.writeFileSync(path.join(root, `${name}.log`), `${l.stdout}${l.stderr}`) }
      try { docker(['rm', '-f', '-v', name]) } catch {}
    }
    try { docker(['network', 'rm', run]) } catch {}
    if (!process.exitCode) fs.rmSync(root, { recursive: true, force: true })
    else console.error('logs in', root)
  })
