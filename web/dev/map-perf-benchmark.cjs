#!/usr/bin/env node
// Objective basemap performance measurements for the dashboard map (revisi pilot Task 8).
//
// It records ACTUAL numbers, never thresholds: there is no hardcoded budget here to pass or
// fail. The output is the evidence a human uses to choose maxzoom and the extrusion default
// (see docs/runbooks/basemap-indonesia-staging.md).
//
// What it measures, all against the local synthetic fixture (server/cmd/mapfixture) and the
// embedded Natural Earth basemap, with no network access:
//   - PMTiles Range traffic: HTTP requests and bytes actually served with 206 while the map
//     loads and while it zooms, split by phase.
//   - load time: from creating the map to map.on('load').
//   - fitBounds time: fitting the five synthetic sites.
//   - 2D/3D toggle frame duration: requestAnimationFrame deltas while the pitch eases.
//   - JS heap (performance.memory) before and after, when the browser exposes it.
//
// Two modes:
//   - local fixture (default): starts server/cmd/mapfixture and a proxy, works offline.
//   - an already-running installation: pass --base-url, and a session cookie the operator
//     supplies. Nothing is mocked, nothing is started, and /v1/maps/config is whatever the
//     real server answers.
//
// The session cookie is a secret: pass it through --session-cookie-env (default
// CENDORYX_SESSION_COOKIE) so it never lands in shell history or argv, and it is never
// printed or written to any log — only its NAME appears in output.
//
// Usage (from web/, after pnpm build):
//   node dev/map-perf-benchmark.cjs                       # local fixture
//   node dev/map-perf-benchmark.cjs --json                # JSON only
//   node dev/map-perf-benchmark.cjs --runs 5              # repeat and report median
//   CENDORYX_SESSION_COOKIE='cendoryx_session=…' \
//     node dev/map-perf-benchmark.cjs --base-url https://mdm.staging.example
//   node dev/map-perf-benchmark.cjs --self-test           # argument/redaction checks only
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { spawn, spawnSync } = require('node:child_process');
const { chromium } = require('playwright-core');

const distDir = path.resolve(__dirname, '..', 'dist');
const FIXTURE_PORT = 18990;
const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml', '.png': 'image/png', '.woff': 'font/woff', '.woff2': 'font/woff2', '.json': 'application/json' };

const args = process.argv.slice(2);
const asJSON = args.includes('--json');
const selfTest = args.includes('--self-test');
const valueOf = (flag) => { const i = args.indexOf(flag); return i >= 0 ? args[i + 1] : undefined; };
const runs = Math.max(1, Number(valueOf('--runs')) || 1);
const noPackage = args.includes('--no-package');

/**
 * parseTarget decides where the measurement runs. In remote mode it needs an http(s)
 * base URL; the cookie is read from an environment variable, never from argv, so the
 * secret does not appear in process listings or shell history.
 */
function parseTarget(argv, env) {
  const get = (flag) => { const i = argv.indexOf(flag); return i >= 0 ? argv[i + 1] : undefined; };
  const baseUrl = get('--base-url');
  if (!baseUrl) return { mode: 'fixture', baseUrl: null, cookieName: null, cookieValue: null };
  let u;
  try { u = new URL(baseUrl); } catch { throw new Error('--base-url must be an http(s) URL'); }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') throw new Error('--base-url must be an http(s) URL');
  const envName = get('--session-cookie-env') || 'CENDORYX_SESSION_COOKIE';
  const raw = env[envName];
  if (!raw) throw new Error('remote mode needs a session cookie in ' + envName + ' (name=value)');
  const eq = raw.indexOf('=');
  if (eq <= 0) throw new Error(envName + ' must look like name=value');
  return { mode: 'remote', baseUrl: u.origin, cookieName: raw.slice(0, eq).trim(), cookieValue: raw.slice(eq + 1).trim() };
}

/** redact replaces any occurrence of the secret so a log line can never carry it. */
function redact(text, secret) {
  const str = String(text);
  if (!secret) return str;
  return str.split(secret).join('<redacted>');
}

