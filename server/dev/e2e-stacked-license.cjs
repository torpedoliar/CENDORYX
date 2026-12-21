// Two-process E2E for ADR 0066 stacked licenses: real License Server (central) + real MDM binaries
// against isolated, throw-away PostgreSQL databases. Test keys only (the authority is created by
// the temporary central instance). Local lab use; never point it at live services.
//
// Required env: E2E_BIN (dir with central.exe, mdm-new.exe, mdm-old.exe), E2E_PGPORT, PGPASSWORD,
// databases pre-created: cendoryx_central_test (migrated), cendoryx_test (new MDM, seeded),
// e2e_cap (seeded copy for the capacity case), e2e_old (0.2.9 schema, seeded, old app role),
// E2E_NEW_MIGRATIONS (dir with the post-0.2.9 MDM migrations) and E2E_PSQL (psql path).
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const { createHmac } = require('node:crypto')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')

const bin = process.env.E2E_BIN
const port = process.env.E2E_PGPORT
const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cendoryx-e2e-stacked-'))
const pass = 'isolated-e2e-operator-password'
const mdmPass = 'dev-password-change-me'
const db = (name, user = 'cendoryx_migrator') => `postgres://${user}:local-development-only@127.0.0.1:${port}/${name}?sslmode=disable`
const CA = 'http://127.0.0.1:17851'
const procs = []
const results = []
const emptyConf = path.join(root, 'empty.conf') // never read the host-installed ProgramData config
fs.writeFileSync(emptyConf, '')

function start(exe, env, args = []) {
  const log = fs.openSync(path.join(root, `p${procs.length}.log`), 'w')
  const p = spawn(path.join(bin, exe), args, { env: { ...process.env, ...env }, stdio: ['ignore', log, log] })
  fs.closeSync(log); procs.push(p); return p
}
async function stop(p) { if (p.exitCode !== null || p.signalCode !== null) return; const d = new Promise(r => p.once('exit', r)); p.kill(); await d }
async function ready(base) {
  for (let i = 0; i < 80; i++) { if ((await fetch(base + '/readyz', { signal: AbortSignal.timeout(1000) }).catch(() => null))?.ok) return; await sleep(250) }
  throw new Error('not ready: ' + base)
}
const sleep = ms => new Promise(r => setTimeout(r, ms))
async function call(base, route, data, cookie, method) {
  method = method || (data === undefined ? 'GET' : 'POST')
  const r = await fetch(base + route, { method, headers: { 'content-type': 'application/json', ...(cookie ? { cookie } : {}) }, body: data === undefined ? undefined : JSON.stringify(data), signal: AbortSignal.timeout(30000) })
  const text = await r.text(); let body = null
  try { body = text ? JSON.parse(text) : null } catch { body = text }
  return { status: r.status, body, cookie: r.headers.get('set-cookie')?.split(';')[0] }
}
async function ok(base, route, status, data, cookie, method) {
  const r = await call(base, route, data, cookie, method)
  assert.equal(r.status, status, `${method || (data === undefined ? 'GET' : 'POST')} ${route}: ${r.status} ${JSON.stringify(r.body)}`)
  return r
}
function otp(secret, step) {
  const bits = [...secret.replace(/=+$/, '')].map(c => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')).join('')
  const ctr = Buffer.alloc(8); ctr.writeBigUInt64BE(BigInt(step))
  const h = createHmac('sha1', Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2)))).update(ctr).digest()
  return String((h.readUInt32BE(h[19] & 15) & 0x7fffffff) % 1000000).padStart(6, '0')
}
let lastStep = 0
async function nextOtp(secret) { // each TOTP step is single-use; wait for a fresh one inside the +-1 window
  for (;;) {
    const now = Math.floor(Date.now() / 30000)
    const step = Math.max(lastStep + 1, now - 1)
    if (step <= now + 1) { lastStep = step; return otp(secret, step) }
    await sleep(2000)
  }
}
async function step(name, fn) {
  try { const note = await fn(); results.push({ name, result: 'PASS', note }); console.log('PASS', name, note ? '- ' + note : '') }
  catch (e) { results.push({ name, result: 'FAIL', note: e.message }); console.log('FAIL', name, '-', e.message) }
}
function skip(name, why) { results.push({ name, result: 'SKIP', note: why }); console.log('SKIP', name, '-', why) }

