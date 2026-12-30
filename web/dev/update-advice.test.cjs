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
const { updateAdvice, updateKind } = mod.exports;

// The same table pins the server (server/internal/central/update_advice_test.go).
const cases = require('./update-advice-cases.json');
const later = { status: 'succeeded', trigger: 'manual' };
for (const { name, advice: want, kind, ...run } of cases) {
  assert.equal(updateKind(run), kind, `${name} kind`);
  assert.equal(updateAdvice([run], 0), want, name);
  // A later success: nothing to do, and the backup is named as old data.
  const old = run.status === 'succeeded' ? '' : 'superseded';
  assert.equal(updateAdvice([later, { ...run, backup_path: 'a.dump' }], 1), old, `${name} then success, with backup`);
  assert.equal(updateAdvice([later, run], 1), want ? old : '', `${name} then success, no backup`);
  // A success that came before changes nothing.
  assert.equal(updateAdvice([run, later], 0), want, `${name} after success`);
}
console.log(`update-advice: ok (${cases.length} cases)`);
