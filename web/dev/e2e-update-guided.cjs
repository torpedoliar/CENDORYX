#!/usr/bin/env node
// Self-contained Playwright harness for the guided update screen (contract 0.6.0, K9): a fake API
// in the shape of K8 (0d5fea1) drives every state of KONTRAK.md 1.6 in Indonesian and English at
// 390 and 1280 px. No server or database needed.
//
// Usage (from web/, after `pnpm build`):
//   node dev/e2e-update-guided.cjs                  all phases
//   node dev/e2e-update-guided.cjs --phase=new      one phase (~1 min each):
//     new | check | time | run | result | upload | docker | banner | access
//   --vw=390 runs only the 390 px viewport (the run phase waits 40 s per viewport: ~60 s each)
// CENDORYX_SHOTS=<folder> saves review screenshots (layar-asli).
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright-core');

const distDir = path.resolve(process.env.DIST || path.join(__dirname, '..', 'dist'));
const shots = process.env.CENDORYX_SHOTS;
const phaseArg = (process.argv.find((a) => a.startsWith('--phase=')) || '').slice(8);
const vwArg = Number((process.argv.find((a) => a.startsWith('--vw=')) || '').slice(5)) || 0;
const only = phaseArg ? new Set(phaseArg.split(',')) : null;
const want = (name) => !only || only.has(name);
const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.png': 'image/png' };
const SITE = '00000000-0000-4000-8000-000000000011';
const NOW = '2026-12-30T09:00:00Z'; // 16:00 WIB
const iso = (ms) => new Date(ms).toISOString();

const OFFER = {
  release_id: 'rel-060', version: '0.6.0', security: false,
  notes: {
    id: [
      { title: 'Pembaruan dipandu empat langkah', text: 'Layar menuntun Anda dari pemeriksaan sampai selesai.' },
      { title: 'Diperiksa dulu sebelum mulai', text: 'Kalau ada yang belum siap, Anda diberi tahu cara membereskannya.' },
      { title: 'Kalau gagal, kembali sendiri', text: 'Versi lama dipasang lagi dan dibuat laporannya.' },
    ],
    en: [
      { title: 'Four-step guided update', text: 'The screen walks you from the check to the end.' },
      { title: 'Checked before starting', text: 'If something is not ready, you are told how to fix it.' },
      { title: 'Back by itself on failure', text: 'The old version is put back and a report is made.' },
    ],
  },
  size_bytes: 300_000_000, since: '2026-12-01T00:00:00Z', days: 29, level: 'info', eligible: true, reason_code: '',
};
const APPROVAL_SCHEDULED = {
  id: 'ap1', version: '0.6.0', source: 'server', status: 'scheduled', start_at: '2026-12-30T18:00:00Z',
  deadline_at: '2026-12-30T20:30:00Z', timezone: 'Asia/Jakarta', approved_by: 'rina@sinarlogam.example', reason_code: '',
};
const CHECKS_OK = [
  { id: 'disk', status: 'ready', reason_code: '', values: { free_bytes: 12e9, need_bytes: 3.4e9 } },
  { id: 'backup', status: 'ready', reason_code: '', values: { at: NOW } },
  { id: 'license', status: 'ready', reason_code: '', values: {} },
  { id: 'connection', status: 'ready', reason_code: '', values: {} },
  { id: 'updater', status: 'ready', reason_code: '', values: {} },
];
const CHECKS_BLOCKED = [
  { id: 'disk', status: 'blocked', reason_code: 'disk_low', values: { free_bytes: 0.4e9, need_bytes: 3e9 } },
  { id: 'backup', status: 'blocked', reason_code: 'backup_failed', values: {} },
  { id: 'license', status: 'blocked', reason_code: 'maintenance_ended', values: { until: '2026-12-12T00:00:00Z' } },
  { id: 'connection', status: 'blocked', reason_code: 'unreachable', values: {} },
  { id: 'updater', status: 'blocked', reason_code: 'updater_down', values: {} },
];
const OLD_BACKUPS = {
  deletable: [
    { name: 'cendoryx-2026-12-01.tar.gz', bytes: 2.4e9, at: '2026-12-01T02:00:00Z' },
    { name: 'pre-update-0.5.0.dump', bytes: 3.4e9, at: '2026-12-20T02:00:00Z' },
  ],
  kept: [], free_after_bytes: 5.8e9,
};
const HIST_OK = { id: 'r0', product: 'cendoryx', from_version: '0.4.9', to_version: '0.5.0', trigger: 'manual', status: 'succeeded', started_at: '2026-11-01T00:00:00Z', finished_at: '2026-11-01T00:05:00Z' };
const result = (kind, extra = {}) => ({
  run_id: 'run-' + kind + '-' + (extra.from_version || '0.5.0'), kind, from_version: '0.5.0', to_version: '0.6.0', finished_at: NOW, reason_code: '',
  facts: { step: 'migrate', migrations_applied: true, db_restored: false, data_unchanged: false, recovered: true, backup_at: '2026-12-30T01:02:00Z' },
  report: { status: 'sent', sent_at: NOW }, ...extra,
});

const DEFAULT_SETTINGS = {
  smtp_addr: '', smtp_from: '', smtp_user: '', alert_email_to: '', alert_telegram_chat_id: '', dashboard_url: '', dashboard_internal_url: '',
  agent_host: '', agent_extra_hosts: '', trusted_proxies: '', agent_apk_ca_pem: '', backup_time: '02:00', backup_dir: '', updates_window_time: '03:00',
  updates_channel: 'stable', agent_update_channel: 'stable', central_maintenance_window_start: '01:00', central_maintenance_window_end: '04:00',
  central_maintenance_window_timezone: 'Asia/Jakarta', session_hours: 8, login_max_attempts: 5, login_lock_seconds: 60, login_lock_max_seconds: 900,
  login_ip_burst: 10, login_ip_per_minute: 20, custody_retention_days: 1825, enroll_per_token_per_minute: 300, enroll_global_per_minute: 1200,
  backup_retention_count: 14, agent_update_rollout_percent: 100, backup_enabled: false, updates_window_enabled: true,
  central_auto_approve_sync_license: false, central_auto_approve_backup: false, central_auto_approve_upgrade: false,
  central_maintenance_window_enabled: false, smtp_password_set: false, telegram_bot_token_set: false, backup_passphrase_set: false,
  secrets_writable: true, agent_apk_ca_set: false,
};
const baseUpdates = (extra = {}) => ({
  current_version: '0.5.0', license_server_url: 'https://ls.example', license_server_error: '', maintenance_until: '2027-12-31T00:00:00Z', license_term: 'annual', license_edition: 'enterprise',
  updater: { configured: true, reachable: true, version: '0.6.0', product: 'cendoryx', mode: 'native', busy: false, rollback_available: false },
  releases: [], history: [HIST_OK], server_time: NOW, install_code: 'CDX-7K2M-91QF', support: { name: 'PT Cendoryx Nusantara', phone: '+62 21 555 0101' },
  offer: null, supported: true, approval: null, window: { start_at: '2026-12-30T18:00:00Z', deadline_at: '2026-12-30T20:30:00Z', timezone: 'Asia/Jakarta' },
  run: null, last_result: null, ...extra,
});

/** The mutable fake server state. reset() returns it to a quiet, offer-pending server. */
function freshState() {
  return {
    admin: { id: 'a1', tenant_id: 't1', role: 'owner', email: 'rina@sinarlogam.example', display_name: 'Rina Wijaya', instance_admin: true },
    updates: baseUpdates({ offer: OFFER }),
    checks: CHECKS_OK,
    checksDelay: 0,
    checksSource: 'server',
    approveCalls: [], deleteCalls: [], bundleCalls: [], notificationsReads: 0,
    downtime: null,            // { status } or { hang: true } to refuse GET /v1/instance/updates
    downtimeLeft: 0,
    approveConflict: null,     // { status, body }
    uploadError: null,         // { status, body } for POST bundle
    backupRuns: [{ id: 'b1', trigger: 'scheduled', status: 'succeeded', started_at: NOW, finished_at: NOW, destination: '/var/lib/cendoryx/backups', size_bytes: 1000 }],
    backupRunResult: 'succeeded',
    group: [],
    groups: [{ key: 'update.available', type: 'update.available', severity: 'info', count: 1, latest_at: NOW, unread: true }],
  };
}

let state = freshState();
const json = (route, body, status = 200) => route.fulfill({ status, json: body });

