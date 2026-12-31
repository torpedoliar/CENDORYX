#!/usr/bin/env node
// Unit checks for the guided update screen (Guard review of K9): restored only names the data as
// restored when data_unchanged is true, Back from a file check returns to the staged upload,
// Beranda polls only while an update is scheduled or running, bad window dates do not throw,
// and a backup wait stops when its page closes.
// Run (from web/): node dev/update-views.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

function loadTS(relPath, customRequire) {
  const source = fs.readFileSync(path.resolve(__dirname, '..', relPath), 'utf8');
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.ReactJSX },
  });
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', outputText)(mod, mod.exports, customRequire);
  return mod.exports;
}

const stubs = (extra) => (name) => (extra && extra[name]) || {};

// ── 1. restored: "Data sudah dipulihkan" only when facts.data_unchanged === true ──
const shared = loadTS('src/pages/settings/update/shared.tsx', stubs());
assert.equal(typeof shared.restoredDataProven, 'function', 'restoredDataProven must exist');
assert.equal(shared.restoredDataProven({ data_unchanged: true }), true, 'data_unchanged true proves the data');
assert.equal(shared.restoredDataProven({ data_unchanged: false, db_restored: true }), false, 'db_restored alone does not prove it');
assert.equal(shared.restoredDataProven({ db_restored: true }), false, 'a missing flag proves nothing');
assert.equal(shared.restoredDataProven(undefined), false);

// ── Guard: a broken window date must not throw, it renders a dash ──
assert.doesNotThrow(() => shared.windowEnd('bukan-tanggal'));
assert.equal(shared.hhmm(shared.windowEnd('bukan-tanggal'), 'Asia/Jakarta', 'id'), '—');
assert.equal(shared.windowEnd('2026-12-30T20:30:00Z'), '2026-12-30T21:00:00.000Z', 'deadline + 30 minutes');
assert.equal(shared.windowFrom('rusak', 'juga-rusak', 'Asia/Jakarta', 'id').to, '—');

// ── K1 038eeae: the disk names the API sends; an unknown code keeps the general sentence ──
for (const p of ['data', 'program', 'temp', 'database']) assert.equal(shared.diskPlace(p), p, p);
assert.equal(shared.diskPlace('kulkas'), null);
assert.equal(shared.diskPlace(undefined), null);
assert.equal(typeof shared.diskPlaceWord, 'function');

// ── The ok line starts the second sentence with a capital ("diperiksa sehat. Hari ini pukul ...") ──
assert.equal(shared.capFirst('hari ini pukul 16.00'), 'Hari ini pukul 16.00');
assert.equal(shared.capFirst(''), '');
assert.equal(shared.capFirst('today at 16:00'), 'Today at 16:00');
const badHours = shared.windowHours({ window: { start_at: 'x', deadline_at: 'y', timezone: 'Asia/Jakarta' } }, 'id');
assert.equal(badHours.from, '—');
assert.equal(badHours.to, '—');

// ── KONTRAK 1.9: the provider contact line; empty means the screens keep "penyedia layanan Anda" ──
const tr = (k, a) => k + '|' + JSON.stringify(a || {});
assert.equal(typeof shared.contactText, 'function', 'contactText must exist');
assert.equal(shared.contactText({ name: 'PT Cendoryx Nusantara', phone: '+62 21 555 0101' }, tr), 'instance.updates.g.common.contact|{"name":"PT Cendoryx Nusantara","phone":"+62 21 555 0101"}');
assert.equal(shared.contactText({ name: 'PT Cendoryx Nusantara', phone: '' }, tr), 'instance.updates.g.common.contactOne|{"v":"PT Cendoryx Nusantara"}', 'name only: no dangling comma');
assert.equal(shared.contactText({ name: '', phone: '+62 21 555 0101' }, tr), 'instance.updates.g.common.contactOne|{"v":"+62 21 555 0101"}', 'phone only');
assert.equal(shared.contactText({ name: '  ', phone: '  ' }, tr), '', 'whitespace is empty');
assert.equal(shared.contactText({ name: '', phone: '' }, tr), '');
assert.equal(shared.contactText(null, tr), '');
assert.equal(shared.contactText(undefined, tr), '');

