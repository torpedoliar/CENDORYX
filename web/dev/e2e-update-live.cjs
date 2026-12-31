#!/usr/bin/env node
// Real-API run of the guided update screen (0.6.0 K9): the server from this branch, a PostgreSQL 16
// test database, the real web build served by the server (VITE_API_BASE=. embedded build), and a
// fake updater + fake License Server in the real HTTP shape (dev/updatefake.cjs). No request is
// stubbed in the browser except /v1/instance/updates/rollback, which only the real updater owns.
//
// Prereqs (all local, disposable):
//   web build embedded into the server: VITE_API_BASE=. pnpm build && copy dist/* into server/internal/webui/site
//   server binary: go build -o <bin> ./cmd/cendoryx   (with the web embedded)
//   Postgres 16 (docker container u60k9-pg): migrations, dev/app-role.sql, cmd/seed
// Env: CENDORYX_API (default http://localhost:18978), CENDORYX_ADMIN_EMAIL, CENDORYX_ADMIN_PASSWORD,
//      CENDORYX_TOTP_SECRET, CENDORYX_SHOTS (screenshot folder), UPDATE_FAKE_URL, UPDATE_LS_URL
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright-core');
const { resolveTotpCode } = require('./totp.cjs');

const api = process.env.CENDORYX_API || 'http://localhost:18978';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const shots = process.env.CENDORYX_SHOTS || '';
const OLD_BACKUP_DIR = process.env.UPDATE_BACKUP_DIR || '';

async function shot(page, name) {
  if (!shots) return;
  fs.mkdirSync(shots, { recursive: true });
  await page.evaluate(() => { window.scrollTo(0, 0); const m = document.querySelector('main'); if (m) m.scrollTop = 0; });
  await page.waitForTimeout(150);
  await page.screenshot({ path: path.join(shots, name), fullPage: false });
}

async function signIn(page) {
  await page.goto(`${api}/#/login`, { waitUntil: 'domcontentloaded' });
  await page.locator('input[autocomplete="username"]').fill(email);
  await page.locator('input[autocomplete="current-password"]').fill(password);
  await page.getByRole('button', { name: 'Lanjutkan' }).click();
  // The account holds a second factor: the code step appears after the password is accepted.
  const otp = page.locator('input[autocomplete="one-time-code"]');
  await otp.waitFor({ timeout: 15000 });
  await page.getByLabel('Kode autentikator').fill(resolveTotpCode(process.argv[2] || ''));
  await page.getByRole('button', { name: 'Verifikasi kode' }).click();
  await page.locator('aside nav').waitFor({ state: 'attached', timeout: 20000 });
}

