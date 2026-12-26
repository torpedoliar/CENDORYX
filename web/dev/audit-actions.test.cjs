#!/usr/bin/env node
// Every action the server writes to the audit trail reads as a sentence in id and en (3-19).
// Run (from web/): node dev/audit-actions.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

const server = path.resolve(__dirname, '../../server');
// The License Server has its own trail; lifecycle.go only writes the MDM one.
const files = (dir) => fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => e.isDirectory()
  ? (e.name === 'licenseserver' || e.name === 'central' && dir.endsWith('cmd') ? [] : files(path.join(dir, e.name)))
  : e.name.endsWith('.go') && !e.name.endsWith('_test.go') ? [path.join(dir, e.name)] : []);
const sources = [...files(path.join(server, 'internal')), ...files(path.join(server, 'cmd')), path.join(server, 'internal/licenseserver/lifecycle.go')];

// Actions the server assembles at run time.
const actions = new Set(['central.task.approved', 'central.task.rejected', 'central.task.executed', 'central.task.execution_failed',
  'instance.update.succeeded', 'instance.update.failed', 'instance.update.rolled_back']);
for (const file of sources) {
  for (const line of fs.readFileSync(file, 'utf8').split('\n')) {
    if (!/recordAudit\(|RecordAdminAudit\(|resetAdminCredential\(|audit\.Action = |\baction :?= "|INSERT INTO audit_event|, 'tenant\.create'/.test(line)) continue;
    for (const m of line.matchAll(/["']([a-z]+(?:\.[a-z0-9_]+)+)["']/g)) if (!m[1].startsWith('app.tenant')) actions.add(m[1]);
  }
}
assert.ok(actions.size > 45, `only ${actions.size} actions found; has the server changed how it records them?`);

for (const lang of ['id', 'en']) {
  const file = path.resolve(__dirname, `../src/i18n/${lang}.ts`);
  const mod = { exports: {} };
  new Function('module', 'exports', ts.transpileModule(fs.readFileSync(file, 'utf8'), { compilerOptions: { module: ts.ModuleKind.CommonJS } }).outputText)(mod, mod.exports);
  const sentences = mod.exports[lang].audit.sentence ?? {};
  // The refused enrollment has its own line with the reason.
  const missing = [...actions].filter((a) => a !== 'enrollment.refused' && !sentences[a.replace(/\./g, '_')]);
  assert.deepEqual(missing, [], `${lang}: actions without a sentence`);
  console.log(`ok: ${lang} has a sentence for all ${actions.size} audit actions`);
}
