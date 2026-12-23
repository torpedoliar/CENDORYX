// Task 20 lab demo: print-once QR sheet and live batch progress, against the disposable
// loopback lab only. Never prints the enrollment token or Wi-Fi password.
const assert = require('node:assert/strict')
const { chromium } = require(require('node:path').resolve(__dirname, '../../web/node_modules/playwright-core'))

const M = process.env.T20_MDM || 'http://127.0.0.1:17851'
const D = process.env.T20_DASH || 'http://127.0.0.1:17852'
const GROUP = process.env.T20_GROUP

;(async () => {
  assert.ok(GROUP, 'T20_GROUP is required')
  const browser = await chromium.launch({ channel: 'chrome', headless: true })
  try {
    const page = await browser.newPage({ viewport: { width: 1366, height: 950 } })
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en') })
    const errors = []
    page.on('pageerror', e => errors.push(String(e)))
    // Batches are issued from the full panel under the wizard's "advanced" disclosure.
    const openTokenPanel = async () => {
      await page.getByTestId('enroll-advanced-from-start').locator('summary').first().click({ timeout: 20000 })
      await page.getByTestId('enrollment-issue-card').waitFor({ timeout: 20000 })
    }
    await page.goto(`${D}/?api=${M}#/enrollment`)
    await page.locator('input[autocomplete="username"]').fill('owner@sinarlogam.example')
    await page.locator('input[autocomplete="current-password"]').fill('dev-password-change-me')
    await page.getByRole('button', { name: 'Continue', exact: true }).click()
    await openTokenPanel()

    const used = await page.getByText(/\/\s*\d+/).count()
    assert.ok(used >= 0)
    const rowsBefore = await page.locator('tbody tr').count()

    // Issue a batch through the dashboard controls (group, TTL, quota are selects).
    const issueCard = page.getByTestId('enrollment-issue-card')
    await issueCard.locator('select').nth(0).selectOption(GROUP)
    await issueCard.locator('select').nth(2).selectOption('50')
    await issueCard.getByRole('button', { name: /Issue|Terbitkan/i }).click()

    const sheet = page.getByRole('img', { name: 'QR code' })
    await sheet.waitFor({ timeout: 20000 })
    const printButton = page.getByRole('button', { name: /Print enrollment QR sheet|Cetak lembar QR/i })
    await printButton.waitFor({ timeout: 10000 })
    console.log('ok: batch issued with visible QR and print button')

    // The print sheet renders ONLY on print, is hidden otherwise, and carries no app chrome.
    const printCss = await page.locator('#enrollment-print-sheet style').innerText()
    assert.match(printCss, /@media print/)
    assert.equal(await page.locator('#enrollment-print-sheet').isVisible(), false)

    // Capture the actual print layout: only the sheet is visible under print media.
    await page.emulateMedia({ media: 'print' })
    const visible = await page.locator('#enrollment-print-sheet').isVisible()
    const chromeVisible = await page.getByRole('button', { name: /Reload|Muat ulang/i }).first().isVisible().catch(() => false)
    await page.emulateMedia({ media: 'screen' })
    assert.equal(visible, true, 'print sheet must be visible under print media')
    assert.equal(chromeVisible, false, 'app chrome must be hidden under print media')
    console.log('ok: print media shows only the QR sheet')

    // Close discards the one-time sheet; it cannot be printed again after a reload.
    await page.getByRole('button', { name: /Close|Tutup/i }).last().click()
    await page.reload()
    await openTokenPanel()
    assert.equal(await page.getByRole('button', { name: /Print enrollment QR sheet|Cetak lembar QR/i }).count(), 0)
    assert.equal(await page.getByRole('img', { name: 'QR code' }).count(), 0)
    console.log('ok: reload discards the print-once sheet')

    // Progress stays available after the secret is gone, without any token or password text.
    const progressButtons = page.getByRole('button', { name: /Batch progress|Progres batch/i })
    await progressButtons.first().waitFor({ timeout: 20000 })
    await progressButtons.first().click()
    const progressPanel = page.locator('[aria-label="Batch progress"], [aria-label="Progres batch"]').first()
    await page.getByText(/Currently assigned devices|Perangkat yang masih terdaftar/i).first().waitFor({ timeout: 15000 })
    await progressPanel.getByTestId('batch-rejections').waitFor({ timeout: 10000 })
    const text = await progressPanel.innerText()
    assert.doesNotMatch(text, /CDX-|wifi_password/i)
    console.log('ok: batch progress opens with rejections panel and without secrets')

    assert.deepEqual(errors, [])
    const rowsAfter = await page.locator('tbody tr').count()
    assert.ok(rowsAfter >= rowsBefore)
    console.log(`ok: no page errors (rows ${rowsBefore} -> ${rowsAfter})`)
    console.log('SUMMARY: failures=0')
  } finally {
    await browser.close()
  }
})().catch(e => { console.error(e); process.exitCode = 1 })