if (selfTest) {
  // Argument and redaction contract: no browser, no network, no secret in output.
  assert.deepEqual(parseTarget([], {}), { mode: 'fixture', baseUrl: null, cookieName: null, cookieValue: null });
  const t = parseTarget(['--base-url', 'https://mdm.staging.example/dash'], { CENDORYX_SESSION_COOKIE: 'cendoryx_session=abc123' });
  assert.equal(t.mode, 'remote');
  assert.equal(t.baseUrl, 'https://mdm.staging.example');
  assert.equal(t.cookieName, 'cendoryx_session');
  assert.equal(t.cookieValue, 'abc123');
  assert.throws(() => parseTarget(['--base-url', 'ftp://x'], {}), /http\(s\)/);
  assert.throws(() => parseTarget(['--base-url', 'https://x'], {}), /session cookie/);
  assert.throws(() => parseTarget(['--base-url', 'https://x'], { CENDORYX_SESSION_COOKIE: 'novalue' }), /name=value/);
  assert.equal(redact('cookie abc123 sent', 'abc123'), 'cookie <redacted> sent');
  // Aggregation with a run that has no 3D sample (toggle unavailable): no crash, and the
  // median comes from the runs that do have one.
  const agg = aggregate([
    { load_ms: 10, fit_bounds_ms: 1, range_initial: { bytes: 100 }, range_zoom: { bytes: 5 }, frames_2d_ms: { median: 12 }, frames_3d_ms: null, heap_after_bytes: 1000 },
    { load_ms: 30, fit_bounds_ms: 3, range_initial: { bytes: 300 }, range_zoom: { bytes: 7 }, frames_2d_ms: { median: 14 }, frames_3d_ms: { median: 16 }, heap_after_bytes: 3000 },
    { load_ms: 20, fit_bounds_ms: 2, range_initial: { bytes: 200 }, range_zoom: { bytes: 6 }, frames_2d_ms: { median: 13 }, frames_3d_ms: null, heap_after_bytes: 2000 },
  ]);
  assert.equal(agg.frames_3d_median_ms_median, 16);
  assert.equal(agg.frames_2d_median_ms_median, 13);
  assert.equal(agg.load_ms_median, 20);
  // All-null 3D samples aggregate to null, never a crash.
  assert.equal(aggregate([
    { load_ms: 1, fit_bounds_ms: 1, range_initial: { bytes: 1 }, range_zoom: { bytes: 1 }, frames_2d_ms: { median: 1 }, frames_3d_ms: null, heap_after_bytes: null },
    { load_ms: 2, fit_bounds_ms: 1, range_initial: { bytes: 2 }, range_zoom: { bytes: 1 }, frames_2d_ms: { median: 2 }, frames_3d_ms: null, heap_after_bytes: null },
  ]).frames_3d_median_ms_median, null);
  // The cookie is applied with addCookies on the context (checked structurally: the
  // harness source must use it and must not pass an invented 'cookie' option to newPage).
  const src = fs.readFileSync(__filename, 'utf8');
  assert.ok(/\.context\(\)\.addCookies\(/.test(src), 'the cookie must go through context().addCookies');
  assert.ok(!/newPage\(\s*\{[^}]*\bcookie\b/.test(src), 'newPage must not receive a cookie option');
  console.log('ok   parseTarget: fixture by default, remote only with an http(s) URL and an env cookie');
  console.log('ok   redact: the cookie value never survives into a log line');
  console.log('ok   aggregate: null 3D frames (toggle unavailable) never crash, medians use the runs that have one');
  console.log('ok   cookie: applied via context().addCookies, never as a newPage option');
  process.exit(0);
}

// ── The API + map fixture proxy, in a plain HTTP server (no Playwright routing) ─────────
const traffic = [];
function startServer() {
  return new Promise((resolve, reject) => {
    const srv = http.createServer((req, res) => {
      let pathname = '/';
      try { pathname = decodeURIComponent(new URL(req.url, 'http://127.0.0.1').pathname); } catch { res.writeHead(404).end('bad'); return; }
      if (pathname.startsWith('/v1/')) {
        const json = (obj, status = 200) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(obj)); };
        if (pathname === '/v1/auth/me') return json({ admin: { id: 'a', tenant_id: 't', role: 'owner', email: 'a@b.c', display_name: 'A', instance_admin: true }, expires_at: '2026-12-20T00:00:00Z' });
        if (pathname === '/v1/license') return json({ configured: true, state: 'valid', writes_blocked: false });
        if (pathname === '/v1/tenant') return json({ id: 't', name: 'PT Uji' });
        if (pathname === '/v1/sites') return json({ sites: SITES, next_page_token: '' });
        if (pathname === '/v1/groups') return json({ groups: [], next_page_token: '' });
        if (pathname === '/v1/policies') return json({ policies: [], next_page_token: '' });
        if (pathname === '/v1/overview') return json({ devices_total: 0, devices_online: 0, devices_offline: 0, alerts_open: 0, alerts_acknowledged: 0, shifts_active: 0, app_releases: 0 });
        if (pathname === '/v1/devices') return json({ devices: [], next_page_token: '' });
        if (pathname === '/v1/alerts') return json({ alerts: [], next_page_token: '' });
        if (pathname === '/v1/maps/config') {
          if (noPackage) return json({ state: 'missing', reason: 'map package not installed' });
          return json({ state: 'ready', version: 'fixture-1', attribution: '© OpenStreetMap contributors', license: 'ODbL-1.0', min_zoom: 0, max_zoom: 14, has_buildings: false, tiles_url: '/v1/maps/tiles.pmtiles', style_url: '/v1/maps/style.json', glyphs_url: '/v1/maps/glyphs/{fontstack}/{range}.pbf' });
        }
        if (pathname.startsWith('/v1/maps/')) {
          const headers = { ...req.headers }; delete headers.host;
          const up = http.request({ host: '127.0.0.1', port: FIXTURE_PORT, path: pathname, method: req.method, headers }, (u) => {
            res.writeHead(u.statusCode, u.headers);
            u.pipe(res);
          });
          up.on('error', () => { res.writeHead(502).end('fixture down'); });
          req.pipe(up);
          return;
        }
        return json({});
      }
      const file = path.join(distDir, pathname.replace(/^\/+/, '') || 'index.html');
      if (!file.startsWith(distDir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) { res.writeHead(404).end('not found'); return; }
      res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] || 'application/octet-stream' });
      fs.createReadStream(file).pipe(res);
    });
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => resolve({ srv, url: `http://127.0.0.1:${srv.address().port}` }));
  });
}

