#!/usr/bin/env node
// The restore commands the Backup screen prints, run through the real shells: bash, and
// PowerShell both parsing the literal and handing it to a script with -File.
// Usage (from web/):  node dev/shell-quote.test.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');
const ts = require('typescript');

const source = fs.readFileSync(path.join(__dirname, '..', 'src', 'lib', 'windowsEnrollment.ts'), 'utf8');
const mod = { exports: {} };
new Function('module', 'exports', ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText)(mod, mod.exports);
const { psQuote, shQuote } = mod.exports;

const win = process.platform === 'win32';
// Git's bash by full path: a bare "bash" on Windows can start WSL instead.
const bash = win ? path.resolve(execFileSync('git', ['--exec-path'], { encoding: 'utf8' }).trim(), '../../../bin/bash.exe') : 'bash';
const ps = win ? 'powershell' : 'pwsh';

function run(exe, args, input) {
  const r = spawnSync(exe, args, { encoding: 'utf8', input });
  assert.equal(r.status, 0, `${exe}: ${r.error ?? r.stderr}`);
  return r.stdout;
}
const powershell = (script) => run(ps, ['-NoProfile', '-NonInteractive', '-EncodedCommand', Buffer.from(script, 'utf16le').toString('base64')]);
const emit = (expr) => `[Console]::Out.Write([Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes(${expr})))`;
const decode = (s) => Buffer.from(s.trim(), 'base64').toString('utf8');

const hard = ['a  b', "it's", '$HOME $env:TEMP', '$(echo no)', '`n`id`', '\u2018c\u2019 \u201ad\u201b', '; & | < > ( ) %X% !y'];
const all = [...hard, hard.join(' ')];

for (const name of [...all, 'say "hi"']) {
  const value = `/srv/${name}/x.tar.gz`;
  assert.equal(run(bash, ['-s'], `printf %s ${shQuote(value)}`), value, `bash: ${name}`);
  assert.equal(decode(powershell(emit(psQuote(value)))), value, `powershell literal: ${name}`);
}
console.log('ok: bash and PowerShell read the quoted path back unchanged');

// A Windows file name cannot hold a double quote, so -File is tried without one.
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cdx-quote-'));
try {
  const script = path.join(dir, 'echo.ps1');
  fs.writeFileSync(script, `param([string]$Mode, [string]$Backup)\n${emit('$Backup')}\n`);
  for (const name of all) {
    const value = `C:\\Backup ${name}\\x.zip`;
    assert.equal(decode(powershell(`& ${ps} -NoProfile -ExecutionPolicy Bypass -File ${psQuote(script)} -Mode restore -Backup ${psQuote(value)}`)), value, `-File: ${name}`);
  }
  console.log('ok: the script started with -File receives the Windows path unchanged');
} finally {
  fs.rmSync(dir, { recursive: true, force: true });
}
