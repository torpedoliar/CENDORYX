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
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en') })
    const errors = []
    page.on('pageerror', e => errors.push(String(e)))
    await page.goto(`${DASH}/?api=${API}#/policies`)
    await page.locator('input[autocomplete="username"]').fill('owner@sinarlogam.example')
    await page.locator('input[autocomplete="current-password"]').fill('dev-password-change-me')
    await page.getByRole('button', { name: 'Continue', exact: true }).click()

    const editor = page.getByRole('region', { name: /Managed configuration|Konfigurasi terkelola/i })
    await editor.waitFor({ timeout: 25000 })
    await editor.getByLabel(/Reference device|Perangkat referensi/i).selectOption(DEVICE)
    await page.waitForTimeout(1500)
    // A draft left by an earlier run shows its rule instead of the pickers; clear it first.
    const removeRule = editor.getByRole('button', { name: /Remove managed configuration|Hapus konfigurasi terkelola/i })
    if (await removeRule.count()) {
      await removeRule.click()
      await page.getByTestId('confirm-dialog-proceed').click()
      await page.waitForTimeout(500)
    }
    const appSelect = editor.getByLabel(/Application|Aplikasi/i)
    await appSelect.waitFor({ timeout: 30000 })
    await appSelect.selectOption('com.example.oem')
    console.log('ok: schema loaded from the device snapshot')

    // Expand the schema: each Set button reveals the field; bundles reveal their children.
    const expand = async (limit = 10) => {
      for (let i = 0; i < limit; i++) {
        const sets = editor.getByRole('button', { name: /^Set$|^Isi$/ })
        if (!(await sets.count())) return
        await sets.first().click()
        await page.waitForTimeout(300)
      }
    }
    await expand()
    await editor.getByLabel(/Enabled|Diaktifkan/i).check()
    await editor.getByRole('button', { name: /Add entry|Tambah entri/i }).first().click()
    await page.waitForTimeout(400)
    await expand(4)
    console.log('ok: nested fields render from the schema')

    await editor.getByLabel(/Count|Jumlah/i).first().fill('3')
    await editor.getByLabel(/^Mode$/i).first().selectOption('b')
    await page.getByRole('button', { name: /Save draft|Simpan draf/i }).click()
    await page.getByText(/Draft saved|Draf tersimpan|saved/i).first().waitFor({ timeout: 20000 })
    console.log('ok: draft saved with nested values')

    await page.getByRole('button', { name: /^Publish$|^Terbitkan$/i }).click()
    await page.getByText(/Published v\d+\.|Diterbitkan v\d+\./).first().waitFor({ timeout: 20000 })
    console.log('ok: published')

    await page.reload()
    await editor.waitFor({ timeout: 25000 })
    await editor.getByLabel(/Reference device|Perangkat referensi/i).selectOption(DEVICE)
    await page.waitForTimeout(1500)
    const afterReload = editor.getByRole('button', { name: /Remove managed configuration|Hapus konfigurasi terkelola/i })
    await afterReload.waitFor({ timeout: 30000 })
    assert.match(await editor.innerText(), /com\.example\.oem/)
    assert.deepEqual(errors, [])
    console.log('SUMMARY: failures=0')
  } finally {
    await browser.close()
  }
})().catch(e => { console.error(e); process.exitCode = 1 })
