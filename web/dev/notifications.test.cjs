#!/usr/bin/env node
// Unit check for the bell rules: destination per kind and role, counts, day groups.
// Run (from web/): node dev/notifications.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

function loadTS(relPath, customRequire) {
  const source = fs.readFileSync(path.resolve(__dirname, '..', relPath), 'utf8');
  const { outputText } = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } });
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', outputText)(mod, mod.exports, customRequire);
  return mod.exports;
}

const roles = loadTS('src/lib/roles.ts', () => ({}));
const { destinationFor, categoryOf, kindOf, tally, inFilter, groupByDay } = loadTS('src/lib/notifications.ts', () => roles);

const group = (type, extra = {}) => ({
  key: type, type, severity: 'warning', count: 1, latest_at: '2026-12-27T03:00:00.000001Z', unread: true,
  site: { id: 's1', name: 'Gudang Bekasi' }, subject: { device_id: 'd1', name: 'HP-01' }, ...extra,
});
const where = (type, extra, role = 'owner') => destinationFor(group(type, extra), role).link;

// One phone opens that phone; several open /alerts narrowed to the kind and site.
for (const type of ['device.offline', 'device.battery_low', 'device.storage_low', 'device.wipe_failed', 'shift.not_shared_mode']) {
  assert.deepEqual(where(type), { to: '/devices/$deviceId', params: { deviceId: 'd1' } }, type);
  assert.deepEqual(where(type, { count: 40, subject: null }), { to: '/alerts', search: { type, site: 's1' } }, type + ' many');
}
assert.deepEqual(destinationFor(group('device.geofence'), 'viewer').spot, ['location', 'device']);
assert.deepEqual(where('device.offline', { subject: null }), { to: '/alerts', search: { type: 'device.offline', site: 's1' } });

// Role: only people.manage reaches /operators.
for (const role of ['owner', 'admin', 'operator_manager', null]) assert.deepEqual(where('operator.unknown', {}, role), { to: '/operators' }, String(role));
for (const role of ['helpdesk', 'viewer', '']) assert.equal(where('operator.unknown', {}, role).to, '/devices/$deviceId', role);

for (const type of ['license.server_unreachable', 'license.set_conflict', 'license.v2_grace_forfeited', 'license.package_expiring', 'license.package_expired', 'license.package_voided']) {
  assert.deepEqual(where(type), { to: '/settings', search: { tab: 'license' } }, type);
  assert.equal(categoryOf(type), 'license');
}
assert.deepEqual(where('backup.failed'), { to: '/settings', search: { tab: 'server', panel: 'backup' } });
assert.deepEqual(where('update_run'), { to: '/settings', search: { tab: 'server', panel: 'updates' } });
assert.deepEqual(where('remote_task_execution'), { to: '/settings', search: { tab: 'server', panel: undefined } });
assert.deepEqual(where('enrollment_rejection'), { to: '/enrollment' });
assert.equal(kindOf('something.new'), 'unknown');
assert.deepEqual(where('something.new'), { to: '/alerts', search: {} }, 'an unknown kind goes to the alert list');
assert.equal(destinationFor(group('device.offline', { count: 40 }), 'owner').label, 'devices');

// Counts: people and shifts sit under phones; info needs no action.
const all = [
  group('device.offline'), group('operator.unknown'), group('enrollment_rejection', { severity: 'info' }),
  group('license.package_expiring'), group('backup.failed', { severity: 'critical' }), group('something.new'),
];
assert.deepEqual(tally(all), { all: 6, action: 5, device: 3, license: 1, server: 1, ops: 2 });
assert.equal(inFilter(all[1], 'device'), true);

// Days follow the dashboard's WIB clock: 17:00Z is already the next day.
const now = Date.parse('2026-12-27T05:00:00Z');
const days = groupByDay([
  group('a', { latest_at: '2026-12-25T02:00:00Z' }),
  group('b', { latest_at: '2026-12-26T16:59:59Z' }),
  group('c', { latest_at: '2026-12-26T17:00:00Z' }),
  group('d', { latest_at: '2026-12-27T04:00:00Z' }),
], now);
assert.deepEqual(days.map((d) => [d.rel, d.items.map((g) => g.key)]), [
  ['today', ['d', 'c']], ['yesterday', ['b']], ['date', ['a']],
]);

console.log('notifications ok');
