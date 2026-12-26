#!/usr/bin/env node
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

const source = fs.readFileSync(path.resolve(__dirname, '../src/lib/licenseExpiry.ts'), 'utf8');
const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText;
const mod = { exports: {} };
new Function('exports', 'module', js)(mod.exports, mod);
const { expirySplit } = mod.exports;

const base = { package_id: 'a', counted: true, expires_at: '2028-12-26T12:00:00Z' };
const extra = { package_id: 'b', counted: true, expires_at: '2027-12-26T12:00:00Z' };
const split = expirySplit([base, extra]);
assert.deepEqual([split.ending, split.later], [[extra], [base]]);
assert.equal(expirySplit([base]), null, 'one package needs no explanation');
assert.equal(expirySplit([base, { ...extra, expires_at: base.expires_at }]), null, 'same end date needs no explanation');
assert.equal(expirySplit([base, { ...extra, counted: false }]), null, 'ended packages do not count');
assert.equal(expirySplit([{ counted: true }]), null, 'perpetual only');
console.log('license-expiry: ok');
