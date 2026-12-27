#!/usr/bin/env node
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

const source = fs.readFileSync(path.resolve(__dirname, '../src/lib/backupOutcome.ts'), 'utf8');
const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText;
const mod = { exports: {} };
new Function('exports', 'module', js)(mod.exports, mod);
const { backupOutcome } = mod.exports;

const run = (id, trigger, status) => ({ id, trigger, status, file_name: `${id}.zip` });
const outcome = (runs, running = false) => backupOutcome({ running, runs }, new Set(['old'])).state;
const old = run('old', 'manual', 'succeeded');

assert.equal(outcome([old], true), 'waiting');
assert.equal(outcome([run('s', 'scheduled', 'succeeded'), old]), 'unknown', 'another backup ran instead: not a failure');
assert.equal(outcome([old]), 'unknown', 'an older manual run is not ours');
assert.equal(outcome([run('new', 'manual', 'failed'), old]), 'failed');
assert.equal(outcome([run('new', 'manual', 'running'), old]), 'failed', 'nothing runs, yet the run never finished');
assert.deepEqual(backupOutcome({ running: false, runs: [run('new', 'manual', 'succeeded'), old] }, new Set(['old'])),
  { state: 'succeeded', file: 'new.zip' });
console.log('backup-outcome: ok');
