#!/usr/bin/env node
// Unit check for GroupSecurityTab OEMConfig __proto__ key handling.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');

function loadGroupSecurityHelpers() {
  const filePath = path.resolve(__dirname, '..', 'src', 'pages', 'groups', 'GroupSecurityTab.tsx');
  const source = fs.readFileSync(filePath, 'utf8');
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2022,
      jsx: ts.JsxEmit.ReactJSX,
    },
    fileName: filePath,
  });
  const mod = { exports: {} };
  const stubRequire = () => new Proxy(() => null, {
    get: (_t, prop) => {
      if (prop === '__esModule') return true;
      if (prop === 'KNOWN_RULES') return [];
      return () => null;
    },
  });
  new Function('module', 'exports', 'require', outputText)(mod, mod.exports, stubRequire);
  return mod.exports;
}

const { parseOemRestrictions, normalizeOemConfig } = loadGroupSecurityHelpers();

// 1. parseOemRestrictions preserves __proto__ as an own data property without mutating prototype.
const parsed = parseOemRestrictions('{"__proto__":"legacy","b":2,"a":true}');
assert.ok(parsed !== null);
assert.equal(Object.getPrototypeOf(parsed), Object.prototype);
assert.equal(Object.prototype.hasOwnProperty.call(parsed, '__proto__'), true);
assert.equal(parsed['__proto__'], 'legacy');
assert.equal(JSON.stringify(parsed), '{"__proto__":"legacy","b":2,"a":true}');

// 2. normalizeOemConfig preserves __proto__ as an own property and sorts keys deterministically.
const fromApi = JSON.parse('{"package":"com.zebra.oemconfig","restrictions":{"b":2,"__proto__":"legacy","a":true}}');
const fromParsed = { package: 'com.zebra.oemconfig', restrictions: parsed };
const normApi = normalizeOemConfig(fromApi);
const normParsed = normalizeOemConfig(fromParsed);
assert.equal(normApi, normParsed);
assert.equal(normApi, '{"package":"com.zebra.oemconfig","restrictions":{"__proto__":"legacy","a":true,"b":2}}');

// 3. Changing or omitting __proto__ alters the normalized string so dirty detection works accurately.
const changed = parseOemRestrictions('{"__proto__":"updated","b":2,"a":true}');
assert.notEqual(normalizeOemConfig({ package: 'com.zebra.oemconfig', restrictions: changed }), normApi);
const omitted = parseOemRestrictions('{"b":2,"a":true}');
assert.notEqual(normalizeOemConfig({ package: 'com.zebra.oemconfig', restrictions: omitted }), normApi);

console.log('oem-restrictions.test.cjs: all assertions passed');