// ── 2. Back from a file check that came from the staged upload returns to that upload ──
const guide = loadTS('src/pages/settings/update/useUpdateGuide.ts', stubs({ react: {} }));
assert.equal(typeof guide.backFromCheckTarget, 'function', 'backFromCheckTarget must exist');
const file = { name: 'cendoryx-mdm-0.6.0.zip' };
const staged = { version: '0.6.0', sha256: 'a'.repeat(64) };
const back = guide.backFromCheckTarget({ k: 'check', source: 'file', version: '0.6.0', bundle_sha256: staged.sha256, staged, file, from: 'staged' });
assert.ok(back && back.k === 'staged', 'back goes to the staged upload view, not to pick-a-time');
assert.equal(back.file, file);
assert.equal(back.bundle, staged);
assert.equal(guide.backFromCheckTarget({ k: 'check', source: 'server', version: '0.6.0', release_id: 'rel-060', from: 'new' }), null, 'server check goes back to the offer');
assert.equal(guide.backFromCheckTarget({ k: 'check', source: 'file', version: '0.6.0', bundle_sha256: staged.sha256, from: 'staged' }), null, 'no staged file: offer');

// ── not_started: "Periksa lagi" checks again (online offer) or picks the file again; it never approves ──
assert.equal(typeof guide.recheckFromNotStarted, 'function', 'recheckFromNotStarted must exist');
const nsRes = { run_id: 'run-ns', kind: 'not_started', from_version: '0.5.0', to_version: '0.6.0' };
const offer061 = { release_id: 'rel-061', version: '0.6.1', security: false, notes: null, size_bytes: 1, days: 0, level: 'info', eligible: true };
assert.deepEqual(guide.recheckFromNotStarted({ offer: offer061, history: [{ id: 'run-ns', trigger: 'manual' }] }, nsRes), { k: 'check', version: '0.6.1', release_id: 'rel-061' }, 'online offer: check the offered version again');
assert.deepEqual(guide.recheckFromNotStarted({ offer: offer061, history: [{ id: 'run-ns', trigger: 'scheduled' }] }, nsRes), { k: 'check', version: '0.6.1', release_id: 'rel-061' });
assert.deepEqual(guide.recheckFromNotStarted({ offer: offer061, history: [] }, nsRes), { k: 'check', version: '0.6.1', release_id: 'rel-061' }, 'no history row: the offer is still checked online');
assert.deepEqual(guide.recheckFromNotStarted({ offer: offer061, history: [{ id: 'run-ns', trigger: 'upload' }] }, nsRes), { k: 'upload' }, 'a failed file needs the file chosen again (the server hides its hash)');
assert.deepEqual(guide.recheckFromNotStarted({ offer: null, history: [{ id: 'run-ns', trigger: 'manual' }] }, nsRes), { k: 'upload' }, 'no offer: choose the file again');
assert.equal(guide.recheckFromNotStarted(null, nsRes), null);
assert.equal(guide.recheckFromNotStarted({ offer: offer061, history: [] }, null), null);

// ── 3. Beranda polls only while scheduled or running ──
const notifications = loadTS('src/lib/notifications.ts', (name) => (name === './roles' ? loadTS('src/lib/roles.ts', () => ({})) : {}));
assert.equal(typeof notifications.updateBannerPolls, 'function', 'updateBannerPolls must exist');
assert.equal(notifications.updateBannerPolls({ kind: 'offer', level: 'info', security: false, days: 0, version: '0.6.0', supported: true }), false, 'an offer does not move');
assert.equal(notifications.updateBannerPolls({ kind: 'scheduled', version: '0.6.0', start_at: 'x', deadline_at: 'y', timezone: 'Asia/Jakarta' }), true, 'a schedule moves');
assert.equal(notifications.updateBannerPolls({ kind: 'running', version: '0.6.0' }), true, 'a run moves');
assert.equal(notifications.updateBannerPolls({ kind: 'result', result: { run_id: 'r', kind: 'ok', from_version: '0.5.0', to_version: '0.6.0' } }), false, 'a result is still');
assert.equal(notifications.updateBannerPolls(null), false);