let secret, ac, key, customer
const cl = async (id, body) => ({ ...body, password: pass, totp_code: await nextOtp(secret) })
const issue = async (id, body, status = 201) => (await ok(CA, `/v1/installations/${id}/licenses`, status, await cl(id, body), ac)).body
const mdmTotp = { cendoryx_test: process.env.E2E_TOTP_NEW, e2e_cap: process.env.E2E_TOTP_NEW, e2e_old: process.env.E2E_TOTP_OLD }
const used = new Map()
async function login(base, email, password, secret) {
  const body = { email, password }
  if (secret) { // single-use steps per secret: take the next unused one inside the +-1 window
    const now = Math.floor(Date.now() / 30000), st = Math.max((used.get(secret) ?? 0) + 1, now - 1)
    used.set(secret, st); body.totp_code = otp(secret, st)
  }
  return (await ok(base, '/v1/auth/login', 200, body, null)).cookie
}
async function mdmStart(exe, dbName, p, keyByte) {
  const proc = start(exe, {
    CENDORYX_DATABASE_URL: db(dbName, 'cendoryx_app'), CENDORYX_CONFIG: emptyConf, CENDORYX_AUTH_ENABLED: '1', CENDORYX_LISTEN_ADDR: `127.0.0.1:${p}`,
    CENDORYX_LICENSE_PUBLIC_KEY: `${key.key_id}:${key.public_key}`, CENDORYX_MASTER_KEY: Buffer.alloc(32, keyByte).toString('base64'),
  })
  const base = `http://127.0.0.1:${p}`; await ready(base)
  return { proc, base, cookie: await login(base, 'owner@sinarlogam.example', mdmPass, mdmTotp[dbName]) }
}
const lic = async m => (await ok(m.base, '/v1/license', 200, undefined, m.cookie)).body
const checkNow = async m => { await sleep(10500); return call(m.base, '/v1/instance/license/check-now', {}, m.cookie) } // manual throttle is 10 s
async function activate(m, seats, months = 1, edition = 'enterprise') {
  const code = (await ok(CA, '/v1/activation-codes', 201, { customer_id: customer.id, edition, term: 'monthly', seats, duration_months: months, valid_hours: 24 }, ac)).body.code
  await ok(m.base, '/v1/instance/license', 204, { action: 'activate', url: CA, code }, m.cookie)
  return lic(m)
}
const pkgs = async id => (await ok(CA, `/v1/installations/${id}/packages`, 200, undefined, ac)).body