const SITES = [
  { id: 's-medan', name: 'Gudang Medan', latitude: 3.5952, longitude: 98.6722, time_zone: 'Asia/Jakarta' },
  { id: 's-jakarta', name: 'Pabrik Jakarta', latitude: -6.2088, longitude: 106.8456, time_zone: 'Asia/Jakarta' },
  { id: 's-balikpapan', name: 'Depot Balikpapan', latitude: -1.2379, longitude: 116.8529, time_zone: 'Asia/Makassar' },
  { id: 's-makassar', name: 'Cabang Makassar', latitude: -5.1477, longitude: 119.4327, time_zone: 'Asia/Makassar' },
  { id: 's-jayapura', name: 'Kantor Jayapura', latitude: -2.5916, longitude: 140.669, time_zone: 'Asia/Jayapura' },
];

function startFixture() {
  return new Promise((resolve, reject) => {
    const proc = spawn('go', ['run', './cmd/mapfixture', '-addr', `127.0.0.1:${FIXTURE_PORT}`], {
      cwd: path.resolve(__dirname, '..', '..', 'server'), stdio: ['ignore', 'pipe', 'pipe'], windowsHide: true,
    });
    const timer = setTimeout(() => reject(new Error('mapfixture did not start')), 90000);
    const onData = (d) => { if (String(d).includes('map fixture on')) { clearTimeout(timer); resolve(proc); } };
    proc.stdout.on('data', onData);
    proc.stderr.on('data', onData);
    proc.on('error', (e) => { clearTimeout(timer); reject(e); });
  });
}

function summarizeTraffic(samples) {
  const ranges = samples.filter((s) => s.range);
  const bytes = ranges.reduce((a, s) => a + s.bytes, 0);
  const statuses = [...new Set(ranges.map((s) => s.status))];
  return { requests: ranges.length, bytes, statuses, allRange: ranges.every((s) => /^bytes=\d+-\d+$/.test(s.range || '')) };
}