async function stub(route) {
  const req = route.request();
  const url = new URL(req.url());
  const p = url.pathname;
  const m = req.method();

  if (p === '/v1/auth/me') return json(route, { admin: state.admin, expires_at: '2099-01-01T00:00:00Z' });
  if (p === '/v1/tenant') return json(route, { id: 't1', name: 'PT Sinar Logam' });
  if (p === '/v1/sites') return json(route, { sites: [{ id: SITE, name: 'Gudang Bekasi', time_zone: 'Asia/Jakarta' }], next_page_token: '' });
  if (p === '/v1/groups') return json(route, { groups: [{ id: 'g1', site_id: SITE, name: 'Gudang', device_mode: 'dedicated' }], next_page_token: '' });
  if (p === '/v1/policies') return json(route, { policies: [], next_page_token: '' });
  if (p === '/v1/license') return json(route, { configured: true, state: 'valid', writes_blocked: false, devices_used: 42, seats: 100, edition: 'enterprise', term: 'annual', managed: true });
  if (p === '/v1/overview') return json(route, { devices_total: 42, devices_online: 42, devices_offline: 0, alerts_open: 0, sites: [{ id: SITE, total: 42, online: 42, attention: 0 }] });
  if (p === '/v1/devices') return json(route, { devices: [], next_page_token: '' });
  if (p === '/v1/notifications') {
    if (req.method() === 'POST') { state.notificationsReads++; return route.fulfill({ status: 204 }); }
    return json(route, { generated_at: NOW, unread: state.groups.filter((g) => g.unread).length, truncated: false, groups: url.searchParams.get('scope') === 'resolved' ? [] : state.groups });
  }
  if (p === '/v1/instance/health') return json(route, { database: { ok: true, latency_ms: 1 }, disk: { path: '/', total_bytes: 100, free_bytes: 50, used_bytes: 50 }, certificates: { managed_pki: true }, notifications: { queued: 0, sending: 0, failed: 0, sent_24h: 0 }, devices: { total: 42, online: 42, offline: 0, never_seen: 0 }, agent_versions: [], provisioning: { issues: [] }, checked_at: NOW, last_backup: state.backupRuns[0] });
  if (p === '/v1/instance/settings') {
    if (m === 'PUT') { return json(route, { ...DEFAULT_SETTINGS, ...req.postDataJSON() }); }
    return json(route, DEFAULT_SETTINGS);
  }
  if (p === '/v1/instance/network') return json(route, { managed_pki: true, dashboard_listen: '0.0.0.0:8080', agent_listen: '0.0.0.0:8443', agent_public_url: 'https://10.0.0.5:8443', server_spki_pins: [], leaf_hosts: [], server_ca_pem: '' });
  if (p === '/v1/instance/central-tasks') return json(route, { tasks: [] });
  if (p === '/v1/auth/2fa') return json(route, { enabled: true, required_for_admins: false });
  if (p === '/v1/settings') return json(route, { offline_threshold_minutes: null, alert_email_to: null, alert_telegram_chat_id: null, default_offline_threshold_minutes: 60 });

  if (p === '/v1/instance/backups') return json(route, { runs: state.backupRuns, running: false, default_dir: '/var/lib/cendoryx/backups' });
  if (p === '/v1/instance/backups/run' && m === 'POST') {
    const run = { id: 'b' + (state.backupRuns.length + 1), trigger: 'manual', status: state.backupRunResult, started_at: NOW, finished_at: NOW, destination: '/var/lib/cendoryx/backups', size_bytes: 1000, file_name: 'cendoryx-manual.tar.gz' };
    state.backupRuns.unshift(run);
    return json(route, { run });
  }

  if (p === '/v1/instance/updates' && m === 'GET') {
    if (state.downtime && state.downtime.hang) return; // never answered
    if (state.downtime) return route.fulfill({ status: state.downtime.status || 503, json: { status: 'error', reason: 'server unavailable' } });
    return json(route, state.updates);
  }
  if (p === '/v1/instance/updates/checks' && m === 'GET') {
    if (state.checksDelay) await new Promise((r) => setTimeout(r, state.checksDelay));
    state.checksSource = url.searchParams.get('source') || 'server';
    const items = state.checksSource === 'file' ? state.checks.map((c) => (c.id === 'connection' ? { id: 'connection', status: 'not_needed', reason_code: '', values: {} } : c)) : state.checks;
    return json(route, { items });
  }
  if (p === '/v1/instance/updates/approval' && m === 'POST') {
    const body = req.postDataJSON();
    state.approveCalls.push(body);
    if (state.approveConflict) {
      const c = state.approveConflict;
      return json(route, c.body, 409);
    }
    const now = Date.parse(NOW);
    const approval = body.when === 'now'
      ? { ...APPROVAL_SCHEDULED, status: 'scheduled', start_at: iso(now), deadline_at: iso(now + 30 * 60_000) }
      : { ...APPROVAL_SCHEDULED };
    state.updates = { ...state.updates, approval, ...(body.when === 'now' ? { run: { id: 'run1', to_version: body.version, step: 'verify', step_at: NOW, started_at: NOW } } : {}) };
    return json(route, { approval }, 202);
  }
  if (p === '/v1/instance/updates/approval' && m === 'DELETE') {
    const a = state.updates.approval;
    if (!a || a.status !== 'scheduled') return json(route, { status: 'already_started' }, 409);
    state.updates = { ...state.updates, approval: { ...a, status: 'cancelled' } };
    return route.fulfill({ status: 204 });
  }
  if (p === '/v1/instance/updates/old-backups' && m === 'GET') return json(route, OLD_BACKUPS);
  if (p === '/v1/instance/updates/old-backups/delete' && m === 'POST') {
    const names = req.postDataJSON().names || [];
    state.deleteCalls.push(names);
    state.checks = state.checks.map((c) => (c.id === 'disk' ? { id: 'disk', status: 'ready', reason_code: '', values: { free_bytes: 6.2e9, need_bytes: 3e9 } } : c));
    return json(route, { results: names.map((name) => ({ name, deleted: true })) });
  }
  if (p === '/v1/instance/updates/bundle' && (m === 'POST' || m === 'DELETE')) {
    state.bundleCalls.push(m);
    if (m === 'DELETE') return route.fulfill({ status: 204 });
    if (state.uploadError) return json(route, state.uploadError.body, state.uploadError.status);
    return json(route, { version: '0.6.0', sha256: 'a'.repeat(64), security: false, notes: OFFER.notes, has_android: true });
  }
  if (p.startsWith('/v1/instance/updates/reports/')) {
    if (p.endsWith('/none')) return json(route, { status: 'not_found', reason: 'no report' }, 404);
    return route.fulfill({ status: 200, headers: { 'Content-Type': 'text/plain; charset=utf-8' }, body: 'LAPORAN PEMBARUAN CENDORYX\nHasil: gagal\n' });
  }
  return json(route, {});
}

function startStaticServer() {
  return new Promise((resolve) => {
    const srv = http.createServer((req, res) => {
      const rel = decodeURIComponent(new URL(req.url, 'http://127.0.0.1').pathname).replace(/^\/+/, '');
      const file = path.join(distDir, rel || 'index.html');
      if (!file.startsWith(distDir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) return res.writeHead(404).end();
      res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] || 'application/octet-stream' });
      fs.createReadStream(file).pipe(res);
    });
    srv.listen(0, '127.0.0.1', () => resolve({ server: srv, url: `http://127.0.0.1:${srv.address().port}` }));
  });
}

const T = {
  id: {
    next: 'Lanjut pilih waktu', update: 'Perbarui', later: 'Nanti saja', now: 'Sekarang', schedule: 'Setuju dan jadwalkan', start: 'Setuju dan mulai',
    agree: 'Saya setuju memasang versi 0.6.0.', back: 'Kembali', home: 'Ke Beranda', see: 'Lihat pembaruan', seeResult: 'Lihat hasil',
    upload: 'Server tidak punya internet?', noInternet: 'Server tidak punya internet?',
  },
  en: {
    next: 'Continue to pick a time', update: 'Update', later: 'Later', now: 'Now', schedule: 'Agree and schedule', start: 'Agree and start',
    agree: 'I agree to install version 0.6.0.', back: 'Back', home: 'Go to Beranda', see: 'See update', seeResult: 'See result',
    noInternet: 'Server has no internet?',
  },
};

async function openPanel(page, url, { lang = 'id', admin = true } = {}) {
  state.admin = { ...freshState().admin, instance_admin: admin };
  await page.addInitScript((l) => { if (location.protocol.startsWith('http')) localStorage.setItem('cendoryx.lang', l); }, lang);
  await page.goto(`${url}/?api=${encodeURIComponent(url)}#/settings?tab=server&panel=updates`, { waitUntil: 'domcontentloaded' });
  await page.getByRole('region', { name: lang === 'en' ? 'Updates' : 'Pembaruan' }).or(page.locator('section[aria-label]')).first().waitFor({ timeout: 15000 });
}

