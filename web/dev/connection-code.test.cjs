#!/usr/bin/env node
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('typescript');

function loadConnectionCode() {
  const filePath = path.resolve(__dirname, '../src/lib/connectionCode.ts');
  const source = fs.readFileSync(filePath, 'utf8');
  const transpiled = ts.transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2022,
      strict: true,
    },
    fileName: filePath,
  }).outputText;
  const mod = { exports: {} };
  const fn = vm.runInThisContext(
    `(function(exports, require, module) { ${transpiled}\n})`,
    { filename: filePath },
  );
  fn(mod.exports, require, mod);
  return mod.exports;
}

const {
  parseConnectionCode,
  shortAuthorityFingerprint,
  validateLicenseServerUrl,
  MAX_CONNECTION_CODE_LENGTH,
} = loadConnectionCode();

const FP = '53395e45a1c708b29d4f61e07a3c2b88f1e2d3c4b5a697887766554433221100';

function encode(obj) {
  const raw = typeof obj === 'string' ? obj : JSON.stringify(obj);
  return 'CDX1.' + Buffer.from(raw, 'utf8').toString('base64url');
}

// 1. Valid codes
{
  const res = parseConnectionCode(encode({ u: 'https://lisensi.cendoryx.example', k: 'REG-7QK2-M4PD', f: FP }));
  assert.deepEqual(res, {
    ok: true,
    value: { url: 'https://lisensi.cendoryx.example', code: 'REG-7QK2-M4PD', fingerprint: FP },
  });
  assert.equal(shortAuthorityFingerprint(FP), '53395e45…33221100');
}

// Outer whitespace tolerated, uppercase hex normalized, trailing slash stripped, port preserved, unknown fields ignored.
{
  const res = parseConnectionCode(
    '  ' + encode({
      u: 'https://lisensi.cendoryx.example:8443/',
      k: 'CDX-REG-99AA-11BB',
      f: FP.toUpperCase(),
      extra: { ignored: true },
      v: 99,
    }) + '\n',
  );
  assert.deepEqual(res, {
    ok: true,
    value: { url: 'https://lisensi.cendoryx.example:8443', code: 'CDX-REG-99AA-11BB', fingerprint: FP },
  });
}

// Loopback HTTP allowed (matches server/internal/licenseserver/client.go ServerURL).
{
  assert.equal(validateLicenseServerUrl('http://localhost:18777'), 'http://localhost:18777');
  assert.equal(validateLicenseServerUrl('http://127.0.0.1:9000/'), 'http://127.0.0.1:9000');
  const res = parseConnectionCode(encode({ u: 'http://127.0.0.1:18777', k: 'REG-LOCAL-1', f: FP }));
  assert.equal(res.ok, true);
  assert.equal(res.value.url, 'http://127.0.0.1:18777');
}

// 2. Empty / too long
assert.deepEqual(parseConnectionCode(''), { ok: false, error: 'empty' });
assert.deepEqual(parseConnectionCode('   \t\n  '), { ok: false, error: 'empty' });
assert.deepEqual(parseConnectionCode('CDX1.' + 'a'.repeat(MAX_CONNECTION_CODE_LENGTH)), { ok: false, error: 'too_long' });

// 3. Wrong prefix
for (const bad of ['CDX2.abc', 'cdx1.abc', 'abc', 'REG-7QK2-M4PD', 'CDX1:abc']) {
  assert.deepEqual(parseConnectionCode(bad), { ok: false, error: 'bad_prefix' }, `prefix: ${bad}`);
}