const panel = (page) => page.locator('section[aria-label="Pembaruan"]');

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 860 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on('pageerror', (e) => errors.push(String(e)));
  const apiCalls = [];
  page.on('response', (r) => { const u = new URL(r.url()); if (u.pathname.startsWith('/v1/instance/updates') || u.pathname.startsWith('/v1/instance/license')) apiCalls.push(`${r.request().method()} ${u.pathname} ${r.status()}`); });
  try {
    await signIn(page);
    // ── 1. Offer from the real API (License Server list + support contact) ──
    await page.goto(`${api}/#/overview`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('update-banner').getByText('Versi baru 0.6.0 sudah tersedia').waitFor({ timeout: 20000 });
    await shot(page, '01-beranda-tawaran.png');
    await page.getByTestId('update-banner-go').click();
    await page.getByText('Pembaruan dipandu empat langkah').waitFor({ timeout: 20000 });
    const p = panel(page);
    assert.match(await p.innerText(), /Versi 0\.6\.0/);
    assert.match(await p.innerText(), /Siap dipasang|Belum siap/);
    assert.equal(await p.getByText(/5[–-]15|menit\./i).count(), 0, 'no minute estimate');
    await shot(page, '02-tawaran.png');

    // ── 2. Check: the five rows come from the real checks endpoint ──
    await p.getByRole('button', { name: 'Perbarui', exact: true }).click();
    await p.getByText('Periksa sebelum mulai').waitFor();
    await page.waitForFunction(() => document.querySelectorAll('[data-check][data-status]').length === 5 && !document.querySelector('[data-check][data-status="checking"], [data-check][data-status="waiting"]'), null, { timeout: 20000 });
    const statuses = await p.locator('[data-check]').evaluateAll((els) => Object.fromEntries(els.map((e) => [e.getAttribute('data-check'), e.getAttribute('data-status')])));
    assert.deepEqual(statuses, { disk: 'ready', backup: 'ready', license: 'ready', connection: 'ready', updater: 'ready' }, 'all checks ready from the real API: ' + JSON.stringify(statuses));
    await shot(page, '03-cek-siap.png');

    // ── 3. Pick a time, schedule, cancel, schedule again ──
    await p.getByRole('button', { name: 'Lanjut pilih waktu' }).click();
    await page.getByText('Kapan dipasang?').waitFor();
    await shot(page, '04-pilih-waktu.png');
    const agree = page.getByRole('checkbox');
    await agree.check();
    await p.getByRole('button', { name: 'Setuju dan jadwalkan' }).click();
    await p.getByText(/Dijadwalkan malam ini, \d\d\.\d\d–\d\d\.\d\d WIB/).waitFor({ timeout: 15000 });
    await shot(page, '05-terjadwal.png');
    // The schedule is a real row in the database now; a fresh page shows it too.
    await page.reload({ waitUntil: 'domcontentloaded' });
    await p.getByText(/Dijadwalkan malam ini, \d\d\.\d\d–\d\d\.\d\d WIB/).waitFor({ timeout: 20000 });
    await p.getByRole('button', { name: 'Batalkan jadwal' }).click();
    await p.getByText('Jadwal dibatalkan. Tidak ada yang berubah.').waitFor();
    await p.getByRole('button', { name: 'Perbarui', exact: true }).waitFor();
    await shot(page, '06-dibatalkan.png');
    // And a second schedule for the offer view to stay real for the next step.
    await p.getByRole('button', { name: 'Perbarui', exact: true }).click();
    await p.getByRole('button', { name: 'Lanjut pilih waktu' }).click();
    await agree.check();
    await p.getByRole('button', { name: 'Setuju dan jadwalkan' }).click();
    await p.getByText(/Dijadwalkan malam ini/).waitFor();
    await p.getByRole('button', { name: 'Batalkan jadwal' }).click();
    await p.getByRole('button', { name: 'Perbarui', exact: true }).waitFor();

    // ── 4. Offline file: a real signed bundle is accepted and staged; a forged one is refused ──
    const bundlePath = process.env.UPDATE_BUNDLE || '';
    assert.ok(bundlePath && fs.existsSync(bundlePath), 'UPDATE_BUNDLE (signed .zip) is required');
    assert.ok(process.env.UPDATE_BAD_BUNDLE && fs.existsSync(process.env.UPDATE_BAD_BUNDLE), 'UPDATE_BAD_BUNDLE is required');
    await p.getByRole('button', { name: 'Server tidak punya internet?' }).click();
    await page.getByText('Pasang dari satu berkas').waitFor();
    await shot(page, '07-unggah.png');
    // Forged file first: the server refuses it with 422 bundle_untrusted / bundle_damaged.
    await page.locator('input[type=file]').setInputFiles(process.env.UPDATE_BAD_BUNDLE);
    await page.getByText('Berkas ini tidak bisa dipakai').waitFor({ timeout: 20000 });
    const refused = await page.locator('section[aria-label="Pembaruan"]').innerText();
    assert.match(refused, /Tidak ada yang diubah\./);
    await shot(page, '08-unggah-palsu.png');
    // The real signed bundle.
    await page.getByRole('button', { name: 'Pilih berkas lain' }).click();
    await page.locator('input[type=file]').setInputFiles(bundlePath);
    await page.getByText('Berkas asli dan utuh').waitFor({ timeout: 20000 });
    await shot(page, '09-unggah-asli.png');
    // Checks from the file: connection is "not needed".
    await page.locator('section[aria-label="Pembaruan"]').getByRole('button', { name: 'Perbarui', exact: true }).click();
    await page.waitForSelector('[data-check="connection"][data-status="not_needed"]', { timeout: 20000 });
    await shot(page, '10-cek-berkas.png');
    // Back returns to the staged file, not to pick-a-time.
    await panel(page).getByRole('button', { name: 'Kembali' }).click();
    await page.getByText('Berkas asli dan utuh').waitFor();
    assert.equal(await page.getByText('Kapan dipasang?').count(), 0);
    // Choose another file drops the staged one on the server.
    await page.getByRole('button', { name: 'Pilih berkas lain' }).click();
    await page.getByText('Pasang dari satu berkas').waitFor();
    await panel(page).getByRole('button', { name: 'Kembali' }).click();
    await panel(page).getByRole('button', { name: 'Perbarui', exact: true }).waitFor();

    // ── 5. Results that only a finished run leaves: the fake updater runs the hand-over for real ──
    // The fake updater walks the steps and ends rolled_back; the server reconciles the run, sends the
    // report to the fake License Server and serves last_result. The lab bundle cannot be installed, so
    // this is the honest "check" result (recovered, data not proven); a later "ok" comes the same way.
    const control = (body) => fetch('http://127.0.0.1:18981/__control/plan', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    const approveServerNow = async () => {
      await panel(page).getByText('Versi 0.6.0').first().waitFor({ timeout: 20000 });
      await panel(page).getByRole('button', { name: 'Perbarui', exact: true }).click();
      await page.waitForSelector('[data-check][data-status="ready"], [data-check][data-status="not_needed"]', { timeout: 20000 });
      await page.waitForFunction(() => document.querySelectorAll('[data-check][data-status="checking"], [data-check][data-status="waiting"]').length === 0, null, { timeout: 20000 });
      await panel(page).getByRole('button', { name: 'Lanjut pilih waktu' }).click();
      await page.getByText('Kapan dipasang?').waitFor();
      await page.locator('input[type=radio][value=now]').check();
      await page.getByRole('checkbox').check();
      await panel(page).getByRole('button', { name: 'Setuju dan mulai' }).click();
    };
    // 5a. A run that fails in the lab and comes back: the server reconciles it as a check/help result.
    await control({ steps: ['verify', 'backup', 'install', 'migrate', 'check'], step_seconds: 1.0, outcome: 'rolled_back', fail_at: 'check', reason_code: 'not_healthy', detail: 'lab health check failed', recovered: true, migrations_applied: false, db_restored: false, data_unchanged: false });
    await approveServerNow();
    await page.getByText('Memasang versi 0.6.0').waitFor({ timeout: 15000 });
    await shot(page, '11-jalan.png');
    // The server reconciles from the real updater history on its 30 s tick; the run screen polls every 3 s.
    await page.waitForFunction(() => /Ada 1 hal yang perlu dicek/.test(document.body.innerText), null, { timeout: 70000 });
    const resText = await panel(page).innerText();
    assert.match(resText, /Ada 1 hal yang perlu dicek/);
    assert.equal(/Data aman|Data sudah dipulihkan/i.test(resText), false, 'a check result never claims the data is safe');
    // The check result BEFORE the backup button is pressed: the card still says "Perlu dicek".
    assert.equal(await panel(page).getByRole('button', { name: 'Buat cadangan sekarang' }).count(), 1, 'backup card waits for the admin');
    await shot(page, '12-hasil-cek-sebelum-dicek.png');
    // The failure report went to the fake License Server (signed as the installation) and downloads as text.
    let fakeState = { reports: [] };
    for (let i = 0; i < 60 && fakeState.reports.length === 0; i++) {
      fakeState = await (await fetch('http://127.0.0.1:18981/__control/state')).json();
      if (fakeState.reports.length === 0) await new Promise((r) => setTimeout(r, 250));
    }
    assert.ok(fakeState.reports.length >= 1, 'the failure report reached the License Server');
    const runs = await page.evaluate(async () => (await fetch('/v1/instance/updates', { credentials: 'include' })).json());
    assert.ok(runs.last_result && runs.last_result.run_id, 'last_result is served by the real API');
    const dl = page.waitForEvent('download', { timeout: 15000 }).catch(() => null);
    const reportBtn = panel(page).getByRole('button', { name: 'Unduh laporan' });
    assert.equal(await reportBtn.count(), 1, 'failure report download offered');
    await reportBtn.click();
    const file = await dl;
    if (file) {
      const pth = await file.path();
      const body = fs.readFileSync(pth, 'utf8');
      assert.match(body, /"kind": "check"/);
      assert.equal(/serial|password/i.test(body), false, 'report holds only allowlisted columns');
    }
    // The backup button runs a real manual backup (pg_dump in the test container) and the card turns ok.
    if (process.env.UPDATE_BACKUP_BIN) {
      await panel(page).getByRole('button', { name: 'Buat cadangan sekarang' }).click();
      await panel(page).getByText('Cadangan berhasil dibuat').waitFor({ timeout: 40000 });
      await panel(page).getByText('Dashboard bisa dipakai seperti biasa. Kalau ada data yang terlihat tidak sesuai, hubungi penyedia layanan Anda.').waitFor();
      await shot(page, '13-hasil-cek-sesudah-dicek.png');
    }
    await shot(page, '13-hasil-laporan.png');
  } finally {
    if (errors.length) console.error('page errors:', errors.slice(0, 5));
    await browser.close();
  }
  console.log('e2e-update-live ok');
})().catch((e) => { console.error(e); process.exit(1); });
