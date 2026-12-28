const assert = require('node:assert/strict')
const crypto = require('node:crypto')
const fs = require('node:fs/promises')
const { chromium } = require('playwright-core')

const { T14_A: a, T14_B: b, T14_MDM: mdm, T14_DASHBOARD: dashboard, T14_OPERATOR_PASSWORD: password, T14_TOTP_SECRET: secret } = process.env

// The License Server accepts each 30 s code once (a restored database remembers it too).
let usedStep = 0
async function otp() {
  while (Math.floor(Date.now() / 30000) <= usedStep) await new Promise(r => setTimeout(r, 500))
  usedStep = Math.floor(Date.now() / 30000)
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  const bits = [...secret.replace(/=+$/, '')].map(c => alphabet.indexOf(c).toString(2).padStart(5, '0')).join('')
  const key = Buffer.from(bits.match(/.{8}/g).map(s => parseInt(s, 2)))
  const counter = Buffer.alloc(8)
  counter.writeBigUInt64BE(BigInt(usedStep))
  const hash = crypto.createHmac('sha1', key).update(counter).digest()
  return String((hash.readUInt32BE(hash[19] & 15) & 0x7fffffff) % 1000000).padStart(6, '0')
}

async function central(ctx, base, method, path, data, status) {
  const res = await ctx.fetch(base + path, { method, data })
  assert.equal(res.status(), status, `${method} ${path}: ${await res.text()}`)
  return res.json()
}

async function main() {
  assert.ok(a && b && mdm && dashboard && password && secret, 'Missing T14_* demo configuration')
  const browser = await chromium.launch({ channel: 'chrome', headless: true })
  try {
    const context = await browser.newContext({ acceptDownloads: true })
    await context.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en') })
    const page = await context.newPage()
    const errors = []
    page.on('pageerror', e => errors.push(e.message))
    const login = async base => central(context.request, base, 'POST', '/v1/auth/login', { email: 'operator@example.invalid', password, totp_code: await otp() }, 200)
    // Issuing a license asks for the operator's password and a fresh code again.
    const stepUp = async () => ({ password, totp_code: await otp() })
    await login(a)
    const customer = await central(context.request,a,'POST','/v1/customers',{ name:'Task 14 Demo' },201)
    const activation = await central(context.request,a,'POST','/v1/activation-codes',{ customer_id:customer.id, seats:50, edition:'enterprise', term:'monthly',duration_months:1,valid_hours:24 },201)
    await page.goto(`${dashboard}/?api=${mdm}#/settings`)
    await page.locator('input[autocomplete="username"]').fill('owner@sinarlogam.example')
    await page.locator('input[autocomplete="current-password"]').fill('dev-password-change-me')
    const signedIn = page.waitForResponse(r => r.url() === `${mdm}/v1/auth/login` && r.request().method() === 'POST')
    await page.getByRole('button',{ name:'Continue', exact:true }).click()
    assert.equal((await signedIn).status(), 200, 'MDM sign-in')
    // The card's connect dialog only offers fingerprint-confirmed registration; the legacy
    // activate/switch actions stay on the API, so drive them with the signed-in browser session.
    const change = async (action, url, code) => {
      const result = await page.evaluate(async ([m, body]) => {
        const r = await fetch(m + '/v1/instance/license', { method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
        return { status: r.status, text: await r.text() }
      }, [mdm, { action, url, code: code ?? '' }])
      assert.equal(result.status, 204, result.text)
      await page.reload()
    }
    // "Offline mode…" sits under the connected card's "other ways" disclosure.
    const openOffline = async () => {
      const other = page.getByTestId('license-other-ways-connected')
      if (await other.getAttribute('open') === null) await other.locator('summary').click()
      await page.getByRole('button',{ name:'Offline mode…', exact:true }).click()
    }
    await change('activate', a, activation.code)
    await page.getByTestId('license-hero-title').waitFor()
    const state = () => central(context.request,mdm,'GET','/v1/license',undefined,200)
    const initial = await state()
    assert.equal(initial.seats,50)
    assert.equal(initial.server_url,a)
    console.log('ok: activation in Chrome, 50 seats')
    await openOffline()
    const checkpoint = await page.getByRole('link',{ name:'Download offline request' })
    const download = page.waitForEvent('download')
    await checkpoint.click()
    const request = JSON.parse(await fs.readFile(await (await download).path(),'utf8'))
    assert.equal(request.instance_id,initial.instance_id)
    assert.ok(request.signature)
    console.log('ok: offline request downloaded from Chrome')
    console.log('READY_FOR_RESTORE')
    for (let i=0;;i++) {
      if ((await fetch(b+'/readyz').catch(()=>null))?.ok) break
      if (i===120) throw new Error('restored server B not ready')
      await new Promise(r=>setTimeout(r,1000))
    }
    await assert.rejects(fetch(a+'/readyz'))
    const duringOutage = await state()
    assert.equal(duringOutage.state,'valid')
    assert.equal(duringOutage.seats,50)
    assert.equal((await context.request.get(mdm+'/v1/devices')).status(),200)
    console.log('ok: A stopped; MDM still serves devices and retains valid 50 seats')
    await login(b)
    const renewal = await central(context.request,b,'POST',`/v1/installations/${initial.instance_id}/licenses`,{ action:'renew', seats:80, edition:'enterprise',term:'monthly',add_months:2, ...await stepUp() },201)
    assert.equal(renewal.plan.after.seats_total,80)
    assert.deepEqual(renewal.packages.filter(p => p.counted).map(p => [p.kind,p.seats,p.edition]), [['base',80,'enterprise']])
    await change('switch', b)
    const switched = await state()
    assert.equal(switched.seats,80)
    assert.equal(switched.server_url,b)
    assert.ok(switched.last_check_in)
    console.log('ok: switched via Chrome; renewal 80 seats and verified check-in')
    const offline = await central(context.request,b,'POST','/v1/offline/sign',{ customer_id:customer.id,seats:90,edition:'enterprise',term:'monthly',months:3,request, ...await stepUp() },201)
    await openOffline()
    const filePayload = { name:'license.json', mimeType:'application/json', buffer:Buffer.from(JSON.stringify(offline.license)) }
    await page.getByLabel('Upload signed license').setInputFiles(filePayload)
    await page.getByTestId('confirm-dialog-cancel').click()
    assert.equal((await state()).server_url, b, 'cancelling offline confirmation must keep server_url')
    const uploaded = page.waitForResponse(r => r.url() === `${mdm}/v1/instance/license` && r.request().method() === 'POST')
    await page.getByLabel('Upload signed license').setInputFiles(filePayload)
    await page.getByTestId('confirm-dialog-proceed').click()
    const response = await uploaded
    assert.equal(response.status(),204, await response.text())
    assert.equal(JSON.parse(response.request().postData()).confirm_offline, true)
    await page.getByText('License settings saved.',{ exact:true }).waitFor()
    const imported = await state()
    assert.equal(imported.seats,90)
    assert.ok(!imported.server_url)
    console.log('ok: offline signed file uploaded in Chrome; 90 seats')
    assert.deepEqual(errors,[])
    console.log('ok: no Chrome page errors')
  } finally { await browser.close() }
}

main().catch(e=>{ console.error(e); process.exitCode=1 })