// 4. Truncated / bad base64url / padding / internal whitespace
{
  const valid = encode({ u: 'https://lisensi.cendoryx.example', k: 'REG-SECRET-9999', f: FP });
  const truncated = valid.slice(0, -10);
  const res = parseConnectionCode(truncated);
  assert.equal(res.ok, false);
  assert.ok(['bad_encoding', 'bad_json'].includes(res.error));
  assert.ok(!JSON.stringify(res).includes('REG-SECRET-9999'), 'error must never echo secret');
  assert.ok(!JSON.stringify(res).includes(truncated), 'error must never echo raw input');

  // Padding forbidden
  const padded = 'CDX1.' + Buffer.from(JSON.stringify({ u: 'https://a.example', k: 'X', f: FP })).toString('base64');
  if (padded.includes('=') || padded.includes('+') || padded.includes('/')) {
    assert.deepEqual(parseConnectionCode(padded), { ok: false, error: 'bad_encoding' });
  }
  assert.deepEqual(parseConnectionCode(valid.slice(0, 12) + ' ' + valid.slice(12)), { ok: false, error: 'bad_encoding' });
  assert.deepEqual(parseConnectionCode('CDX1.not+base64/url='), { ok: false, error: 'bad_encoding' });
}

// 5. Bad JSON & missing/non-string fields
assert.deepEqual(parseConnectionCode(encode('not json')), { ok: false, error: 'bad_json' });
assert.deepEqual(parseConnectionCode(encode([])), { ok: false, error: 'bad_json' });
assert.deepEqual(parseConnectionCode(encode(null)), { ok: false, error: 'bad_json' });
assert.deepEqual(parseConnectionCode(encode({ u: 'https://a.example', k: 'REG-1' })), { ok: false, error: 'missing_fields' });
assert.deepEqual(parseConnectionCode(encode({ u: 123, k: 'REG-1', f: FP })), { ok: false, error: 'missing_fields' });
assert.deepEqual(parseConnectionCode(encode({ u: 'https://a.example', k: null, f: FP })), { ok: false, error: 'missing_fields' });
assert.deepEqual(parseConnectionCode(encode({ u: 'https://a.example', k: 'REG-1', f: {} })), { ok: false, error: 'missing_fields' });

// 6. Invalid URLs (http non-loopback, credentials, query, hash, path)
for (const badUrl of [
  'http://lisensi.cendoryx.example',
  'https://admin:secret@lisensi.cendoryx.example',
  'https://admin@lisensi.cendoryx.example',
  'https://lisensi.cendoryx.example/api',
  'https://lisensi.cendoryx.example?x=1',
  'https://lisensi.cendoryx.example?',
  'https://lisensi.cendoryx.example#frag',
  'ftp://lisensi.cendoryx.example',
  'not-a-url',
  '',
]) {
  const res = parseConnectionCode(encode({ u: badUrl, k: 'REG-1', f: FP }));
  assert.deepEqual(res, { ok: false, error: 'bad_url' }, `url: ${badUrl}`);
  assert.ok(!JSON.stringify(res).includes('secret'), 'error must never echo URL credentials');
}

// 7. Invalid fingerprints
for (const badFp of [
  FP.slice(0, 63),
  FP + '0',
  'g' + FP.slice(1),
  FP.slice(0, 8) + ' ' + FP.slice(8),
  ' ' + FP,
  FP + ' ',
  '',
]) {
  assert.deepEqual(parseConnectionCode(encode({ u: 'https://a.example', k: 'REG-1', f: badFp })), { ok: false, error: 'bad_fingerprint' }, `fp: ${badFp}`);
}

// 8. HTML / script injection in any field
for (const [label, payload] of [
  ['html in u', { u: 'https://a.example/<script>alert(1)</script>', k: 'REG-1', f: FP }],
  ['html in k', { u: 'https://a.example', k: '<b>REG-1</b>', f: FP }],
  ['quote in k', { u: 'https://a.example', k: 'REG-"1"', f: FP }],
  ['space in k', { u: 'https://a.example', k: 'REG 1', f: FP }],
  ['html in f', { u: 'https://a.example', k: 'REG-1', f: '<script>' + FP.slice(8) }],
]) {
  const res = parseConnectionCode(encode(payload));
  assert.equal(res.ok, false, label);
  assert.ok(!JSON.stringify(res).includes('<'), `error must not leak HTML for ${label}`);
}

console.log('connection-code.test.cjs: all assertions passed');