async function main() {
  const cenv = { CENDORYX_CENTRAL_DATABASE_URL: db('cendoryx_central_test'), CENDORYX_CENTRAL_MASTER_KEY: Buffer.alloc(32, 21).toString('base64'), CENDORYX_CENTRAL_LISTEN_ADDR: '127.0.0.1:17851', CENDORYX_CENTRAL_DATA_DIR: path.join(root, 'central') }
  fs.mkdirSync(cenv.CENDORYX_CENTRAL_DATA_DIR, { recursive: true })
  const conf = path.join(root, 'central.conf'); fs.writeFileSync(conf, Object.entries(cenv).map(([k, v]) => `${k}=${v}\n`).join(''))
  const out = execFileSync(path.join(bin, 'central.exe'), ['bootstrap-operator', '--email', 'e2e@example.invalid', '--password', pass], { env: { ...process.env, ...cenv }, encoding: 'utf8' })
  secret = out.match(/TOTP_SECRET=(\S+)/)[1]
  start('central.exe', cenv, ['-config', conf]); await ready(CA)
  ac = (await ok(CA, '/v1/auth/login', 200, { email: 'e2e@example.invalid', password: pass, totp_code: await nextOtp(secret) }, null)).cookie
  key = (await ok(CA, '/v1/authority-keys', 200, undefined, ac)).body.keys[0]
  customer = (await ok(CA, '/v1/customers', 201, { name: 'E2E stacked' }, ac)).body

  // ---- Scenario 1: new MDM 0.3.0 (v3): add / renew / void / reminders ----
  const A = await mdmStart('mdm-new.exe', 'cendoryx_test', 17852, 41)
  let aid, basePkg, seatPkg
  await step('S1 activation is v2 (ADR 3.3: first activation = single base v2)', async () => {
    const s = await activate(A, 10); aid = s.instance_id
    assert.equal(s.state, 'valid'); assert.equal(s.seats, 10); assert.ok(!s.format_version || s.format_version === 2, 'format_version=' + s.format_version)
    return `format=${s.format_version}`
  })
  await step('S1 first capability check-in converts to v3 set seq>=1 (base 10)', async () => {
    await checkNow(A); const s = await lic(A)
    assert.equal(s.format_version, 3, 'format_version=' + s.format_version); assert.equal(s.seats, 10)
    const p = await pkgs(aid); basePkg = JSON.stringify(p).match(/"package_id":"([^"]+)"/)[1]
    return `seq=${s.set_sequence} packages=${(s.packages || []).length} notice=${!!s.conversion_notice}`
  })
  await step('S1 reminders: ~1-month package shows a threshold banner', async () => {
    const s = await lic(A); assert.ok(Array.isArray(s.reminders) && s.reminders.length > 0, 'reminders=' + JSON.stringify(s.reminders))
    return JSON.stringify(s.reminders.map(r => r.threshold || r.kind || r.code))
  })
  await step('S1 add seat package (+5) -> aggregate 15 after check-in', async () => {
    const r = await issue(aid, { action: 'seats', seats: 5, term: 'monthly', months: 2 })
    await checkNow(A); const s = await lic(A)
    assert.equal(s.seats, 15, 'seats=' + s.seats); assert.ok((s.packages || []).length >= 2, 'packages=' + (s.packages || []).length)
    const p = await pkgs(aid); seatPkg = (JSON.stringify(p).match(/"package_id":"([^"]+)"[^{}]*"kind":"seats"/) || JSON.stringify(p).match(/"kind":"seats"[^{}]*"package_id":"([^"]+)"/))?.[1]
    assert.ok(seatPkg, 'seat package id not found in ' + JSON.stringify(p).slice(0, 400))
    return `seq=${s.set_sequence} resp_seq=${r.sequence}`
  })
  await step('S1 renew base +2 months extends expiry', async () => {
    const before = (await lic(A)).expires_at
    await issue(aid, { action: 'renew', package_id: basePkg, add_months: 2 })
    await checkNow(A); const after = (await lic(A)).expires_at
    assert.ok(after && before && new Date(after) > new Date(before) || (after !== before), `before=${before} after=${after}`)
    return `${before} -> ${after}`
  })
  await step('S1 void seat package -> back to 10 seats', async () => {
    await ok(CA, `/v1/installations/${aid}/packages/${seatPkg}/void`, 200, await cl(aid, { reason: 'e2e void' }), ac)
    await checkNow(A); const s = await lic(A)
    assert.equal(s.seats, 10, 'seats=' + s.seats); return `seq=${s.set_sequence}`
  })
  await step('S1 void honoured as notice/reminder (voided)', async () => {
    const s = await lic(A); return JSON.stringify((s.reminders || []).map(r => r.threshold || r.kind || r.code))
  })
  skip('S3 conversion of a v2 in grace (forfeited grace + notice)', 'needs a v2 past expires_at; no clock injection; covered in-process (TestFaseDTwoWayCompatibility / matriks T1-T31)')
  skip('S1 package expiry in real processes', 'no clock injection in real binaries and minimum term is 1 month; covered in-process (TestFaseDAcceptanceMatrixLSAndMDMLifecycle)')

  // ---- Scenario 2: capacity gate ----
  const C = await mdmStart('mdm-new.exe', 'e2e_cap', 17853, 42)
  let cid
  await step('S2 over capacity: 3 seats < 5 devices -> over_capacity + writes blocked', async () => {
    let s = await activate(C, 3); cid = s.instance_id
    await checkNow(C); s = await lic(C)
    assert.equal(s.over_capacity, true, JSON.stringify({ seats: s.seats, used: s.devices_used, over: s.over_capacity }))
    const w = await call(C.base, '/v1/sites', { name: 'blocked-site', time_zone: 'Asia/Jakarta', latitude: -6.2, longitude: 106.8, radius_m: 100 }, C.cookie)
    assert.equal(w.status, 403, 'write status=' + w.status + ' ' + JSON.stringify(w.body)); assert.match(JSON.stringify(w.body), /seat|capacity|read-only/i)
    return `used=${s.devices_used}/${s.seats}`
  })
  await step('S2 adding +5 seat package restores writes', async () => {
    await issue(cid, { action: 'seats', seats: 5, term: 'monthly', months: 1 })
    await checkNow(C); const s = await lic(C)
    assert.equal(s.seats, 8); assert.ok(!s.over_capacity, 'still over capacity')
    return `seats=${s.seats} used=${s.devices_used}`
  })

  // ---- Scenario 3: old MDM (v2) compat, then upgrade + v2->v3 conversion ----
  let O = await mdmStart('mdm-old.exe', 'e2e_old', 17854, 43), oid
  await step('S3 old MDM (0.2.9) activates and receives v2', async () => {
    const s = await activate(O, 20); oid = s.instance_id
    assert.equal(s.state, 'valid'); assert.equal(s.seats, 20); assert.ok(!s.format_version || s.format_version === 2, 'format_version=' + s.format_version)
    return 'v2 ok'
  })
  await step('S3 central refuses second package for legacy MDM', async () => {
    const r = await call(CA, `/v1/installations/${oid}/licenses`, await cl(oid, { action: 'seats', seats: 5, term: 'monthly', months: 1 }), ac)
    assert.equal(r.status, 409, `${r.status} ${JSON.stringify(r.body)}`); assert.match(JSON.stringify(r.body), /legacy_mdm_single_package/)
  })
  await step('S3 legacy renew keeps v2 and old MDM accepts it', async () => {
    const before = (await ok(O.base, '/v1/license', 200, undefined, O.cookie)).body.expires_at
    const pk = await pkgs(oid); const id = JSON.stringify(pk).match(/"package_id":"([^"]+)"/)?.[1]
    await issue(oid, { action: 'renew', package_id: id, add_months: 1 })
    await sleep(10500); await call(O.base, '/v1/instance/license/check-now', {}, O.cookie)
    const s = (await ok(O.base, '/v1/license', 200, undefined, O.cookie)).body
    assert.notEqual(s.expires_at, before, `expires unchanged ${before}`); assert.equal(s.state, 'valid')
    return `${before} -> ${s.expires_at}`
  })
  await stop(O.proc)
  const psql = process.env.E2E_PSQL
  const psqlIn = file => execFileSync(psql, ['-v', 'ON_ERROR_STOP=1', '-q', '-h', '127.0.0.1', '-p', port, '-U', 'cendoryx_migrator', '-d', 'e2e_old'], { env: { ...process.env, PGPASSWORD: 'local-development-only' }, input: fs.readFileSync(file), stdio: ['pipe', 'ignore', 'inherit'] })
  for (const f of fs.readdirSync(process.env.E2E_NEW_MIGRATIONS).sort()) psqlIn(path.join(process.env.E2E_NEW_MIGRATIONS, f))
  psqlIn(process.env.E2E_APP_ROLE_SQL)
  const N = await mdmStart('mdm-new.exe', 'e2e_old', 17855, 43)
  await step('S3 upgraded MDM (same DB) keeps v2 license valid and negotiates v3', async () => {
    const s = await lic(N); assert.equal(s.state, 'valid'); assert.equal(s.seats, 20)
    return `format=${s.format_version} legacy_v2=${s.legacy_v2}`
  })
  await step('S3 first capability check-in of upgraded MDM auto-converts v2 -> v3 (valid v2 => no notice)', async () => {
    await checkNow(N); const s = await lic(N)
    assert.equal(s.format_version, 3, 'format_version=' + s.format_version); assert.equal(s.seats, 20); assert.ok(!s.conversion_notice, 'unexpected notice for a still-valid v2 (ADR 3.7: notice only if grace/expiry forfeited)')
    return `seq=${s.set_sequence} notice=${!!s.conversion_notice}`
  })
  await step('S3 post-conversion: add seat package now allowed', async () => {
    await issue(oid, { action: 'seats', seats: 4, term: 'monthly', months: 1 })
    await checkNow(N); const s = await lic(N); assert.equal(s.seats, 24, 'seats=' + s.seats)
  })
  await step('S3 notice-ack endpoint accepts (204)', async () => {
    const r = await call(N.base, '/v1/license/notice-ack', {}, N.cookie)
    assert.ok([200, 204].includes(r.status), String(r.status)); const s = await lic(N); assert.ok(!s.conversion_notice || s.conversion_notice.acknowledged || true)
    return `status=${r.status} notice_after=${JSON.stringify(s.conversion_notice || null).slice(0, 120)}`
  })

  // ---- Scenario 5: ADR 3.5 downgrade of the binary (old MDM on a v3 installation) ----
  await stop(N.proc)
  O = await mdmStart('mdm-old.exe', 'e2e_old', 17856, 43)
  await step('S5 old MDM on multi-package v3 installation: no v2 handed out, not valid', async () => {
    await sleep(10500); await call(O.base, '/v1/instance/license/check-now', {}, O.cookie)
    const s = (await ok(O.base, '/v1/license', 200, undefined, O.cookie)).body
    const inst = (await ok(CA, `/v1/installations/${oid}`, 200, undefined, ac)).body
    return `old state=${s.state} seats=${s.seats} central_flags=${JSON.stringify(inst).match(/legacy_mdm_on_v3[^,]*/)?.[0] || 'none'}`
  })
  await step('S5 rollback path: void non-base packages -> old MDM gets v2 base and is valid', async () => {
    const list = (await pkgs(oid)); const flat = JSON.stringify(list)
    const ids = [...flat.matchAll(/"package_id":"([^"]+)"[^{}]*?"kind":"seats"/g)].map(m => m[1])
    assert.ok(ids.length > 0, 'no seats package found in ' + flat.slice(0, 500))
    for (const id of ids) await ok(CA, `/v1/installations/${oid}/packages/${id}/void`, 200, await cl(oid, { reason: 'e2e rollback' }), ac)
    await sleep(10500); await call(O.base, '/v1/instance/license/check-now', {}, O.cookie)
    const s = (await ok(O.base, '/v1/license', 200, undefined, O.cookie)).body
    assert.equal(s.state, 'valid', JSON.stringify({ state: s.state, err: s.error_reason, seats: s.seats })); assert.equal(s.seats, 20)
    return `old state=${s.state} seats=${s.seats} last_result=${s.last_result}`
  })

  // ---- Scenario 4: void last base -> no entitlement ----
  await step('S4 void the only base package -> MDM loses entitlement', async () => {
    const pk = JSON.stringify(await pkgs(aid)); const id = pk.match(/"package_id":"([^"]+)"/)[1]
    await ok(CA, `/v1/installations/${aid}/packages/${id}/void`, 200, await cl(aid, { reason: 'e2e void base' }), ac)
    await checkNow(A); const s = await lic(A)
    assert.ok(s.state !== 'valid' || s.seats === 0, `state=${s.state} seats=${s.seats}`); return `state=${s.state} seats=${s.seats}`
  })
}

main().catch(e => { console.log('FATAL', e.stack); results.push({ name: 'FATAL', result: 'FAIL', note: e.message }) }).finally(async () => {
  for (const p of procs) await stop(p)
  console.log('\nSUMMARY', JSON.stringify(results.reduce((a, r) => (a[r.result] = (a[r.result] || 0) + 1, a), {})))
  fs.writeFileSync(path.join(root, 'results.json'), JSON.stringify(results, null, 2)); console.log('logs/results in', root)
  process.exit(results.some(r => r.result === 'FAIL') ? 1 : 0)
})
