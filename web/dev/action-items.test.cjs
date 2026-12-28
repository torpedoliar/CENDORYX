#!/usr/bin/env node
// Unit check for the "Needs action" rows on the home page. Run (from web/): node dev/action-items.test.cjs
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

const readiness = loadTS('src/lib/licenseReadiness.ts', () => ({}));
const { buildActionItems, actionsPending } = loadTS('src/pages/overview/actionItems.ts', () => readiness);

const license = { state: 'valid', configured: true, devices_used: 1 };
const notices = (...groups) => ({ groups, stale: false });
const calm = { license, notices: notices(), policies: [], groups: [], health: undefined, instanceAdmin: true };
const ids = (s) => buildActionItems({ ...calm, ...s }).map((i) => i.title);

assert.deepEqual(ids({}), [], 'a healthy installation has no rows');
assert.equal(actionsPending(calm), false);
assert.equal(actionsPending({ ...calm, notices: null }), true, 'unanswered sources must not read as all clear');
assert.equal(actionsPending({ ...calm, health: null }), true);

// A failed read is "could not be checked", never silently fine.
const failed = { failed: new Error('x') };
assert.deepEqual(
  ids({ license: failed, notices: failed, policies: failed, health: failed }),
  ['unchecked.license', 'unchecked.alerts', 'unchecked.backup', 'unchecked.policies'],
);
assert.deepEqual(ids({ license: { ...license, state: 'unavailable' } }), ['unchecked.license']);

assert.deepEqual(ids({ license: { ...license, state: 'unlicensed', strict_unlicensed: true } }), ['license.required']);
assert.deepEqual(ids({ license: { ...license, state: 'expired', writes_blocked: true } }), ['license.expired']);
assert.deepEqual(ids({ license: { ...license, over_capacity: true, writes_blocked: true } }), ['license.overBlocked']);
assert.deepEqual(ids({ license: { ...license, reminders: [{ kind: 'expiring', days_left: 9 }, { kind: 'expiring', days_left: 3 }] } }), ['license.expiring']);
assert.deepEqual(ids({ license: { ...license, state: 'none' } }), [], 'licensing not configured is not a problem');

const group = (type, severity = 'warning') => ({ key: type, type, severity, count: 1 });
// Licence notices with no state row of their own must not vanish while the licence reads "valid".
for (const type of ['set_conflict', 'v2_grace_forfeited', 'server_unreachable', 'package_expired', 'package_voided', 'package_expiring'].map((t) => 'license.' + t)) {
  assert.deepEqual(buildActionItems({ ...calm, notices: notices(group(type)) }).map((i) => i.id), [type], type + ' must reach the home page');
}
// ...and are left out only while a state row already says the same thing.
const rowIds = (s) => buildActionItems({ ...calm, ...s }).map((i) => i.id);
const expiring = { ...license, reminders: [{ kind: 'expiring', days_left: 3 }] };
assert.deepEqual(rowIds({ license: expiring, notices: notices(group('license.package_expiring')) }), ['expiring']);
assert.deepEqual(rowIds({ license: { ...license, state: 'expired', writes_blocked: true }, notices: notices(group('license.package_expired'), group('license.set_conflict', 'critical')) }), ['expired', 'license.set_conflict']);
assert.deepEqual(rowIds({ health: { last_backup: { status: 'failed' } }, notices: notices(group('backup.failed', 'critical')) }), ['backup']);
assert.deepEqual(rowIds({ notices: notices(group('backup.failed', 'critical')) }), ['backup.failed'], 'no backup row, so the notice stays');

const rows = buildActionItems({ ...calm, notices: notices(group('device.offline'), group('device.wipe_failed', 'critical')) });
assert.deepEqual(rows.map((r) => [r.id, r.tone]), [['device.wipe_failed', 'danger'], ['device.offline', 'warn']], 'one row per group, urgent first');
assert.deepEqual(ids({ notices: { groups: [], stale: true } }), ['unchecked.alerts'], 'an old answer is never all clear');

assert.deepEqual(ids({ health: { last_backup: { status: 'failed' } } }), ['backup']);
assert.deepEqual(ids({ health: { last_backup: { status: 'success' } } }), []);
assert.deepEqual(ids({ policies: [{ has_draft: true, group_id: 'g', name: 'p' }, { has_draft: false }] }), ['draftOne']);

console.log('action-items.test.cjs: all assertions passed');
