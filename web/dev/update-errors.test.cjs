#!/usr/bin/env node
// Unit check for update failure reasons. Run (from web/): node dev/update-errors.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

const source = fs.readFileSync(path.resolve(__dirname, '../src/lib/errors.ts'), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
});
const mod = { exports: {} };
new Function('module', 'exports', 'require', outputText)(mod, mod.exports, () => ({}));
const { formatUpdateErrorReason } = mod.exports;

const t = (key, args) => (args ? `${key}(${args.cause})` : key);

assert.equal(
  formatUpdateErrorReason('msi installation failed with status 1603 [installer: backups is a file]', t),
  'instance.updates.genericError instance.updates.installerCause(backups is a file)',
);
// Words in the installer's message must not pick the sentence.
assert.equal(
  formatUpdateErrorReason('pre-update backup failed: x [installer: license file timed out]', t),
  'instance.updates.reasonBackup instance.updates.installerCause(license file timed out)',
);
console.log('update-errors: ok');
