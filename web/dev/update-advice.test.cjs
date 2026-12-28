#!/usr/bin/env node
// Unit check for what the update history asks the admin to do. Run (from web/): node dev/update-advice.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

const source = fs.readFileSync(path.resolve(__dirname, '../src/lib/updateAdvice.ts'), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
});
const mod = { exports: {} };
new Function('module', 'exports', 'require', outputText)(mod, mod.exports, () => ({}));
const { updateAdvice } = mod.exports;

const RECOVER = 'manual_recovery_required';
const CHECK = 'manual_check_required';
const CANCELLED = 'rollback_cancelled';

// status, trigger, then the advice for (migrations_applied, db_restored) = 00, 10, 01, 11.
const table = [
  ['running', 'manual', CHECK, CHECK, CHECK, CHECK],
  ['running', 'rollback', CHECK, CHECK, CHECK, CHECK],
  ['succeeded', 'manual', '', '', '', ''],
  ['succeeded', 'rollback', '', '', '', ''],
  ['rolled_back', 'manual', 'restored', RECOVER, 'restored', 'restored'],
  ['rolled_back', 'rollback', CANCELLED, RECOVER, CANCELLED, CANCELLED],
  ['failed', 'manual', '', RECOVER, CHECK, CHECK],
  ['failed', 'rollback', '', RECOVER, CHECK, CHECK],
  ['something_new', 'manual', CHECK, CHECK, CHECK, CHECK],
];
const later = { status: 'succeeded', trigger: 'manual' };
for (const [status, trigger, ...want] of table) {
  [[false, false], [true, false], [false, true], [true, true]].forEach(([migrations_applied, db_restored], i) => {
    const run = { status, trigger, migrations_applied, db_restored };
    const name = `${status}/${trigger}/migrated=${migrations_applied}/restored=${db_restored}`;
    assert.equal(updateAdvice([run], 0), want[i], name);
    // A later success: nothing to do, and the backup is named as old data.
    const old = status === 'succeeded' ? '' : 'superseded';
    assert.equal(updateAdvice([later, { ...run, backup_path: 'a.dump' }], 1), old, `${name} then success, with backup`);
    assert.equal(updateAdvice([later, run], 1), want[i] ? old : '', `${name} then success, no backup`);
    // A success that came before changes nothing.
    assert.equal(updateAdvice([run, later], 0), want[i], `${name} after success`);
  });
}

// Records that only the message can tell apart.
const advice = (status, error_message, extra = {}) => updateAdvice([{ status, trigger: 'manual', error_message, ...extra }], 0);
assert.equal(advice('rolled_back', 'migration failed: x (also DB restore failed: y)'), RECOVER, 'restore failed, flags missing');
assert.equal(advice('rolled_back', 'msi installation failed with status 1603; rolled back to 0.4.0: timeout'), CHECK, 'windows rolled back');
assert.equal(advice('rolled_back', 'rolled back to 0.4.0: timeout'), CHECK, 'windows rolled back, no status');
assert.equal(advice('failed', 'msi installation failed with status 1603: timeout'), CHECK, 'windows failed');
assert.equal(advice('failed', 'update verification failed: timeout'), CHECK, 'windows unverified');
assert.equal(advice('rolled_back', 'pre-update backup failed, nothing was replaced (see logs\\setup.log): rolled back to 0.4.0'), '', 'nothing replaced');
assert.equal(advice('failed', 'pre-update backup failed: disk full'), '', 'backup failed');
assert.equal(advice('rolled_back', 'msi installation failed with status 1603; rolled back to 0.5.0', { trigger: 'rollback' }), CANCELLED, 'windows rollback button');
assert.equal(updateAdvice([{ status: 'rolled_back', trigger: 'manual', rollback_reason: 'x (also DB restore failed: y)' }], 0), RECOVER, 'rollback_reason counts too');
console.log('update-advice: ok');
