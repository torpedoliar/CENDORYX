#!/usr/bin/env node
// Unit check: a lapsed-license refusal is never shown as an edition problem.
// Run (from web/): node dev/license-reason.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

const source = fs.readFileSync(path.resolve(__dirname, '../src/lib/errors.ts'), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
});
class ApiError extends Error {
  constructor(status, reason) { super(reason); this.status = status; this.reason = reason; this.code = 'forbidden'; }
}
const mod = { exports: {} };
new Function('module', 'exports', 'require', outputText)(mod, mod.exports, () => ({ ApiError }));
const { formatUserError } = mod.exports;

const t = (key) => key;
for (const [reason, key] of [
  ['Lisensi sudah berakhir. Perpanjang untuk memakai fitur ini.', 'licenseEndedFeature'],
  ['Lisensi sudah dibatalkan. Hubungi pemasok Cendoryx untuk memakai fitur ini.', 'licenseCancelledFeature'],
  ['Lisensi tidak sah. Pasang ulang lisensi untuk memakai fitur ini.', 'licenseNotValidFeature'],
  ['Belum ada lisensi aktif. Pasang lisensi untuk memakai fitur ini.', 'licenseMissingFeature'],
  ['the essential edition does not include this feature', 'editionLocked'],
]) {
  const shown = formatUserError(new ApiError(403, reason), t);
  assert.equal(shown.split('\n')[0], 'errors.reasons.' + key, shown);
  assert.ok(!shown.includes('askAdmin'), shown);
}
console.log('license-reason: ok');