// ── A finished, safe result must not lock the next update: the offer and "Server has no internet?" stay reachable ──
const rres = (kind) => ({ run_id: 'r-' + kind, kind, from_version: '0.5.0', to_version: '0.6.0' });
const roffer = { release_id: 'rel-061', version: '0.6.1', security: false, notes: null, size_bytes: 1, days: 0, level: 'info', eligible: true };
assert.equal(typeof notifications.resultCanContinue, 'function', 'resultCanContinue must exist');
for (const kind of ['ok', 'not_started', 'restored', 'check']) {
  assert.equal(notifications.resultCanContinue({ last_result: rres(kind) }), true, kind + ' keeps the next step reachable');
  assert.equal(notifications.resultCanContinue({ last_result: rres(kind), offer: roffer }), true, kind + ' with an offer waiting');
}
assert.equal(notifications.resultCanContinue({ last_result: rres('help'), offer: roffer }), false, 'help keeps the warning: wait for the provider');
assert.equal(notifications.resultCanContinue({ last_result: rres('mystery') }), false, 'an unknown kind is never continued');
assert.equal(notifications.resultCanContinue({ last_result: null, offer: roffer }), false);
assert.equal(notifications.resultCanContinue(null), false);
assert.equal(notifications.resultCanContinue(undefined), false);
for (const status of ['scheduled', 'starting']) {
  assert.equal(notifications.resultCanContinue({ last_result: rres('restored'), approval: { status }, offer: roffer }), false, status + ' keeps the result away');
}
assert.equal(notifications.resultCanContinue({ last_result: rres('restored'), run: { id: 'r1' }, offer: roffer }), false, 'a running update keeps the result away');
assert.equal(notifications.resultCanContinue({ last_result: rres('restored'), approval: { status: 'started' }, offer: roffer }), true, 'a finished run keeps its started record; it is not active work');
assert.equal(notifications.resultCanContinue({ last_result: rres('check'), approval: { status: 'cancelled' }, offer: roffer }), true, 'a cancelled schedule is not active');
// The Beranda banner keeps the result warning as before (the road lives on the result screen, not by hiding it).
assert.equal(notifications.updateBanner({ current_version: '0.6.0', updater: {}, releases: [], history: [], last_result: rres('restored'), offer: roffer }).kind, 'result');
assert.equal(notifications.updateBanner({ current_version: '0.6.0', updater: {}, releases: [], history: [], last_result: rres('help'), offer: roffer }).kind, 'result');

// ── Guard: a backup wait stops when its page closes ──
const backupApi = {
  fetchInstanceBackups: async (_base, opts = {}) => {
    if (opts.signal && opts.signal.aborted) throw new DOMException('aborted', 'AbortError');
    return { runs: [] };
  },
  runInstanceBackup: async () => ({}),
};
const sharedForBackup = loadTS('src/pages/settings/update/shared.tsx', stubs({ '../../../lib/api': backupApi }));
(async () => {
  const ac = new AbortController();
  const p = sharedForBackup.runBackupAndWait('http://localhost', ac.signal);
  setTimeout(() => ac.abort(), 20);
  const winner = await Promise.race([
    p.then(() => 'done', () => 'rejected'),
    new Promise((r) => setTimeout(() => r('timeout'), 600)),
  ]);
  assert.notEqual(winner, 'timeout', 'runBackupAndWait stops polling once its page is closed');
  console.log('update-views ok');
  process.exit(0);
})().catch((e) => { console.error(e); process.exit(1); });
