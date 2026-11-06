#!/usr/bin/env node
// Pixel-diff each mockup/current PNG pair from dev/mockup-parity.cjs output.
// Prints pairs ranked by differing-pixel percentage; screenshots with a render-time
// clock/ticker differ trivially, so only large diffs warrant human review.
const fs = require('fs');
const path = require('path');
const { PNG } = require('pngjs');

const dir = process.argv[2] || path.join(process.env.TEMP || '.', 'cendoryx-parity');
const files = fs.readdirSync(dir).filter((f) => f.endsWith('-mockup.png'));

const rows = [];
for (const f of files) {
  const cur = f.replace(/-mockup\.png$/, '-current.png');
  if (!fs.existsSync(path.join(dir, cur))) continue;
  const a = PNG.sync.read(fs.readFileSync(path.join(dir, f)));
  const b = PNG.sync.read(fs.readFileSync(path.join(dir, cur)));
  if (a.width !== b.width || a.height !== b.height) {
    rows.push({ name: f.replace(/-mockup\.png$/, ''), pct: 100, note: `size ${a.width}x${a.height} vs ${b.width}x${b.height}` });
    continue;
  }
  let diff = 0;
  for (let i = 0; i < a.data.length; i += 4) {
    if (Math.abs(a.data[i] - b.data[i]) > 24 || Math.abs(a.data[i + 1] - b.data[i + 1]) > 24 || Math.abs(a.data[i + 2] - b.data[i + 2]) > 24) diff++;
  }
  rows.push({ name: f.replace(/-mockup\.png$/, ''), pct: +((100 * diff) / (a.width * a.height)).toFixed(2) });
}
rows.sort((x, y) => y.pct - x.pct);
for (const r of rows) console.log(`${String(r.pct).padStart(6)}%  ${r.name}${r.note ? '  (' + r.note + ')' : ''}`);