(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  if (shots) fs.mkdirSync(shots, { recursive: true });
  const { server, url } = await startStaticServer();
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const shot = async (page, name) => {
    if (!shots) return;
    await page.evaluate(() => { const m = document.querySelector('main'); if (m) m.scrollTop = 0; window.scrollTo(0, 0); });
    await page.waitForTimeout(120);
    await page.screenshot({ path: path.join(shots, name), fullPage: false });
  };
  const results = [];
  const phase = async (name, fn) => {
    if (!want(name)) return;
    const t0 = Date.now();
    await fn();
    results.push(name);
    console.log(`ok ${name} (${((Date.now() - t0) / 1000).toFixed(1)}s)`);
  };
  try {
    for (const [width, height] of [[1280, 860], [390, 844]].filter(([w]) => !vwArg || w === vwArg)) {
      const tag = width < 500 ? '390' : '1280';
      const mk = async (lang = 'id') => {
        state = freshState();
        const context = await browser.newContext({ viewport: { width, height }, hasTouch: width < 500, deviceScaleFactor: width < 500 ? 2 : 1 });
        const page = await context.newPage();
        page.setDefaultTimeout(12000);
        const errors = [];
        page.on('pageerror', (e) => errors.push(String(e)));
        await page.route('**/v1/**', stub);
        await page.addInitScript((l) => { if (location.protocol.startsWith('http')) localStorage.setItem('cendoryx.lang', l); }, lang);
        return { context, page, errors, lang };
      };
      const open = async (page, lang) => {
        await page.goto(`${url}/?api=${encodeURIComponent(url)}#/settings?tab=server&panel=updates`, { waitUntil: 'domcontentloaded' });
        await page.locator('section[aria-label]').first().waitFor({ timeout: 15000 });
      };
      const noScrollX = (page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1);

      // ── new: offer view, ID + EN, notes from the release, security banner, no-JS estimates ──
      await phase('new', async () => {
        for (const lang of ['id', 'en']) {
          const { context, page, errors } = await mk(lang);
          await open(page, lang);
          const t = T[lang];
          const sec = page.locator('section[aria-label]');
          await sec.getByText(lang === 'id' ? 'Pembaruan dipandu empat langkah' : 'Four-step guided update').waitFor();
          await sec.getByRole('button', { name: t.update, exact: true }).waitFor();
          assert.equal(await sec.getByText(/5[–-]15|menit\.|minutes\./i).count(), 0, 'no unmeasured minute estimate');
          // The nightly auto-update field is gone from the screen.
          assert.equal(await page.getByText(/otomatis tiap malam|automatic updates in maintenance/i).count(), 0, 'nightly auto update removed');
          assert.ok(await noScrollX(page), 'no sideways scroll in offer');
          await shot(page, `${tag}-baru-${lang}.png`);
          await sec.getByRole('button', { name: t.update, exact: true }).click();
          await sec.getByText(lang === 'id' ? 'Periksa sebelum mulai' : 'Check before starting').waitFor();
          assert.deepEqual(errors, [], 'no page errors');
          await context.close();
        }
        // Security offer: danger banner in both the panel and Beranda.
        const { context, page, errors } = await mk('id');
        state = freshState();
        state.updates = { ...state.updates, offer: { ...OFFER, security: true, level: 'danger' } };
        await open(page, 'id');
        await page.getByText('Pembaruan keamanan penting').waitFor();
        await page.getByText('Disarankan: keamanan').waitFor({ timeout: 5000 }).catch(() => {});
        await shot(page, `${tag}-b-aman.png`);
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
      });

      // ── check: running -> failing -> fix steps -> all ready -> time ──
      await phase('check', async () => {
        for (const lang of ['id', 'en']) {
          const { context, page, errors } = await mk(lang);
          state = freshState(); state.checksDelay = 900;
          state.checks = CHECKS_BLOCKED.map((c) => (c.id === 'disk' ? { ...c, values: { free_bytes: 0.4e9, need_bytes: 3e9, folder: 'data' } } : c));
          await open(page, lang);
          const t = T[lang];
          await page.getByRole('button', { name: t.update, exact: true }).click();
          await page.getByText(lang === 'id' ? 'Sedang memeriksa. Belum ada yang diubah.' : 'Checking. Nothing has been changed yet.').waitFor();
          await shot(page, `${tag}-cek-jalan-${lang}.png`);
          await page.waitForSelector('[data-check="license"][data-status="blocked"]');
          const sec = page.locator('section[aria-label]');
          // License comes first when blocked (contract 1.2).
          const ids = await sec.locator('[data-check]').evaluateAll((els) => els.map((e) => e.getAttribute('data-check')));
          assert.equal(ids[0], 'license', 'license first when blocked');
          assert.match(await sec.innerText(), lang === 'id' ? /5 hal perlu dibereskan dulu/ : /5 things need fixing first/);
          assert.match(await page.locator('[data-check="disk"]').innerText(), lang === 'id' ? /Disk tempat data tinggal/ : /The disk for data has only/);
          assert.equal(await sec.getByRole('button', { name: t.next }).count(), 0, 'no continue while blocked');
          await shot(page, `${tag}-cek-gagal-${lang}.png`);
          // Fix steps: deletion confirms first, license steps show the install code.
          await sec.getByRole('button', { name: lang === 'id' ? 'Hapus cadangan lama' : 'Delete old backups' }).click();
          await sec.getByText(lang === 'id' ? /2 cadangan lama akan dihapus/ : /2 old backups will be deleted/).waitFor();
          await sec.getByRole('button', { name: lang === 'id' ? /Ya, hapus 2 cadangan lama/ : /Yes, delete 2 old backups/ }).click();
          await page.waitForFunction(() => document.querySelectorAll('[data-check="disk"][data-status="ready"]').length === 1);
          assert.deepEqual(state.deleteCalls[0], ['cendoryx-2026-12-01.tar.gz', 'pre-update-0.5.0.dump']);
          await sec.getByRole('button', { name: lang === 'id' ? /Cara memperpanjang/ : /How to renew/ }).click();
          await sec.getByText('CDX-7K2M-91QF').waitFor();
          assert.ok(await noScrollX(page), 'no sideways scroll in check');
          // Make the rest ready and recheck: the continue button appears.
          state.checks = CHECKS_OK;
          for (const label of (lang === 'id' ? ['Periksa lagi'] : ['Check again'])) {
            await sec.getByRole('button', { name: label }).first().click();
            await page.waitForFunction(() => document.querySelectorAll('[data-check][data-status="ready"]').length === 5);
            break;
          }
          await sec.getByText(lang === 'id' ? 'Semua siap. Belum ada yang diubah.' : 'Everything is ready. Nothing has been changed yet.').waitFor();
          await shot(page, `${tag}-cek-lulus-${lang}.png`);
          assert.deepEqual(errors, [], 'no page errors');
          await context.close();
        }
        // File source: connection is "not needed" (contract 1.2).
        const { context, page, errors } = await mk('id');
        state = freshState();
        state.checks = CHECKS_OK.map((c) => c.id === 'connection' ? { id: 'connection', status: 'not_needed', reason_code: '', values: {} } : c);
        await open(page, 'id');
        await page.getByRole('button', { name: 'Perbarui', exact: true }).click();
        await page.waitForSelector('[data-check="connection"][data-status="not_needed"]');
        await page.getByText('Anda memasang dari berkas, tanpa internet.').waitFor();
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
      });

      // ── time: tonight + agree + schedule, scheduled view, cancel, 2 tabs ──
      await phase('time', async () => {
        for (const lang of ['id', 'en']) {
          const { context, page, errors } = await mk(lang);
          const t = T[lang];
          await open(page, lang);
          await page.getByRole('button', { name: t.update, exact: true }).click();
          await page.getByRole('button', { name: t.next }).click();
          await page.getByText(lang === 'id' ? 'Kapan dipasang?' : 'When to install?').waitFor();
          await page.getByText(lang === 'id' ? 'Malam ini, 01.00–04.00' : 'Tonight, 01:00–04:00').waitFor();
          const sec = page.locator('section[aria-label]');
          // Agreement is required.
          await sec.getByRole('button', { name: t.schedule }).click();
          await page.getByText(lang === 'id' ? 'Centang persetujuan di atas dulu.' : 'Tick the agreement above first.').waitFor();
          assert.equal(state.approveCalls.length, 0, 'no approval without agreement');
          await shot(page, `${tag}-waktu-${lang}.png`);
          await page.getByLabel(t.agree).check();
          await sec.getByRole('button', { name: t.schedule }).click();
          await page.waitForTimeout(1500);
          await page.getByText(lang === 'id' ? 'Dijadwalkan malam ini, 01.00–04.00 WIB' : 'Scheduled for tonight, 01:00–04:00 WIB').waitFor();
          assert.deepEqual(state.approveCalls[0], { version: '0.6.0', release_id: 'rel-060', when: 'window', accept: true });
          await shot(page, `${tag}-terjadwal-${lang}.png`);
          // Cancel returns to the offer.
          await sec.getByRole('button', { name: lang === 'id' ? 'Batalkan jadwal' : 'Cancel schedule' }).click();
          await sec.getByRole('button', { name: t.update, exact: true }).waitFor();
          assert.equal(state.updates.approval.status, 'cancelled');
          // Now: starts at once, "Setuju dan mulai" -> run.
          await sec.getByRole('button', { name: t.update, exact: true }).click();
          await sec.getByRole('button', { name: t.next }).click();
          await page.locator('input[type=radio][value=now]').check();
          await page.getByLabel(t.agree).check();
          await sec.getByRole('button', { name: t.start }).click();
          await sec.getByText(lang === 'id' ? 'Memasang versi 0.6.0' : 'Installing version 0.6.0').waitFor();
          assert.equal(state.approveCalls.at(-1).when, 'now');
          assert.deepEqual(errors, [], 'no page errors');
          await context.close();
        }
        // Two tabs: the second approval gets 409 already_approved and shows the existing schedule.
        const { context, page, errors } = await mk('id');
        await open(page, 'id');
        await page.getByRole('button', { name: 'Perbarui', exact: true }).click();
        await page.getByRole('button', { name: 'Lanjut pilih waktu' }).click();
        await page.getByLabel(/Saya setuju memasang versi 0\.6\.0\./).check();
        state.approveConflict = { body: { status: 'already_approved', approval: { ...APPROVAL_SCHEDULED, approved_by: 'budi@sinarlogam.example' } } };
        await page.getByRole('button', { name: 'Setuju dan jadwalkan' }).click();
        await page.getByText('Dijadwalkan malam ini, 01.00–04.00 WIB').waitFor();
        await page.getByText(/disetujui budi@sinarlogam\.example/).waitFor();
        state.approveConflict = null;
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
      });

      // ── run: progress steps -> server gone 40 s -> result ok (reload is simulated) ──
      await phase('run', async () => {
        const { context, page, errors } = await mk('id');
        await open(page, 'id');
        state.updates = { ...state.updates, offer: null, approval: { ...APPROVAL_SCHEDULED, status: 'starting' } };
        await page.reload({ waitUntil: 'domcontentloaded' });
        await page.getByText('Memasang versi 0.6.0').waitFor();
        await page.locator('[data-step="verify"][data-state="run"]').waitFor();
        const bar = page.getByRole('progressbar', { name: 'Kemajuan pembaruan' });
        assert.equal(await bar.getAttribute('aria-valuenow'), '0');
        await shot(page, `${tag}-jalan.png`);
        // The updater moves on to backup.
        state.updates = { ...state.updates, run: { id: 'run1', to_version: '0.6.0', step: 'backup', step_at: NOW, started_at: NOW } };
        await page.locator('[data-step="verify"][data-state="done"]').waitFor({ timeout: 8000 });
        await page.locator('[data-step="backup"][data-state="run"]').waitFor();
        assert.match(await page.locator('[data-step="backup"]').innerText(), /Berjalan/);
        await page.getByText('Halaman ini boleh ditutup').waitFor();
        await shot(page, `${tag}-jalan-2.png`);
        // Server goes away for 40 s: calm waiting page, retries every 3 s, then the result.
        state.updates = { ...state.updates, run: { id: 'run1', to_version: '0.6.0', step: 'install', step_at: NOW, started_at: NOW } };
        await page.locator('[data-step="install"][data-state="run"]').waitFor({ timeout: 8000 });
        state.downtime = { status: 503 };
        await page.getByText('Server sedang dipasang ulang').waitFor({ timeout: 8000 });
        assert.equal(await page.getByRole('button', { name: 'Coba sambungkan sekarang' }).count(), 1);
        await shot(page, `${tag}-tunggu.png`);
        await page.waitForTimeout(9000);
        assert.ok(await page.getByText('Server sedang dipasang ulang').isVisible(), 'still calm after 9 s down');
        assert.doesNotMatch(await page.locator('body').innerText(), /503|error|gagal/i);
        // After 40 s down the server answers again, still installing (step migrate): back to the run view.
        await page.waitForTimeout(31_000);
        state.downtime = null;
        state.updates = { ...state.updates, approval: { ...APPROVAL_SCHEDULED, status: 'started' }, run: { id: 'run1', to_version: '0.6.0', step: 'migrate', step_at: NOW, started_at: NOW }, last_result: null };
        await page.locator('[data-step="migrate"][data-state="run"]').waitFor({ timeout: 12000 });
        await page.getByRole('progressbar', { name: 'Kemajuan pembaruan' }).waitFor();
        assert.equal(await page.getByText('Server sedang dipasang ulang').count(), 0, 'waiting page is gone');
        await shot(page, `${tag}-jalan-3.png`);
        // Completion: last_result ok, no run. The page must reload in full (old web files are gone).
        const reloaded = page.waitForEvent('load', { timeout: 12000 });
        state.updates = { ...state.updates, run: null, last_result: result('ok', { finished_at: NOW }) };
        await reloaded;
        await page.locator('section[aria-label]').first().waitFor({ timeout: 15000 });
        await page.getByText('Berhasil. Versi 0.6.0 sudah terpasang').waitFor({ timeout: 8000 });
        assert.match(await page.locator('section[aria-label]').innerText(), /diperiksa sehat\. Hari ini pukul \d\d[.:]\d\d\./);
        await shot(page, `${tag}-ok.png`);
        assert.equal(await page.getByText('Laporan kegagalan').count(), 0, 'no failure report on success');
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
      });

      // ── result: the five kinds of 1.6, ID + EN; 'check' never writes "Data aman" ──
      await phase('result', async () => {
        const kinds = ['not_started', 'restored', 'check', 'help'];
        for (const lang of ['id', 'en']) {
          for (const kind of kinds) {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            const r = kind === 'not_started' ? result('not_started', { reason_code: 'disk_low', recover: false })
              : kind === 'restored' ? result('restored', { reason_code: 'migration_failed', facts: { step: 'migrate', migrations_applied: true, db_restored: true, data_unchanged: true, recovered: true, backup_at: '2026-12-30T01:02:00Z' } })
                : kind === 'check' ? result('check', { reason_code: 'not_healthy', facts: { step: 'migrate', migrations_applied: true, db_restored: false, data_unchanged: false, recovered: true, backup_at: '2026-12-30T01:02:00Z' } })
                  : result('help', { reason_code: 'migration_failed', facts: { step: 'migrate', migrations_applied: true, db_restored: false, recovered: false, backup_at: '2026-12-30T01:02:00Z' } });
            if (kind === 'not_started') r.facts = { step: 'verify', recovered: true, data_unchanged: true, disk_folder: 'program' };
            state.updates = { ...state.updates, offer: null, last_result: r };
            await open(page, lang);
            const text = await page.locator('section[aria-label]').innerText();
            if (kind === 'not_started') {
              assert.match(text, lang === 'id' ? /Pembaruan tidak jadi dimulai\. Tidak ada yang berubah\./ : /The update did not start\. Nothing was changed\./);
              assert.match(text, lang === 'id' ? /Data tidak disentuh/ : /No data was touched/);
              assert.match(text, lang === 'id' ? /Sebab: Disk tempat program penuh\./ : /Cause: The disk for programs was full\./);
            } else if (kind === 'restored') {
              assert.match(text, lang === 'id' ? /sudah kembali otomatis/ : /already back automatically/);
              assert.match(text, lang === 'id' ? /Data sudah dipulihkan/ : /Data was restored/);
            } else if (kind === 'check') {
              assert.match(text, lang === 'id' ? /Ada 1 hal yang perlu dicek/ : /One thing needs checking/);
              assert.match(text, lang === 'id' ? /Cadangan sebelum pembaruan tersimpan/ : /backup made before the update is kept/);
              assert.equal(/Data aman|Data is safe/i.test(text), false, 'check never says the data is safe');
              await page.getByRole('button', { name: lang === 'id' ? 'Buat cadangan sekarang' : 'Back up now' }).click();
              await page.getByText(lang === 'id' ? 'Cadangan baru berhasil dibuat barusan.' : 'A new backup was just made successfully.').waitFor();
              await page.getByText(lang === 'id' ? 'Cadangan berhasil dibuat' : 'Backup made successfully').waitFor();
              await page.getByText(lang === 'id' ? 'Kalau ada data yang terlihat tidak sesuai, hubungi penyedia layanan Anda.' : 'If any data looks wrong, contact your service provider.').waitFor();
            } else {
              assert.match(text, lang === 'id' ? /belum pulih sendiri/ : /did not recover by itself/);
              assert.match(text, /CDX-7K2M-91QF/);
              assert.equal(/terminal|pulihkan sendiri|restore it yourself/i.test(text), false, 'help never tells to restore');
            }
            if (kind === 'not_started') assert.match(text, lang === 'id' ? /Data tidak disentuh/ : /No data was touched/);
            else if (kind === 'restored') assert.match(text, lang === 'id' ? /Data sudah dipulihkan/ : /Data was restored/);
            else assert.equal(/Data aman|Data is safe|Data sudah dipulihkan|Data was restored|Data tidak disentuh|No data was touched/i.test(text), false, kind + ' never claims the data is safe');
            assert.ok(await noScrollX(page), 'no sideways scroll in result ' + kind);
            await shot(page, `${tag}-gagal-${kind}-${lang}.png`);
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
        }
        // An unknown disk folder keeps the general sentence.
        {
          const { context, page, errors } = await mk('id');
          state = freshState();
          state.updates = { ...state.updates, offer: null, approval: { ...APPROVAL_SCHEDULED, status: 'started' }, last_result: result('not_started', { reason_code: 'disk_low', facts: { step: 'verify', recovered: true, data_unchanged: true, disk_folder: 'kulkas' } }) };
          await open(page, 'id');
          await page.getByText('Sebab: Tempat penyimpanan server penuh.').waitFor();
          assert.equal(await page.getByText(/disk kulkas/i).count(), 0, 'an unknown folder is never shown');
          assert.deepEqual(errors, [], 'no page errors');
          await context.close();
        }
        // restored without data_unchanged (db_restored alone) must read like check, never like restored.
        for (const lang of ['id', 'en']) {
          const { context, page, errors } = await mk(lang);
          state = freshState();
          state.updates = { ...state.updates, offer: null, approval: { ...APPROVAL_SCHEDULED, status: 'started' }, last_result: result('restored', { reason_code: 'migration_failed', facts: { step: 'migrate', migrations_applied: true, db_restored: true, data_unchanged: false, recovered: true, backup_at: '2026-12-30T01:02:00Z' } }) };
          await open(page, lang);
          const text = await page.locator('section[aria-label]').innerText();
          assert.match(text, lang === 'id' ? /Ada 1 hal yang perlu dicek/ : /One thing needs checking/);
          assert.equal(/Data sudah dipulihkan|Data was restored/i.test(text), false, 'unproven restored never claims the data is back');
          assert.match(text, lang === 'id' ? /Cadangan sebelum pembaruan tersimpan/ : /backup made before the update is kept/);
          await shot(page, `${tag}-gagal-restored-tanpa-bukti-${lang}.png`);
          assert.deepEqual(errors, [], 'no page errors');
          await context.close();
        }
        // ok: the success screen + reload behaviour is covered in run; here English + full shot.
        const { context, page, errors } = await mk('en');
        state = freshState();
        state.updates = { ...state.updates, offer: null, approval: { ...APPROVAL_SCHEDULED, status: 'started' }, last_result: result('ok') };
        await open(page, 'en');
        await page.getByText('Success. Version 0.6.0 is installed').waitFor();
        await page.getByText('What changed').waitFor();
        await shot(page, `${tag}-ok-en.png`);
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
      });

      // ── next: a finished, safe result never locks the next update (offer or offline file stay one click away) ──
      await phase('next', async () => {
        for (const lang of ['id', 'en']) {
          const t = T[lang];
          const noOffer = lang === 'id' ? 'Pasang dari berkas lain' : 'Install from another file';
          const nextTitle = lang === 'id' ? 'Ada versi lebih baru' : 'A newer version is waiting';
          const nextOffer = lang === 'id' ? 'Lihat versi 0.6.1' : 'See version 0.6.1';
          const otherTitle = lang === 'id' ? 'Pasang dari berkas lain' : 'Install from another file';
          const OFFER2 = { ...OFFER, release_id: 'rel-061', version: '0.6.1' };
          const mkResult = (kind) => kind === 'ok' ? result('ok', { finished_at: NOW })
            : kind === 'restored' ? result('restored', { reason_code: 'migration_failed', facts: { step: 'migrate', migrations_applied: true, db_restored: true, data_unchanged: true, recovered: true, backup_at: '2026-12-30T01:02:00Z' } })
              : kind === 'check' ? result('check', { reason_code: 'not_healthy', facts: { step: 'migrate', migrations_applied: true, db_restored: false, data_unchanged: false, recovered: true, backup_at: '2026-12-30T01:02:00Z' } })
                : kind === 'not_started' ? result('not_started', { reason_code: 'disk_low', facts: { step: 'verify', recovered: true, data_unchanged: true, disk_folder: 'program' } })
                  : result('help', { reason_code: 'migration_failed', facts: { step: 'migrate', migrations_applied: true, db_restored: false, recovered: false, backup_at: '2026-12-30T01:02:00Z' } });
          const kindTitle = (kind) => ({
            ok: lang === 'id' ? 'Berhasil. Versi 0.6.0 sudah terpasang' : 'Success. Version 0.6.0 is installed',
            restored: lang === 'id' ? 'Pembaruan gagal, sudah kembali otomatis' : 'Update failed, already back automatically',
            check: lang === 'id' ? 'Pembaruan gagal, sudah kembali. Ada 1 hal yang perlu dicek' : 'Update failed, already back. One thing needs checking',
            not_started: lang === 'id' ? 'Pembaruan tidak jadi dimulai. Tidak ada yang berubah.' : 'The update did not start. Nothing was changed.',
            help: lang === 'id' ? 'Pembaruan gagal dan belum pulih sendiri' : 'Update failed and did not recover by itself',
          })[kind];
          // Every safe kind, with an offer waiting: the result stays, the offer and the offline file are one click away.
          for (const kind of ['ok', 'restored', 'check', 'not_started']) {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = { ...state.updates, offer: OFFER2, approval: { ...APPROVAL_SCHEDULED, status: 'started' }, last_result: mkResult(kind) };
            await open(page, lang);
            const sec = page.locator('section[aria-label]');
            const text = await sec.innerText();
            assert.ok(text.includes(kindTitle(kind)), kind + ': the result is still shown first');
            // History, report and the check-backup card are kept.
            assert.match(text, /Riwayat pembaruan|Update history/);
            await sec.getByText(nextTitle).waitFor();
            assert.ok(await sec.getByRole('button', { name: nextOffer }).isVisible(), kind + ' offers the waiting version');
            assert.ok(await sec.getByRole('button', { name: t.noInternet }).isVisible(), kind + ' keeps "Server has no internet?"');
            assert.ok(await noScrollX(page), 'no sideways scroll in next card');
            if (kind === 'restored' || kind === 'check') assert.equal(await sec.getByRole('button', { name: /Unduh laporan|Download report/ }).count(), 1, kind + ' keeps the report');
            if (kind === 'check') assert.equal(await sec.getByRole('button', { name: lang === 'id' ? 'Buat cadangan sekarang' : 'Back up now' }).count(), 1, 'check keeps the backup card');
            // Nothing was started or approved by showing the card.
            assert.equal(state.approveCalls.length, 0, 'no approval without a click');
            assert.equal(state.bundleCalls.length, 0, 'no upload without a click');
            // The offer button shows the offer (with the existing "Server tidak punya internet?" and Update, nothing running).
            await sec.getByRole('button', { name: nextOffer }).click();
            await sec.getByRole('button', { name: t.update, exact: true }).waitFor();
            assert.match(await sec.innerText(), /Versi 0\.6\.1|Version 0\.6\.1/);
            assert.equal(state.approveCalls.length, 0, 'offer does not start anything');
            await shot(page, `${tag}-lanjut-tawaran-${kind}-${lang}.png`);
            // Back from that offer = a fresh read: the result shows again with its own way out beside the offer.
            await page.reload({ waitUntil: 'domcontentloaded' });
            await sec.getByText(nextTitle).waitFor({ timeout: 15000 });
            assert.ok((await sec.innerText()).includes(kindTitle(kind)), 'the result is not hidden for good by the offer button');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // No offer (offline install): the result still leads to "Server tidak punya internet?" and the file picker.
          for (const kind of ['ok', 'restored', 'check', 'not_started']) {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = { ...state.updates, offer: null, approval: { ...APPROVAL_SCHEDULED, status: 'started' }, last_result: mkResult(kind) };
            await open(page, lang);
            const sec = page.locator('section[aria-label]');
            const text = await sec.innerText();
            assert.ok(text.includes(kindTitle(kind)));
            await sec.getByText(otherTitle).waitFor();
            await sec.getByRole('button', { name: t.noInternet }).click();
            await page.getByText(lang === 'id' ? 'Pasang dari satu berkas' : 'Install from one file').waitFor();
            // A new file can be chosen and verified without touching any database; nothing runs by itself.
            await page.locator('input[type=file]').setInputFiles({ name: 'cendoryx-mdm-0.6.1.zip', mimeType: 'application/zip', buffer: Buffer.from('zip') });
            await page.getByText(lang === 'id' ? 'Berkas asli dan utuh' : 'Genuine and complete file').waitFor();
            assert.equal(state.approveCalls.length, 0, 'choosing a file never starts the update');
            // "Choose another file" then Back returns to the result (not to an offer that does not exist).
            await sec.getByRole('button', { name: lang === 'id' ? 'Pilih berkas lain' : 'Choose another file' }).click();
            await page.getByText(lang === 'id' ? 'Pasang dari satu berkas' : 'Install from one file').waitFor();
            await sec.getByRole('button', { name: t.back }).click();
            await sec.getByText(otherTitle).waitFor();
            assert.ok((await sec.innerText()).includes(kindTitle(kind)), 'back from the picker returns to the result');
            assert.equal(state.deleteCalls.length, 0);
            await shot(page, `${tag}-lanjut-berkas-${kind}-${lang}.png`);
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // help keeps its restrictions: no offer, no offline file, no retry while waiting for the provider.
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = { ...state.updates, offer: OFFER2, approval: { ...APPROVAL_SCHEDULED, status: 'started' }, last_result: mkResult('help') };
            await open(page, lang);
            const sec = page.locator('section[aria-label]');
            const text = await sec.innerText();
            assert.ok(text.includes(kindTitle('help')));
            assert.equal(await sec.getByText(nextTitle).count(), 0, 'help shows no next-version card');
            assert.equal(await sec.getByText(otherTitle).count(), 0, 'help shows no other-file card');
            assert.equal(await sec.getByRole('button', { name: t.noInternet }).count(), 0, 'help offers no offline file');
            assert.equal(await sec.getByRole('button', { name: nextOffer }).count(), 0, 'help offers no next version');
            assert.equal(await sec.getByRole('button', { name: t.update, exact: true }).count(), 0, 'help offers no update button');
            assert.equal(await sec.getByRole('button', { name: lang === 'id' ? 'Hapus cadangan lama' : 'Delete old backups' }).count(), 0);
            // The warning, the install number and the report stay.
            assert.match(text, /CDX-7K2M-91QF/);
            assert.equal(await sec.getByRole('button', { name: /Unduh laporan|Download report/ }).count(), 1, 'help keeps the report');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // While a schedule or a run is active the result screen shows neither road (an old result is never acted on).
          for (const active of [{ approval: { ...APPROVAL_SCHEDULED, status: 'scheduled' } }, { run: { id: 'run1', to_version: '0.6.1', step: 'install', step_at: NOW, started_at: NOW } }]) {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = { ...state.updates, offer: OFFER2, approval: { ...APPROVAL_SCHEDULED, status: 'started' }, last_result: mkResult('restored'), ...active };
            await open(page, lang);
            const sec = page.locator('section[aria-label]');
            // The panel shows the schedule / the run, not the finished result with its roads.
            assert.equal(await sec.getByText(nextTitle).count(), 0, 'active update hides the next-version card');
            assert.equal(await sec.getByText(otherTitle).count(), 0, 'active update hides the other-file card');
            assert.equal(await sec.getByRole('button', { name: t.noInternet }).count(), 0, 'active update hides the offline file button');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
        }
      });

      // ── help: provider contact (name/phone) and installation number appear wherever help is needed ──
      await phase('help', async () => {
        const CONTACT = { id: 'Kontak: PT Cendoryx Nusantara, +62 21 555 0101', en: 'Contact: PT Cendoryx Nusantara, +62 21 555 0101' };
        const CODE = { id: 'Nomor pemasangan: CDX-7K2M-91QF', en: 'Installation number: CDX-7K2M-91QF' };
        const COPY = { id: 'Salin nomor pemasangan', en: 'Copy installation number' };
        const generic = { id: 'Hubungi penyedia layanan Anda hari ini.', en: 'Contact your service provider today.' };
        const helpRes = () => result('help', { reason_code: 'migration_failed', facts: { step: 'migrate', migrations_applied: true, db_restored: false, recovered: false, backup_at: '2026-12-30T01:02:00Z' } });
        const started = { ...APPROVAL_SCHEDULED, status: 'started' };
        for (const lang of ['id', 'en']) {
          // help result: contact line, installation number and one copy button; generic sentence stays.
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = { ...state.updates, offer: null, approval: started, last_result: helpRes() };
            await open(page, lang);
            const sec = page.locator('section[aria-label]');
            const text = await sec.innerText();
            assert.ok(text.includes(CONTACT[lang]), 'help shows the provider contact');
            assert.ok(text.includes(CODE[lang]), 'help shows the installation number');
            assert.ok(text.includes(generic[lang]), 'generic provider words stay when the contact is shown');
            assert.equal(await sec.getByRole('button', { name: COPY[lang] }).count(), 1, 'help keeps one copy button');
            assert.equal(await sec.getByRole('button', { name: /terminal|pulihkan sendiri|restore it yourself/i }).count(), 0);
            assert.ok(await noScrollX(page), 'no sideways scroll in help result');
            await shot(page, `${tag}-bantuan-hasil-${lang}.png`);
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // License Server unreachable: the contact saved earlier is still shown (KONTRAK 1.9).
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = baseUpdates({ offer: null, license_server_error: 'unreachable', approval: started, last_result: helpRes() });
            await open(page, lang);
            const text = await page.locator('section[aria-label]').innerText();
            assert.ok(text.includes(CONTACT[lang]), 'contact stays when the License Server is down');
            assert.ok(text.includes(CODE[lang]), 'installation number stays when the License Server is down');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // Empty contact: no contact line at all, the generic "penyedia layanan Anda" words stay, number stays.
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = { ...baseUpdates({ offer: null, approval: started, last_result: helpRes() }), support: { name: '', phone: '' } };
            await open(page, lang);
            const text = await page.locator('section[aria-label]').innerText();
            assert.equal(/Kontak:|Contact:/.test(text), false, 'no contact line when the support is empty');
            assert.ok(text.includes(generic[lang]), 'generic words stay when the contact is empty');
            assert.ok(text.includes(CODE[lang]), 'installation number stays when the contact is empty');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // One part only: never a dangling comma.
          for (const [support, want] of [
            [{ name: 'PT Cendoryx Nusantara', phone: '' }, { id: 'Kontak: PT Cendoryx Nusantara', en: 'Contact: PT Cendoryx Nusantara' }],
            [{ name: '', phone: '+62 21 555 0101' }, { id: 'Kontak: +62 21 555 0101', en: 'Contact: +62 21 555 0101' }],
          ]) {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = { ...baseUpdates({ offer: null, approval: started, last_result: helpRes() }), support };
            await open(page, lang);
            const text = await page.locator('section[aria-label]').innerText();
            assert.ok(text.includes(want[lang]), 'one-part contact is shown: ' + JSON.stringify(support));
            assert.equal(/Kontak:[^\n]*,\s*$/m.test(text), false, 'no dangling comma');
            assert.equal((text.match(/Kontak:|Contact:/g) || []).length, 1, 'the contact is printed once');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // check result: contact and installation number beside the warning, the backup card and Home.
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = {
              ...state.updates, offer: null, approval: started,
              last_result: result('check', { reason_code: 'not_healthy', facts: { step: 'migrate', migrations_applied: true, db_restored: false, data_unchanged: false, recovered: true, backup_at: '2026-12-30T01:02:00Z' } }),
            };
            await open(page, lang);
            const sec = page.locator('section[aria-label]');
            const text = await sec.innerText();
            assert.ok(text.includes(CONTACT[lang]), 'check shows the provider contact');
            assert.ok(text.includes(CODE[lang]), 'check shows the installation number');
            assert.equal(/Data aman|Data is safe/i.test(text), false, 'check never says the data is safe');
            await page.getByRole('button', { name: lang === 'id' ? 'Buat cadangan sekarang' : 'Back up now' }).click();
            await page.getByText(lang === 'id' ? 'Cadangan berhasil dibuat' : 'Backup made successfully').waitFor();
            assert.ok((await sec.innerText()).includes(CONTACT[lang]), 'contact stays after the backup succeeds');
            await shot(page, `${tag}-bantuan-cek-${lang}.png`);
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // Check screen: license steps, updater steps and a failed backup show contact + installation number.
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.checks = CHECKS_BLOCKED;
            state.backupRunResult = 'failed';
            await open(page, lang);
            await page.getByRole('button', { name: T[lang].update, exact: true }).click();
            await page.getByText(lang === 'id' ? 'Periksa sebelum mulai' : 'Check before starting').waitFor();
            const sec = page.locator('section[aria-label]');
            await sec.getByRole('button', { name: lang === 'id' ? 'Cara memperpanjang' : 'How to renew' }).click();
            let t = await sec.innerText();
            assert.ok(t.includes(CONTACT[lang]), 'license steps show the provider contact');
            assert.ok(t.includes(CODE[lang]), 'license steps show the installation number');
            assert.equal(await sec.getByRole('button', { name: COPY[lang] }).count(), 1, 'license steps have one copy button');
            await shot(page, `${tag}-bantuan-lisensi-${lang}.png`);
            await sec.getByRole('button', { name: lang === 'id' ? 'Cara menyalakannya' : 'How to turn it on' }).click();
            t = await sec.innerText();
            assert.ok(t.includes(CONTACT[lang]), 'updater steps show the provider contact');
            assert.ok(t.includes(CODE[lang]), 'updater steps show the installation number');
            await sec.getByRole('button', { name: lang === 'id' ? 'Buat cadangan sekarang' : 'Back up now' }).click();
            await page.getByText(lang === 'id' ? 'Cadangan tetap belum berhasil. Hubungi penyedia layanan Anda.' : 'The backup still did not succeed. Contact your service provider.').waitFor();
            t = await sec.innerText();
            assert.ok(t.includes(CONTACT[lang]), 'a failed backup shows the provider contact');
            assert.ok(t.includes(CODE[lang]), 'a failed backup shows the installation number');
            assert.ok(await noScrollX(page), 'no sideways scroll in check help');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // Waiting too long: contact + number + copy button on the standalone page; generic words kept.
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            await page.addInitScript(() => { const real = Date.now; window.__skew = 0; Date.now = () => real() + (window.__skew || 0); });
            state.updates = { ...state.updates, offer: null, approval: { ...APPROVAL_SCHEDULED, status: 'starting' }, last_result: null };
            await open(page, lang);
            await page.getByText(lang === 'id' ? 'Memasang versi 0.6.0' : 'Installing version 0.6.0').waitFor();
            state.downtime = { status: 503 };
            await page.getByText(lang === 'id' ? 'Server sedang dipasang ulang' : 'The server is being reinstalled').waitFor({ timeout: 8000 });
            await page.evaluate(() => { window.__skew = 31 * 60_000; });
            const dlg = page.getByRole('dialog');
            await dlg.getByText(lang === 'id' ? 'Belum tersambung lagi' : 'Not connected again yet').waitFor({ timeout: 5000 });
            const t = await dlg.innerText();
            assert.ok(t.includes(CONTACT[lang]), 'long wait shows the provider contact');
            assert.ok(t.includes(CODE[lang]), 'long wait shows the installation number');
            assert.equal(await dlg.getByRole('button', { name: COPY[lang] }).count(), 1, 'long wait has one copy button');
            assert.ok(await noScrollX(page), 'no sideways scroll in waiting page');
            await shot(page, `${tag}-bantuan-menunggu-${lang}.png`);
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // not_started: "Periksa lagi" checks again or opens the file picker; nothing is approved.
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = {
              ...state.updates, offer: { ...OFFER, release_id: 'rel-061', version: '0.6.1' }, approval: started,
              history: [{ ...HIST_OK, id: 'run-not_started-0.5.0', trigger: 'manual', status: 'rolled_back' }, HIST_OK],
              last_result: result('not_started', { reason_code: 'disk_low', facts: { step: 'verify', recovered: true, data_unchanged: true, disk_folder: 'program' } }),
            };
            await open(page, lang);
            const sec = page.locator('section[aria-label]');
            assert.ok((await sec.innerText()).includes(lang === 'id' ? 'Pembaruan tidak jadi dimulai. Tidak ada yang berubah.' : 'The update did not start. Nothing was changed.'));
            await sec.getByRole('button', { name: lang === 'id' ? 'Periksa lagi' : 'Check again' }).click();
            await page.getByText(lang === 'id' ? 'Periksa sebelum mulai' : 'Check before starting').waitFor();
            assert.equal(state.checksSource, 'server', 'online not_started rechecks the offered version');
            assert.equal(state.approveCalls.length, 0, 'recheck never approves');
            assert.equal(state.bundleCalls.length, 0, 'recheck never uploads');
            await page.getByText('0.6.1').first().waitFor();
            await shot(page, `${tag}-bantuan-periksa-lagi-${lang}.png`);
            await sec.getByRole('button', { name: T[lang].back }).click();
            await page.getByText(lang === 'id' ? 'Pembaruan tidak jadi dimulai. Tidak ada yang berubah.' : 'The update did not start. Nothing was changed.').waitFor();
            assert.equal(state.approveCalls.length, 0, 'back from recheck approves nothing');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // not_started after a file upload (or with no offer): the file must be chosen again; no approval.
          for (const [trigger, offer] of [['upload', { ...OFFER, release_id: 'rel-061', version: '0.6.1' }], ['manual', null]]) {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = {
              ...state.updates, offer, approval: started,
              history: [{ ...HIST_OK, id: 'run-not_started-0.5.0', trigger, status: 'rolled_back' }, HIST_OK],
              last_result: result('not_started', { reason_code: 'disk_low', facts: { step: 'verify', recovered: true, data_unchanged: true, disk_folder: 'program' } }),
            };
            await open(page, lang);
            await page.locator('section[aria-label]').getByRole('button', { name: lang === 'id' ? 'Periksa lagi' : 'Check again' }).click();
            await page.getByText(lang === 'id' ? 'Pasang dari satu berkas' : 'Install from one file').waitFor();
            assert.equal(state.approveCalls.length, 0, 'file recheck never approves');
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
          // Beranda banner for help: generic line plus the contact when available.
          {
            const { context, page, errors } = await mk(lang);
            state = freshState();
            state.updates = baseUpdates({ offer: null, approval: started, last_result: helpRes() });
            await page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'domcontentloaded' });
            const banner = page.getByTestId('update-banner');
            await banner.waitFor();
            const t = await banner.innerText();
            assert.ok(t.includes(lang === 'id' ? 'Belum pulih sendiri. Hubungi penyedia layanan Anda.' : 'Not recovered by itself. Contact your service provider.'));
            assert.ok(t.includes(CONTACT[lang]), 'banner shows the provider contact');
            await shot(page, `${tag}-bantuan-banner-${lang}.png`);
            assert.deepEqual(errors, [], 'no page errors');
            await context.close();
          }
        }
      });

      // ── upload: pick file -> verifying -> genuine -> update -> check (file) ──
      await phase('upload', async () => {
        for (const lang of ['id', 'en']) {
          const { context, page, errors } = await mk(lang);
          const t = T[lang];
          await open(page, lang);
          await page.getByRole('button', { name: t.noInternet }).click();
          await page.getByText(lang === 'id' ? 'Pasang dari satu berkas' : 'Install from one file').waitFor();
          await shot(page, `${tag}-off-unggah-${lang}.png`);
          await page.locator('input[type=file]').setInputFiles({ name: 'cendoryx-mdm-0.6.0.zip', mimeType: 'application/zip', buffer: Buffer.from('zip') });
          await page.getByText(lang === 'id' ? 'Berkas asli dan utuh' : 'Genuine and complete file').waitFor();
          await shot(page, `${tag}-off-asli-${lang}.png`);
          await page.getByRole('button', { name: t.update, exact: true }).click();
          await page.getByText(lang === 'id' ? 'Periksa sebelum mulai' : 'Check before starting').waitFor();
          await page.getByText(lang === 'id' ? 'Anda memasang dari berkas, tanpa internet.' : 'You are installing from a file, without internet.').waitFor();
          assert.equal(state.checksSource, 'file');
          assert.deepEqual(errors, [], 'no page errors');
          await context.close();
        }
        // Back from the checks of a staged file returns to that staged file, not to pick-a-time.
        {
          const { context, page, errors } = await mk('id');
          state = freshState();
          await open(page, 'id');
          await page.getByRole('button', { name: 'Server tidak punya internet?' }).click();
          await page.locator('input[type=file]').setInputFiles({ name: 'cendoryx-mdm-0.6.0.zip', mimeType: 'application/zip', buffer: Buffer.from('zip') });
          await page.getByText('Berkas asli dan utuh').waitFor();
          await page.getByRole('button', { name: 'Perbarui', exact: true }).click();
          await page.getByText('Periksa sebelum mulai').waitFor();
          await page.locator('section[aria-label]').getByRole('button', { name: 'Kembali' }).click();
          await page.getByText('Berkas asli dan utuh').waitFor();
          assert.equal(await page.getByText('Kapan dipasang?').count(), 0, 'never jumps to pick-a-time');
          assert.equal(state.approveCalls.length, 0);
          assert.deepEqual(errors, [], 'no page errors');
          await context.close();
        }
        // A refused file: 422 bundle_untrusted shows the simple reason, nothing changed.
        const { context, page, errors } = await mk('id');
        state.uploadError = { status: 422, body: { status: 'bundle_untrusted', reason: 'not signed' } };
        await open(page, 'id');
        await page.getByRole('button', { name: 'Server tidak punya internet?' }).click();
        await page.locator('input[type=file]').setInputFiles({ name: 'cendoryx-0.6.0 (1).zip', mimeType: 'application/zip', buffer: Buffer.from('x') });
        await page.getByText('Berkas ini tidak bisa dipakai').waitFor();
        await page.getByText('Berkas ini bukan bertanda tangan Cendoryx, atau isinya sudah diubah.').waitFor();
        await page.getByText('Tidak ada yang diubah.').waitFor();
        await shot(page, `${tag}-off-palsu.png`);
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
        // 409 already_approved while uploading: show the schedule that exists.
        state = freshState();
        const c2 = await mk('id');
        state.uploadError = { status: 409, body: { status: 'already_approved', approval: APPROVAL_SCHEDULED } };
        await open(c2.page, 'id');
        await c2.page.getByRole('button', { name: 'Server tidak punya internet?' }).click();
        await c2.page.locator('input[type=file]').setInputFiles({ name: 'cendoryx-0.6.0.zip', mimeType: 'application/zip', buffer: Buffer.from('x') });
        await c2.page.getByText('Dijadwalkan malam ini, 01.00–04.00 WIB').waitFor();
        await c2.context.close();
        // 507 disk_low on upload: the screen names the disk that is full.
        const c4 = await mk('id');
        state.uploadError = { status: 507, body: { status: 'disk_low', folder: 'data', reason: 'not enough free disk space for this file' } };
        await open(c4.page, 'id');
        await c4.page.getByRole('button', { name: 'Server tidak punya internet?' }).click();
        await c4.page.locator('input[type=file]').setInputFiles({ name: 'cendoryx-mdm-0.6.0.zip', mimeType: 'application/zip', buffer: Buffer.from('x') });
        await c4.page.getByText('Berkas ini tidak bisa dipakai').waitFor();
        await c4.page.getByText('Berkas ini butuh ruang di disk tempat data.').waitFor();
        assert.deepEqual(c4.errors, [], 'no page errors');
        await c4.context.close();
        // Cancel during verification stops the upload and asks the server to drop the file.
        state = freshState();
        const c3 = await mk('id');
        let release;
        const held = new Promise((r) => { release = r; });
        await c3.page.route('**/v1/instance/updates/bundle', async (route) => {
          if (route.request().method() === 'POST') { await held; return route.fulfill({ status: 500, json: { status: 'error' } }).catch(() => {}); }
          return route.fallback();
        });
        await open(c3.page, 'id');
        await c3.page.getByRole('button', { name: 'Server tidak punya internet?' }).click();
        await c3.page.locator('input[type=file]').setInputFiles({ name: 'cendoryx-mdm-0.6.0.zip', mimeType: 'application/zip', buffer: Buffer.from('zip') });
        await c3.page.getByText('Memeriksa apakah berkas ini asli dan utuh…').waitFor();
        await c3.page.getByRole('button', { name: 'Batal', exact: true }).click();
        await c3.page.getByText('Pasang dari satu berkas').waitFor();
        for (let i = 0; i < 40 && !state.bundleCalls.includes('DELETE'); i++) await new Promise((r) => setTimeout(r, 50));
        assert.ok(state.bundleCalls.includes('DELETE'), 'cancel drops the upload on the server');
        release();
        await c3.page.waitForTimeout(400);
        await c3.page.getByText('Pasang dari satu berkas').waitFor();
        assert.equal(await c3.page.getByText('Berkas asli dan utuh').count(), 0, 'aborted upload never turns into a staged file');
        assert.deepEqual(c3.errors, [], 'no page errors');
        await c3.context.close();
      });

      // ── docker: information only, no check/pick/upload/rollback ──
      await phase('docker', async () => {
        const { context, page, errors } = await mk('id');
        state = freshState();
        state.updates = { ...state.updates, updater: { configured: false, reachable: false, busy: false, mode: 'docker' }, offer: OFFER };
        await open(page, 'id');
        await page.getByText('Pembaruan server ini dipasang oleh penyedia layanan Anda').waitFor();
        await page.getByText('Kontak: PT Cendoryx Nusantara, +62 21 555 0101').waitFor();
        const sec = page.locator('section[aria-label]');
        const text = await sec.innerText();
        assert.match(text, /Versi terpasang: 0\.5\.0/);
        assert.match(text, /Versi baru: 0\.6\.0/);
        assert.equal(await sec.getByRole('button', { name: /Perbarui|Periksa|Unggah|Rollback|Setuju/ }).count(), 0, 'docker is information only');
        assert.equal(await sec.locator('input[type=file]').count(), 0, 'no file upload for Docker');
        assert.ok(await noScrollX(page), 'no sideways scroll in docker');
        await shot(page, `${tag}-docker.png`);
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
        // Only a name: no dangling separator; no contact at all: no line.
        for (const [support, want] of [[{ name: 'PT Cendoryx Nusantara', phone: '' }, 'Kontak: PT Cendoryx Nusantara'], [{ name: '', phone: '' }, null]]) {
          const c = await mk('id');
          state = freshState();
          state.updates = { ...state.updates, updater: { configured: false, reachable: false, busy: false, mode: 'docker' }, offer: OFFER, support };
          await open(c.page, 'id');
          await c.page.getByText('Pembaruan server ini dipasang oleh penyedia layanan Anda').waitFor();
          const sec = c.page.locator('section[aria-label]');
          if (want) await sec.getByText(want, { exact: true }).waitFor();
          const t = await sec.innerText();
          assert.equal(/Kontak:[^\n]*,\s*$/m.test(t), false, 'no dangling comma in contact');
          if (!want) assert.equal(/Kontak:/.test(t), false, 'no contact line when the support is empty');
          assert.deepEqual(c.errors, [], 'no page errors');
          await c.context.close();
        }
      });

      // ── banner on Beranda: offer, scheduled, running, result; admin only ──
      await phase('banner', async () => {
        const { context, page, errors } = await mk('id');
        await page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'domcontentloaded' });
        await page.getByTestId('update-banner').waitFor();
        assert.match(await page.getByTestId('update-banner').innerText(), /Versi baru 0\.6\.0 sudah tersedia/);
        await shot(page, `${tag}-b-biasa.png`);
        await page.getByTestId('update-banner-go').click();
        await page.waitForURL(/#\/settings\?tab=server&panel=updates/);
        await page.getByRole('button', { name: 'Perbarui', exact: true }).waitFor();
        // Warn (30 days) and danger (60 days) and unsupported.
        for (const [days, want] of [[30, /sudah tertunda 30 hari/], [60, /sudah tertunda 60 hari/]]) {
          state.updates = { ...baseUpdates({ offer: { ...OFFER, days, level: days >= 60 ? 'danger' : 'warn' } }) };
          await page.goto('about:blank');
          await page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'domcontentloaded' });
          await page.getByTestId('update-banner').getByText(want).waitFor();
          await shot(page, `${tag}-b-${days}.png`);
        }
        state.updates = baseUpdates({ offer: OFFER, supported: false });
        await page.goto('about:blank');
        await page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'domcontentloaded' });
        await page.getByTestId('update-banner').getByText('Versi Anda tidak menerima perbaikan lagi').waitFor();
        await shot(page, `${tag}-b-usang.png`);
        // Running and result replace the offer.
        state.updates = baseUpdates({ run: { id: 'run1', to_version: '0.6.0', step: 'install', step_at: NOW, started_at: NOW } });
        await page.goto('about:blank');
        await page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'domcontentloaded' });
        await page.getByTestId('update-banner').getByText('Pembaruan sedang berjalan').waitFor();
        await page.getByTestId('update-banner-go').click();
        await page.getByText('Memasang versi 0.6.0').waitFor();
        state.updates = baseUpdates({ last_result: result('restored') });
        await page.goto('about:blank');
        await page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'domcontentloaded' });
        await page.getByTestId('update-banner').getByText('Pembaruan terakhir gagal').waitFor();
        await shot(page, `${tag}-b-gagal.png`);
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
        // A timer that fired while the tab was hidden does not stop the banner for good.
        const v = await mk('id');
        state = freshState();
        state.updates = baseUpdates({ approval: { ...APPROVAL_SCHEDULED, status: 'scheduled' } });
        let clock = 0;
        await v.page.addInitScript(() => { window.__hidden = true; Object.defineProperty(document, 'hidden', { get: () => window.__hidden, configurable: true }); });
        await v.page.route('**/v1/instance/updates', async (route) => {
          clock++;
          if (clock === 1) return route.fulfill({ json: state.updates });
          if (clock === 2) { state.updates = baseUpdates({ last_result: result('ok') }); }
          return route.fulfill({ json: state.updates });
        });
        await v.page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'domcontentloaded' });
        await v.page.getByTestId('update-banner').getByText('Pembaruan dijadwalkan malam ini').waitFor();
        await v.page.waitForTimeout(8500);
        await v.page.evaluate(() => { window.__hidden = false; document.dispatchEvent(new Event('visibilitychange')); });
        await v.page.getByTestId('update-banner').getByText('Versi 0.6.0 sudah terpasang').waitFor({ timeout: 5000 });
        assert.deepEqual(v.errors, [], 'no page errors');
        await v.context.close();
      });

      // ── access: only a server admin sees it; keyboard + screen-reader announcements ──
      await phase('access', async () => {
        // Not a server admin: no banner, no update panel, no bell update reminder.
        const { context, page, errors } = await mk('id');
        state.admin = { ...freshState().admin, role: 'helpdesk', instance_admin: false };
        await page.goto(`${url}/?api=${encodeURIComponent(url)}#/overview`, { waitUntil: 'domcontentloaded' });
        await page.getByTestId('todo-card').waitFor();
        await page.waitForTimeout(500);
        assert.equal(await page.getByTestId('update-banner').count(), 0, 'no update banner for non-admin');
        await page.goto(`${url}/?api=${encodeURIComponent(url)}#/settings?tab=server`, { waitUntil: 'domcontentloaded' });
        await page.waitForTimeout(500);
        assert.equal(await page.getByRole('region', { name: 'Pembaruan' }).count(), 0, 'no update panel for non-admin');
        assert.deepEqual(errors, [], 'no page errors');
        await context.close();
        // Keyboard: Tab reaches the first action, Enter opens checks, focus is visible, Esc closes the steps.
        const k = await mk('id');
        await open(k.page, 'id');
        await k.page.keyboard.press('Tab');
        const firstRole = await k.page.evaluate(() => document.activeElement && document.activeElement.textContent);
        assert.ok(firstRole != null);
        await k.page.getByRole('button', { name: 'Perbarui', exact: true }).focus();
        await k.page.keyboard.press('Enter');
        await k.page.getByRole('button', { name: 'Lanjut pilih waktu' }).waitFor();
        await k.page.keyboard.press('Tab');
        const outline = await k.page.evaluate(() => { const s = getComputedStyle(document.activeElement); return s.outlineStyle + ' ' + s.boxShadow; });
        assert.notEqual(outline, 'none none', 'focus is visible');
        // Live region: step text is announced.
        assert.ok(await k.page.locator('[aria-live="polite"]').count() >= 1, 'status announced');
        // Status text present on check rows.
        assert.ok(await k.page.locator('[data-check="disk"]').innerText().then((t) => /Siap/.test(t)));
        assert.deepEqual(k.errors, [], 'no page errors');
        await k.context.close();
        // Reduced motion: stepper widths jump, nothing animates.
        const r = await mk('id');
        await r.page.emulateMedia({ reducedMotion: 'reduce' });
        await r.page.addInitScript(() => { if (location.protocol.startsWith('http')) localStorage.setItem('cendoryx.prefs', JSON.stringify({ theme: 'light', density: 'comfortable', motion: 'reduced' })); });
        await open(r.page, 'id');
        await r.page.getByRole('button', { name: 'Perbarui', exact: true }).click();
        await r.page.getByRole('button', { name: 'Lanjut pilih waktu' }).waitFor();
        const dur = await r.page.evaluate(() => getComputedStyle(document.querySelector('[role="progressbar"], .bg-safety') || document.body).transitionDuration);
        const sec = dur.split(',').map((x) => parseFloat(x));
        assert.ok(sec.every((x) => x < 0.001), 'reduced motion transitions ~0, got ' + dur);
        await r.context.close();
      });
    }
    console.log(`e2e-update-guided ok (${results.join(', ')})`);
  } finally {
    await browser.close();
    server.close();
  }
})().catch((e) => { console.error(e); process.exit(1); });
