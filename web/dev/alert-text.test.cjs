#!/usr/bin/env node
// Unit check: every alert type the server raises reads as a title plus an explanation, and the
// kiosk crash reason does not claim the phone unlocks. Run (from web/): node dev/alert-text.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

function loadTS(relPath, customRequire) {
  const filePath = path.resolve(__dirname, '..', relPath);
  const { outputText } = ts.transpileModule(fs.readFileSync(filePath, 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
    fileName: filePath,
  });
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', outputText)(mod, mod.exports, customRequire || (() => ({})));
  return mod.exports;
}

const { formatAlertType, formatAlertSummary, formatRuleApplyReason, formatCommandFailureReason } = loadTS('src/lib/errors.ts', () => ({}));

// server/internal: store/device_alerts.go, store/events.go, store/backup_health.go,
// licenseserver/reminders.go and lifecycle.go. Summaries below are the server's own wording.
const SENT = {
  'device.offline': 'TC52 offline since 2026-12-26T01:00:00Z (25m without a heartbeat, threshold 20m)',
  'device.battery_low': 'TC52 battery at 10% and not charging',
  'device.storage_low': 'TC52 storage low: 120 MiB free',
  'device.geofence': 'TC52 left the site geofence (340 m from centre)',
  'operator.unknown': 'Shift login refused: unknown or inactive operator E-9',
  'shift.not_shared_mode': 'Shift login refused: device is not in shared-login mode',
  'backup.failed': 'scheduled backup failed: permission denied',
  'license.server_unreachable': 'License expires within 30 days or has expired, and the license server is unreachable.',
  'license.package_voided': 'Paket lisensi 1a2b3c4d (addon, 25 seat, edisi ) dicabut pada set #7. Kuota atau fitur efektif dapat berkurang seketika; hubungi operator License Server untuk penyesuaian paket.',
  'license.package_expiring': 'Paket lisensi 1a2b3c4d (base, 50 seat, edisi professional) akan berakhir dalam <=14 hari (sisa 12 hari, berakhir 2027-01-07 10:00 UTC). Perpanjang sebelum tanggal berakhir agar kapasitas/edisi tidak berkurang seketika.',
  'license.package_expired': 'Paket lisensi 1a2b3c4d (base, 50 seat, edisi professional) berakhir pada 2026-12-01 10:00 UTC. Tidak ada masa tenggang pada format v3; perpanjang paket melalui License Server agar kuota/fitur kembali aktif.',
  'license.v2_grace_forfeited': 'Lisensi v2 (1a2b3c4d, 50 seat, edisi professional) berakhir 2026-12-01 UTC dan masa tenggang 14 hari (hingga 2026-12-15 UTC) hangus setelah konversi ke format v3. Status menjadi kedaluwarsa dan dashboard masuk mode baca-saja sampai paket base diperpanjang.',
  // server/internal/store/wipe_failed.go and agent.go
  'device.wipe_failed': 'TC52 did not reset: its data is still on it. Send the wipe again.',
  'license.set_conflict': 'Set lisensi #7 ditolak karena sha256 berbeda dari set #7 yang sudah terpasang.',
};

for (const lang of ['id', 'en']) {
  const messages = loadTS(`src/i18n/${lang}.ts`)[lang];
  // i18next keeps dotted keys such as "device.offline" flat under alerts.type.
  const t = (key, vars = {}) => {
    const [head, ...rest] = key.startsWith('alerts.type.') ? ['alerts', 'type', key.slice('alerts.type.'.length)] : key.split('.');
    const raw = rest.reduce((acc, part) => acc?.[part], messages[head]);
    return typeof raw === 'string' ? raw.replace(/\{\{(\w+)\}\}/g, (_, v) => vars[v] ?? `{{${v}}}`) : key;
  };
  for (const [type, summary] of Object.entries(SENT)) {
    const title = formatAlertType(type, t);
    const body = formatAlertSummary({ type, summary }, t);
    assert.notEqual(title, t('alerts.type.unknown'), `${lang} ${type}: no title`);
    assert.ok(body && body !== title && body !== t('alerts.summaries.unknown') && !/\{\{|^alerts\./.test(body), `${lang} ${type}: no explanation: ${body}`);
  }
  // What helpdesk and viewer receive: the same sentence without the employee number.
  assert.equal(formatAlertSummary({ type: 'operator.unknown', summary: 'Shift login refused: unknown or inactive operator' }, t), messages.alerts.summaries.operatorUnknownHidden);
  assert.match(formatAlertSummary({ type: 'license.package_voided', summary: SENT['license.package_voided'] }, t), /25/);
  const expiring = formatAlertSummary({ type: 'license.package_expiring', summary: SENT['license.package_expiring'] }, t);
  for (const part of ['50', '12', '2027-01-07']) assert.ok(expiring.includes(part), `${lang}: ${expiring}`);
  assert.match(formatAlertSummary({ type: 'license.package_expired', summary: SENT['license.package_expired'] }, t), /50.*2026-12-01/s);

  // A type this dashboard does not know shows the server's own message.
  assert.equal(formatAlertSummary({ type: 'future.check', summary: 'Server says this.' }, t), 'Server says this.');
  assert.equal(formatAlertSummary({ type: 'future.check', summary: '' }, t), t('alerts.summaries.unknown'));

  // A wipe the phone only reported as failed is not confirmed: neither failed nor erased.
  const unsure = formatAlertSummary({ type: 'device.wipe_failed', summary: 'TC52 reported that the factory reset failed. Not confirmed: check the handset, then send the wipe again or release it.' }, t);
  const survived = formatAlertSummary({ type: 'device.wipe_failed', summary: SENT['device.wipe_failed'] }, t);
  assert.match(unsure, lang === 'id' ? /TC52.*belum pasti.*lepas/is : /TC52.*not (yet )?certain.*release/is, unsure);
  assert.match(survived, lang === 'id' ? /TC52.*data.*masih.*lepas/is : /TC52.*data.*still.*release/is, survived);
  const reasonUnsure = formatCommandFailureReason('not confirmed: security exception', t);
  assert.match(reasonUnsure, lang === 'id' ? /belum pasti/i : /not certain/i, reasonUnsure);
  const reasonSurvived = formatCommandFailureReason('the handset contacted the server again: the factory reset did not happen', t);
  assert.match(reasonSurvived, lang === 'id' ? /masih ada/i : /still on/i, reasonSurvived);

  const crash = formatRuleApplyReason('kiosk_app_crashing', t);
  assert.match(crash, lang === 'id' ? /tetap terkunci.*tiap 60 detik/ : /stays locked.*every 60 seconds/, `${lang}: ${crash}`);
  console.log(`ok: ${lang} alert titles, explanations and kiosk crash reason`);
}
