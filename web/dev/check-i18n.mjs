#!/usr/bin/env node
// i18n parity check: en.ts and id.ts must expose exactly the same key paths.
// The TypeScript Shape<typeof en> type already forbids missing keys in id.ts, but it
// does not catch an extra key there, and CI should fail loudly with the offending paths
// rather than with a type error buried in a build log.
//
// Usage (from web/):  node dev/check-i18n.mjs [locale-dir]   (default: src/i18n)
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'

const here = dirname(fileURLToPath(import.meta.url))
const customDir = process.argv[2]
const i18nDir = customDir ?? join(here, '..', 'src', 'i18n')
const srcDir = join(here, '..', 'src')

// Transpile one locale module to CommonJS and evaluate it in isolation. The locale files
// only contain an object literal and a type-only import, so no module resolution is needed.
function loadLocale(file, exportName) {
  const source = readFileSync(join(i18nDir, file), 'utf8')
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
    fileName: file,
  })
  const module = { exports: {} }
  const require = (name) => {
    throw new Error(file + ' imports ' + name + ' at runtime; locale files must be plain data')
  }
  new Function('module', 'exports', 'require', outputText)(module, module.exports, require)
  const value = module.exports[exportName]
  if (!value || typeof value !== 'object') throw new Error(file + ' does not export an object named ' + exportName)
  return value
}

// Collect every leaf path (a.b.c). A key that is a string in one locale and an object
// in the other shows up as a difference too, because the leaf paths differ.
function leafPaths(node, prefix, out) {
  for (const [key, value] of Object.entries(node)) {
    const path = prefix ? prefix + '.' + key : key
    if (value !== null && typeof value === 'object') leafPaths(value, path, out)
    else if (typeof value === 'string') out.add(path)
    else out.add(path + ' <' + typeof value + '>')
  }
  return out
}

function walkTs(dir, out = []) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) {
      if (full !== i18nDir) walkTs(full, out)
    } else if (/\.(ts|tsx)$/.test(entry.name)) {
      out.push(full)
    }
  }
  return out
}

const en = leafPaths(loadLocale('en.ts', 'en'), '', new Set())
const id = leafPaths(loadLocale('id.ts', 'id'), '', new Set())
const missingInId = [...en].filter((k) => !id.has(k)).sort()
const extraInId = [...id].filter((k) => !en.has(k)).sort()

// Also verify every static t('...') key in src/ exists in the locale tables when checking the repo.
const missingRefs = []
if (!customDir) {
  const callRe = /\bt\(\s*['"]([a-zA-Z0-9_.-]+)['"]\s*[,)]/g
  for (const file of walkTs(srcDir)) {
    const text = readFileSync(file, 'utf8')
    let m
    while ((m = callRe.exec(text))) {
      if (!en.has(m[1])) missingRefs.push(`${m[1]} (${relative(srcDir, file).replace(/\\/g, '/')})`)
    }
  }
  missingRefs.sort()
}

if (missingInId.length === 0 && extraInId.length === 0 && missingRefs.length === 0) {
  console.log('i18n parity ok: ' + en.size + ' keys in en and id')
  process.exit(0)
}
for (const k of missingInId) console.error('missing in id.ts: ' + k)
for (const k of extraInId) console.error('missing in en.ts: ' + k)
for (const r of missingRefs) console.error('missing static t() key: ' + r)
console.error('i18n check FAILED: ' + missingInId.length + ' missing in id, ' + extraInId.length + ' missing in en, ' + missingRefs.length + ' missing t() refs')
process.exit(1)
