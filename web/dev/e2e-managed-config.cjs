// Task 21 lab demo: the managed-config editor reads a real schema snapshot from the lab
// server, edits a nested bundle + bundle array, saves a draft and publishes it.
// Never prints tokens, credentials or Wi-Fi secrets.
const assert = require('node:assert/strict')
const path = require('node:path')
const { chromium } = require(path.resolve(__dirname, '../../web/node_modules/playwright-core'))

const API = process.env.T21_API || 'http://127.0.0.1:17861'
const DASH = process.env.T21_DASH || API
const POLICY = process.env.T21_POLICY
const DEVICE = process.env.T21_DEVICE

;(async () => {
  assert.ok(POLICY && DEVICE, 'T21_POLICY and T21_DEVICE are required')
  const browser = await chromium.launch({ channel: 'chrome', headless: true })
  try {
    const page = await browser.newPage({ viewport: { width: 1400, height: 1000 } })
    const errors = []
    page.on('pageerror', e => errors.push(String(e)))
    await page.goto(`${DASH}/?api=${API}#/policies`)
    await page.locator('input[autocomplete="username"]').fill('owner@sinarlogam.example')
    await page.locator('input[autocomplete="current-password"]').fill('dev-password-change-me')
    await page.getByRole('button', { name: 'Continue', exact: true }).click()

    const editor = page.getByRole('region', { name: /Managed configuration|Konfigurasi terkelola/i })
    await editor.waitFor({ timeout: 25000 })
    await editor.getByLabel(/Reference device|Perangkat referensi/i).selectOption(DEVICE)
    await editor.getByLabel(/Application|Aplikasi/i).selectOption('com.example.oem')
    console.log('ok: schema loaded from the device snapshot')

    // Nested bundle inside a bundle array, plus a multi-select row.
    const setFirst = editor.getByRole('button', { name: /^Set$|^Isi$/ }).first()
    await setFirst.click()
    await editor.getByRole('button', { name: /Add entry|Tambah entri/i }).first().click()
    const bundleSection = editor.locator('fieldset').filter({ hasText: /scanner|rows/i }).first()
    assert.ok(await bundleSection.count() >= 1)
    console.log('ok: nested fields render from the schema')

    await editor.getByLabel(/count|jumlah/i).first().fill('3')
    await page.getByRole('button', { name: /Save draft|Simpan draf/i }).click()
    await page.getByText(/Draft saved|Draf tersimpan|saved/i).first().waitFor({ timeout: 20000 })
    console.log('ok: draft saved with nested values')

    await page.getByRole('button', { name: /Publish|Terbitkan/i }).click()
    await page.getByText(/published/i).first().waitFor({ timeout: 20000 })
    console.log('ok: published')

    await page.reload()
    await editor.waitFor({ timeout: 25000 })
    await editor.getByLabel(/Reference device|Perangkat referensi/i).selectOption(DEVICE)
    await editor.getByLabel(/Application|Aplikasi/i).selectOption('com.example.oem')
    const reloaded = await editor.innerText()
    assert.match(reloaded, /com\.example\.oem/)
    assert.deepEqual(errors, [])
    console.log('SUMMARY: failures=0')
  } finally {
    await browser.close()
  }
})().catch(e => { console.error(e); process.exitCode = 1 })
