#!/usr/bin/env node
// Mockup parity harness: renders every design-system §12 screen on (a) the frozen mockup
// build `Cendoryx-Mockup.html` and (b) the current web build, then screenshots both.
//
//   node dev/mockup-parity.cjs <mockup-url> <current-url> <out-dir>
//
// Both servers must already run (dev/serve-static.cjs). Output is PNG pairs named
// NN-<screen>-mockup.png / NN-<screen>-current.png for a human/model side-by-side review.
const { chromium } = require('playwright-core');
const fs = require('fs');
const path = require('path');

const mockupBase = (process.argv[2] || 'http://127.0.0.1:8901').replace(/\/+$/, '');
const currentBase = (process.argv[3] || 'http://127.0.0.1:8902').replace(/\/+$/, '');
const outDir = process.argv[4] || path.join(process.env.TEMP || '.', 'cendoryx-parity');
fs.mkdirSync(outDir, { recursive: true });

// design-system §12 screen inventory mapped to hash routes of the current app.
const screens = [
  { n: '02', name: 'overview', route: '/overview' },
  { n: '03a', name: 'devices', route: '/devices' },
  { n: '03b', name: 'device-detail', route: null }, // navigated from the list
  { n: '04', name: 'enrollment', route: '/enrollment' },
  { n: '05', name: 'policies', route: '/policies' },
  { n: '06', name: 'apps', route: '/apps' },
  { n: '06b', name: 'releases', route: '/releases' },
  { n: '07', name: 'web-filter', route: '/web-filter' },
  { n: '08', name: 'kiosk', route: '/kiosk' },
  { n: '09', name: 'operators', route: '/operators' },
  { n: '10', name: 'custody', route: '/custody' },
  { n: '11a', name: 'alerts', route: '/alerts' },
  { n: '11b', name: 'reports', route: '/reports' },
  { n: '12', name: 'audit', route: '/audit' },
  { n: '13', name: 'settings', route: '/settings' },
  { n: '14', name: 'partner', route: '/partner' },
  { n: '16', name: 'agent', route: '/agent' },
];

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  const errors = [];
  page.on('pageerror', (e) => errors.push(String(e).slice(0, 300)));

  // A unique query per shot forces a full document load — hash-only gotos don't fire `load`
  // and the previous in-flight navigation interrupts the next one.
  let seq = 0;
  const shoot = async (base, tag, route) => {
    await page.goto(`${base}/?p=${seq++}#${route || ''}`, { waitUntil: 'load', timeout: 30000 });
    await page.waitForTimeout(2500); // fonts, charts, map tiles settle
    return page.screenshot({ path: path.join(outDir, `${tag}.png`) });
  };

  for (const s of screens) {
    if (!s.route) continue;
    try {
      await shoot(mockupBase, `${s.n}-${s.name}-mockup`, s.route);
      await shoot(currentBase, `${s.n}-${s.name}-current`, s.route);
      console.log(`ok   ${s.n} ${s.name}`);
    } catch (e) {
      console.log(`FAIL ${s.n} ${s.name}: ${String(e).slice(0, 200)}`);
    }
  }

  // Device detail needs a real row click (demo data ids differ between builds).
  try {
    for (const [base, tag] of [[mockupBase, '03b-device-detail-mockup'], [currentBase, '03b-device-detail-current']]) {
      await page.goto(`${base}/?p=${seq++}#/devices`, { waitUntil: 'load', timeout: 30000 });
      await page.waitForTimeout(2500);
      const row = page.locator('table tbody tr').first();
      await row.click({ timeout: 10000 });
      await page.waitForTimeout(2500);
      await page.screenshot({ path: path.join(outDir, `${tag}.png`) });
    }
    console.log('ok   03b device-detail');
  } catch (e) {
    console.log(`FAIL 03b device-detail: ${String(e).slice(0, 200)}`);
  }

  if (errors.length) console.log('page errors:\n' + errors.slice(0, 10).join('\n'));
  await browser.close();
  console.log(`shots in ${outDir}`);
})();
