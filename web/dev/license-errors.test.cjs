#!/usr/bin/env node
// Unit check for Indonesian license error reason mappings. Run (from web/): node dev/license-errors.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

function loadTS(relPath, customRequire) {
  const filePath = path.resolve(__dirname, '..', relPath);
  const source = fs.readFileSync(filePath, 'utf8');
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
    fileName: filePath,
  });
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', outputText)(mod, mod.exports, customRequire || (() => ({})));
  return mod.exports;
}

class FakeApiError extends Error {
  constructor(status, code, reason) {
    super(reason || code || String(status));
    this.status = status;
    this.code = code;
    this.reason = reason;
  }
}

const { formatUserError } = loadTS('src/lib/errors.ts', (id) => {
  if (id === './api') return { ApiError: FakeApiError };
  return {};
});
const idMessages = loadTS('src/i18n/id.ts').id;

function lookup(obj, dotPath) {
  return dotPath.split('.').reduce((acc, part) => (acc && typeof acc === 'object' ? acc[part] : undefined), obj);
}

const t = (key, vars = {}) => {
  const raw = lookup(idMessages, key);
  if (typeof raw !== 'string') return key;
  return raw.replace(/\{\{(\w+)\}\}/g, (_, k) => String(vars[k] ?? ''));
};

const cases = [
  ['license key_id is not trusted by this binary', 'Kunci penandatangan'],
  ['license signature does not verify', 'Tanda tangan digital lisensi'],
  ['license instance_id does not match this installation', 'ID instalasi MDM lain'],
  ['license instance_key_fingerprint does not match this installation', 'Sidik jari kunci publik'],
  ['a newly issued license is required after revocation', 'sebelum pencabutan terakhir'],
  ['older license cannot replace the installed license', 'lebih lama tidak dapat menggantikan'],
  ['a newly issued offline license is required to disconnect', 'lisensi offline yang baru diterbitkan'],
  ['license server did not return a license', 'belum menerbitkan lisensi'],
];

for (const [reason, expectedSub] of cases) {
  const err = new FakeApiError(422, 'license_error', reason);
  const msg = formatUserError(err, t);
  assert.ok(msg.includes(expectedSub), `expected ${JSON.stringify(expectedSub)} in ${JSON.stringify(msg)} for reason ${JSON.stringify(reason)}`);
  // The code belongs on the "Detail" line only, never in what the admin reads first.
  const [plain, detail] = msg.split('\nDetail: ');
  assert.ok(!plain.includes('license_error'), `raw error code leaked: ${msg}`);
  assert.ok(detail.includes('HTTP 422'), `missing technical detail: ${msg}`);
  assert.ok(!msg.includes(reason), `raw server reason leaked: ${msg}`);
}

console.log('ok: license error Indonesian mappings');
