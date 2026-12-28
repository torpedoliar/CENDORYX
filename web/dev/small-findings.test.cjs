#!/usr/bin/env node
// Unit check for the small 0.5 emulator findings. Run (from web/): node dev/small-findings.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

const read = (p) => fs.readFileSync(path.resolve(__dirname, '..', p), 'utf8');
function loadTS(relPath) {
  const { outputText } = ts.transpileModule(read(relPath), { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } });
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', outputText)(mod, mod.exports, () => ({ default: { language: 'id' } }));
  return mod.exports;
}
const listIn = (file, name) => [...new RegExp(name + " = \\[([^\\]]*)\\]").exec(read(file))[1].matchAll(/'([a-z_]+)'/g)].map((m) => m[1]);

// Every value a policy select or a device's rule list can show has words in both languages.
const qualities = listIn('src/pages/policies/RuleEditor.tsx', 'const QUALITIES');
const rules = listIn('src/pages/policies/RuleEditor.tsx', 'export const KNOWN_RULES');
assert.ok(qualities.length >= 6 && rules.length >= 14);
for (const lang of ['id', 'en']) {
  const all = Object.values(loadTS(`src/i18n/${lang}.ts`))[0];
  const t = all.translation || all;
  for (const q of qualities) assert.ok(t.pol.live.quality?.[q], `${lang}: pol.live.quality.${q}`);
  for (const r of rules) assert.ok(t.pol.live.rule['r_' + r], `${lang}: pol.live.rule.r_${r}`);
}
const id = Object.values(loadTS('src/i18n/id.ts'))[0];
assert.equal((id.translation || id).mode.dedicated, 'Khusus');

// CSV seconds: one decimal, never 2.361928499999999; an unknown value stays empty.
const { csvSeconds } = loadTS('src/lib/format.ts');
assert.equal(csvSeconds(2.361928499999999), 2.4);
assert.equal(csvSeconds(0), 0);
assert.equal(csvSeconds(null), '');
assert.equal(csvSeconds(undefined), '');

// Two builds sharing a version name are counted by build number.
const { agentsOnBuild } = loadTS('src/lib/releaseState.ts');
const rel = (version_code, version_name = '0.5.0') => ({ package: 'agent', version_name, version_code });
const releases = [rel(29), rel(30)];
const phone = (agent_version_code, platform = 'android') => ({ platform, agent_version: '0.5.0', agent_version_code });
assert.equal(agentsOnBuild(releases[0], releases, [phone(30)]), 0);
assert.equal(agentsOnBuild(releases[1], releases, [phone(30)]), 1);
assert.equal(agentsOnBuild(releases[0], releases, [phone(undefined)]), 0, 'no build number and an ambiguous name: not counted');
assert.equal(agentsOnBuild(rel(29), [rel(29), rel(29)], [phone(undefined)]), 1, 'one build on two channels still counts by name');
assert.equal(agentsOnBuild(releases[1], releases, [phone(30, 'windows')]), 0);

console.log('small-findings.test.cjs: all assertions passed');