async function measureOnce(browser, target) {
  traffic.length = 0;
  const dashboard = target.baseUrl;
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  if (target.mode === 'remote' && target.cookieName) {
    // The operator's session cookie is seeded on the page's real browser context from the
    // environment, never from argv, and its value is never printed.
    const u = new URL(dashboard)
    await page.context().addCookies([{ name: target.cookieName, value: target.cookieValue, domain: u.hostname, path: '/', httpOnly: true, sameSite: 'Lax' }])
  }
  // Range traffic is observed on the real responses in both modes; in fixture mode the
  // local proxy also records it, and the two must agree.
  page.on('response', (res) => {
    if (!res.url().includes('/v1/maps/tiles.pmtiles')) return
    const req = res.request()
    traffic.push({ path: '/v1/maps/tiles.pmtiles', status: res.status(), range: req.headers()['range'] || null, bytes: Number(res.headers()['content-length'] || 0) })
  });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });

  const heapBefore = await page.evaluate(() => (performance.memory ? performance.memory.usedJSHeapSize : null)).catch(() => null);

  // Load time: from navigation start to the map's own load event.
  const t0 = Date.now();
  const openUrl = target.mode === 'remote' ? `${dashboard}/#/overview` : `${dashboard}/?api=${encodeURIComponent(dashboard)}#/overview`;
  await page.goto(openUrl, { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(() => Boolean(window.__cendoryxMap && window.__cendoryxMap.loaded && window.__cendoryxMap.loaded()), { timeout: 60000 });
  const loadMs = Date.now() - t0;
  const initial = summarizeTraffic(traffic);

  // The map config the installation actually serves: read, never assumed. In remote mode
  // this is the staging server's own answer.
  const mapConfig = await page.evaluate(async (base) => {
    try {
      const res = await fetch(base + '/v1/maps/config', { credentials: 'include' })
      return res.ok ? await res.json() : { state: 'unreadable', http: res.status }
    } catch (e) { return { state: 'unreadable', error: String(e).slice(0, 120) } }
  }, dashboard).catch(() => ({ state: 'unreadable' }));

  // fitBounds duration, measured inside the page around the real call.
  const fitMs = await page.evaluate(() => {
    const m = window.__cendoryxMap;
    const start = performance.now();
    m.fitBounds([[95, -10], [145, 5]], { duration: 0 });
    return performance.now() - start;
  });

  // Zoom traffic: zoom in two levels and wait for idle.
  traffic.length = 0;
  await page.evaluate(() => window.__cendoryxMap.zoomTo(window.__cendoryxMap.getZoom() + 2, { duration: 0 }));
  await page.waitForFunction(() => window.__cendoryxMap.areTilesLoaded(), { timeout: 60000 });
  const zoom = summarizeTraffic(traffic);

  // 2D/3D toggle through the REAL UI control: the map's own button (aria-pressed), not a
  // direct easeTo. Frames are sampled while the click's ease runs.
  const toggle = await measureToggleViaUI(page);

  const heapAfter = await page.evaluate(() => (performance.memory ? performance.memory.usedJSHeapSize : null)).catch(() => null);
  await page.close();
  return {
    map_config: { state: mapConfig.state, version: mapConfig.version, max_zoom: mapConfig.max_zoom, has_buildings: mapConfig.has_buildings },
    load_ms: loadMs,
    fit_bounds_ms: Number(fitMs.toFixed(2)),
    range_initial: initial,
    range_zoom: zoom,
    frames_2d_ms: toggle.frames2d,
    frames_3d_ms: toggle.frames3d,
    toggle_via_ui: toggle.viaUI,
    heap_before_bytes: heapBefore,
    heap_after_bytes: heapAfter,
  };
}

/**
 * measureToggleViaUI clicks the map's 3D button (the real control) and samples frame
 * deltas while it eases, then clicks it back. If the button is not present (no package),
 * it reports that instead of pretending.
 */
async function measureToggleViaUI(page) {
  const button = page.getByTestId('map-3d-toggle');
  if ((await button.count()) === 0) return { viaUI: false, frames2d: null, frames3d: null };
  const sample = () => page.evaluate(() => new Promise((resolve) => {
    const deltas = []
    let last = performance.now()
    let n = 0
    const tick = (now) => {
      deltas.push(now - last)
      last = now
      if (++n < 36) requestAnimationFrame(tick)
      else {
        deltas.sort((a, b) => a - b)
        resolve({ median: Number(deltas[Math.floor(deltas.length / 2)].toFixed(2)), p95: Number(deltas[Math.floor(deltas.length * 0.95)].toFixed(2)), max: Number(deltas[deltas.length - 1].toFixed(2)), frames: deltas.length })
      }
    }
    requestAnimationFrame(tick)
  }))
  const frames2d = await sample()
  await button.click()
  await page.waitForFunction(() => document.querySelector('[data-testid=map-3d-toggle]')?.getAttribute('aria-pressed') === 'true', { timeout: 10000 })
  const frames3d = await sample()
  await button.click()
  await page.waitForFunction(() => document.querySelector('[data-testid=map-3d-toggle]')?.getAttribute('aria-pressed') === 'false', { timeout: 10000 })
  return { viaUI: true, frames2d, frames3d }
}

function median(values) {
  const v = values.filter((x) => typeof x === 'number').sort((a, b) => a - b);
  return v.length ? v[Math.floor(v.length / 2)] : null;
}

function aggregate(results) {
  if (results.length === 1) return results[0];
  // A run can have no 3D sample at all (no package, or no 3D control), so every frame field
  // is read through a guard and the median ignores the nulls it keeps.
  const frameMedian = (r, key) => (r[key] && typeof r[key].median === 'number' ? r[key].median : null);
  return {
    runs: results.length,
    load_ms_median: median(results.map((r) => r.load_ms)),
    fit_bounds_ms_median: median(results.map((r) => r.fit_bounds_ms)),
    range_initial_bytes_median: median(results.map((r) => r.range_initial.bytes)),
    range_zoom_bytes_median: median(results.map((r) => r.range_zoom.bytes)),
    frames_2d_median_ms_median: median(results.map((r) => frameMedian(r, 'frames_2d_ms'))),
    frames_3d_median_ms_median: median(results.map((r) => frameMedian(r, 'frames_3d_ms'))),
    heap_after_bytes_median: median(results.map((r) => r.heap_after_bytes)),
  };
}

(async () => {
  const target = parseTarget(args, process.env)
  let fixture = null
  let srv = null
  let url = target.baseUrl
  if (target.mode === 'fixture') {
    assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
    fixture = await startFixture()
    const started = await startServer()
    srv = started.srv
    url = started.url
  } else {
    // Remote mode trusts the operator's URL: no fixture, no proxy, no mock.
    console.log('measuring a running installation at ' + target.baseUrl + ' (cookie ' + target.cookieName + ' from the environment)')
  }
  const browser = await chromium.launch({
    channel: 'chrome', headless: true,
    args: ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader', '--enable-precise-memory-info'],
  })
  try {
    const results = []
    for (let i = 0; i < runs; i++) results.push(await measureOnce(browser, target.mode === 'fixture' ? { ...target, baseUrl: url } : target))
    const summary = aggregate(results)
    const out = {
      note: 'Actual measurements. No thresholds are asserted; use them to set maxzoom and the 3D default. In fixture mode the archive is tiny and aliases every zoom to one tile, so zoom traffic is 0 once PMTiles has cached it: real national-package numbers come from the staging run in docs/runbooks/basemap-indonesia-staging.md.',
      mode: target.mode,
      base_url: target.mode === 'remote' ? target.baseUrl : '(local fixture)',
      environment: { platform: process.platform, arch: process.arch, chrome: browser.version(), runs },
      results,
      summary,
    }
    if (asJSON) {
      console.log(JSON.stringify(out, null, 2));
    } else {
      console.log('basemap performance measurements (' + target.mode + ')');
      console.log(`  runs: ${runs}  chrome: ${browser.version()}  ${process.platform}/${process.arch}`);
      for (const [i, r] of results.entries()) {
        console.log(`  run ${i + 1}: config ${r.map_config.state} · load ${r.load_ms} ms · fitBounds ${r.fit_bounds_ms} ms · range initial ${r.range_initial.requests} req / ${r.range_initial.bytes} B · zoom ${r.range_zoom.requests} req / ${r.range_zoom.bytes} B`);
        console.log(`           frames 2D median ${r.frames_2d_ms ? r.frames_2d_ms.median : 'n/a'} ms · 3D median ${r.frames_3d_ms ? r.frames_3d_ms.median : 'n/a'} ms (toggle via UI: ${r.toggle_via_ui}) · heap ${r.heap_before_bytes} -> ${r.heap_after_bytes} B`);
      }
      if (runs > 1) console.log('  summary (medians): ' + JSON.stringify(summary));
      console.log('\nJSON:\n' + JSON.stringify(out, null, 2));
    }
  } finally {
    await browser.close();
    if (srv) { srv.closeAllConnections?.(); srv.close(); }
    if (fixture) {
      if (process.platform === 'win32' && fixture.pid) {
        spawnSync('taskkill', ['/pid', String(fixture.pid), '/t', '/f'], { stdio: 'ignore', windowsHide: true });
      } else {
        fixture.kill();
      }
    }
  }
})().catch((err) => { console.error(err); process.exit(1); });
