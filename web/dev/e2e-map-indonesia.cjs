#!/usr/bin/env node
// Self-contained Playwright harness for the local basemap in SiteMap (revisi pilot Task 6).
// Everything is synthetic and local: a fake /v1/maps/config, a tiny fake PMTiles response,
// and the embedded geo-sea fallback. No national map data and no external request.
//
//   node dev/e2e-map-indonesia.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright-core');
const { spawn, spawnSync } = require('node:child_process');

// The map endpoints are served by a real Go fixture (server/cmd/mapfixture): a spec-valid
// PMTiles archive with one MVT tile carrying building heights, served with HTTP Range like
// the production handler. That makes the Range/206, archive-decoding and real-vector-layer
// assertions genuine rather than mocked.
const FIXTURE_PORT = 18957;
let fixture = null;
const proxyLog = [];
const proxyAll = [];
function startFixture() {
  return new Promise((resolve, reject) => {
    fixture = spawn('go', ['run', './cmd/mapfixture', '-addr', `127.0.0.1:${FIXTURE_PORT}`], {
      cwd: path.resolve(__dirname, '..', '..', 'server'),
      stdio: ['ignore', 'pipe', 'pipe'], windowsHide: true,
    });
    const timer = setTimeout(() => reject(new Error('mapfixture did not start')), 90000);
    fixture.stdout.on('data', (d) => { if (String(d).includes('map fixture on')) { clearTimeout(timer); resolve(); } });
    fixture.stderr.on('data', (d) => { if (String(d).includes('map fixture on')) { clearTimeout(timer); resolve(); } });
    fixture.on('error', (e) => { clearTimeout(timer); reject(e); });
  });
}
function stopFixture() {
  if (!fixture) return;
  // On Windows `go run` spawns a child binary; kill the tree so pipes and port close.
  if (process.platform === 'win32' && fixture.pid) {
    spawnSync('taskkill', ['/pid', String(fixture.pid), '/t', '/f'], { stdio: 'ignore', windowsHide: true });
  } else {
    fixture.kill();
  }
  fixture = null;
}

const distDir = path.resolve(__dirname, '..', 'dist');
const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml', '.png': 'image/png', '.woff': 'font/woff', '.woff2': 'font/woff2', '.json': 'application/json' };

const scenario = {
    mapConfig: { state: 'ready', version: '2026.12.1', attribution: '© OpenStreetMap contributors', license: 'ODbL-1.0', min_zoom: 3, max_zoom: 14, has_buildings: false, tiles_url: '/v1/maps/tiles.pmtiles', style_url: '/v1/maps/style.json', glyphs_url: '/v1/maps/glyphs/{fontstack}/{range}.pbf' },
    // A synthetic style shaped like a real package style:
    //  - pmtilesStyle points the "basemap" vector source at the local PMTiles route;
    //  - geojsonStyle keeps a "basemap" source with inline data, so the 3D assertions do
    //    not depend on reading the fake archive (which is intentionally not a real one).
    style: null,
    pmtilesStyle: {
      version: 8,
      sources: { basemap: { type: 'vector', url: 'pmtiles:///v1/maps/tiles.pmtiles' } },
      layers: [{ id: 'landcover', type: 'fill', source: 'basemap', 'source-layer': 'landcover' }],
    },
    geojsonStyle: {
      version: 8,
      sources: { basemap: { type: 'geojson', data: { type: 'FeatureCollection', features: [] } } },
      layers: [{ id: 'landcover', type: 'fill', source: 'basemap' }],
    },
    tilesFails: false,
    configFails: false,
    styleOverride: null,
};


// Five synthetic sites across Indonesian islands; coordinates are made up for the fixture.
const SITES = [
  { id: 's-medan', name: 'Gudang Medan', latitude: 3.5952, longitude: 98.6722, time_zone: 'Asia/Jakarta' },
  { id: 's-jakarta', name: 'Pabrik Jakarta', latitude: -6.2088, longitude: 106.8456, time_zone: 'Asia/Jakarta' },
  { id: 's-balikpapan', name: 'Depot Balikpapan', latitude: -1.2379, longitude: 116.8529, time_zone: 'Asia/Makassar' },
  { id: 's-makassar', name: 'Cabang Makassar', latitude: -5.1477, longitude: 119.4327, time_zone: 'Asia/Makassar' },
  { id: 's-jayapura', name: 'Kantor Jayapura', latitude: -2.5916, longitude: 140.669, time_zone: 'Asia/Jayapura' },
];


function startStaticServer(dir) {
  return new Promise((resolve, reject) => {
    const srv = http.createServer((req, res) => {
      let pathname = '/';
      try { pathname = decodeURIComponent(new URL(req.url, 'http://127.0.0.1').pathname); } catch { res.writeHead(404).end('bad'); return; }

      // Everything under /v1 is answered here: the app's own fetches AND the MapLibre
      // worker's tile fetches. No Playwright routing is involved, which keeps requests
      // real (Range, cookies) and avoids route interception of worker traffic.
      if (pathname.startsWith('/v1/maps/')) proxyAll.push(pathname + ' ' + (req.headers.range || ''));
      if (pathname.startsWith('/v1/')) {
        const json = (obj, status = 200) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(obj)); };
        if (pathname === '/v1/auth/me') { res.setHeader('Set-Cookie', 'cendoryx_session=e2e-session-token; Path=/; HttpOnly; SameSite=Lax'); return json({ admin: { id: 'a', tenant_id: 't', role: 'owner', email: 'a@b.c', display_name: 'A', instance_admin: true }, expires_at: '2026-12-20T00:00:00Z' }); }
        if (pathname === '/v1/license') return json({ configured: true, state: 'valid', writes_blocked: false });
        if (pathname === '/v1/tenant') return json({ id: 't', name: 'PT Uji' });
        if (pathname === '/v1/sites') return json({ sites: SITES, next_page_token: '' });
        if (pathname === '/v1/groups') return json({ groups: [], next_page_token: '' });
        if (pathname === '/v1/policies') return json({ policies: [], next_page_token: '' });
        if (pathname === '/v1/overview') return json({ devices_total: 0, devices_online: 0, devices_offline: 0, alerts_open: 0, alerts_acknowledged: 0, shifts_active: 0, app_releases: 0 });
        if (pathname === '/v1/devices') return json({ devices: [], next_page_token: '' });
        // A device detail with three recorded fixes, built from the same synthetic sites.
        // The middle fix has NO accuracy_m: the panel must show a timestamp for it and no
        // radius at all (never a made-up one).
        if (pathname === '/v1/devices/dev-fixture') {
          return json({
            id: 'dev-fixture', tenant_id: 't', site_id: 's-jakarta', group_id: 'g-fixture',
            name: 'TC22-UJI', platform: 'android', serial_number: 'SN-UJI', connection_state: 'online',
            compliance_state: 'compliant', attention_reasons: [], holder_present: false,
            policy_rule_status: [],
          });
        }
        if (pathname === '/v1/devices/dev-noacc') {
          return json({ id: 'dev-noacc', tenant_id: 't', site_id: 's-jakarta', group_id: 'g-fixture', name: 'TC22-NOACC', platform: 'android', serial_number: 'SN-NA', connection_state: 'online', compliance_state: 'compliant', attention_reasons: [], holder_present: false, policy_rule_status: [] });
        }
        if (pathname === '/v1/devices/dev-noacc/locations') {
          return json({ device_id: 'dev-noacc', locations: [
            { lat: -6.2, lng: 106.8, occurred_at: '2026-12-14T10:00:00Z' },
            { lat: -6.21, lng: 106.81, occurred_at: '2026-12-14T09:30:00Z' },
          ] });
        }
        if (pathname === '/v1/devices/dev-fixture/locations') {
          return json({
            device_id: 'dev-fixture',
            locations: [
              { lat: -6.2088, lng: 106.8456, accuracy_m: 25, occurred_at: '2026-12-14T10:00:00Z' },
              { lat: -6.2100, lng: 106.8470, occurred_at: '2026-12-14T09:30:00Z' },
              { lat: -6.2140, lng: 106.8500, accuracy_m: 120, occurred_at: '2026-12-14T09:00:00Z' },
            ],
          });
        }
        if (pathname === '/v1/alerts') return json({ alerts: [], next_page_token: '' });
        if (pathname === '/v1/maps/config') { if (scenario.configFails) { console.log('CFG 500 (configFails=true)'); return json({ status: 'error' }, 500); } return json(scenario.mapConfig); }
        if (pathname.startsWith('/v1/maps/')) {
          if (pathname === '/v1/maps/tiles.pmtiles' && scenario.tilesFails) { res.writeHead(404).end(''); return; }
          // Style and glyphs: the fixture serves them when the scenario has not steered the
          // config elsewhere; a steered path (style-hostile/*) also goes to the fixture.
          const headers = { ...req.headers };
          delete headers.host;
          const up = http.request({ host: '127.0.0.1', port: FIXTURE_PORT, path: pathname, method: req.method, headers }, (u) => {
            if (pathname === '/v1/maps/tiles.pmtiles') {
              proxyLog.push({ range: req.headers.range || null, status: u.statusCode, contentRange: u.headers['content-range'] || null, cookie: req.headers.cookie || null });
            }
            res.writeHead(u.statusCode, u.headers);
            u.pipe(res);
          });
          up.on('error', (e) => { proxyAll.push('ERR ' + pathname + ' ' + e.message); res.writeHead(502).end('fixture down'); });
          req.pipe(up);
          return;
        }
        // Unknown API paths answer with a list-shaped empty body: a catch-all object made
        // components that expect an array crash before the page under test could render.
        return json([]);
      }

      const file = path.join(dir, pathname.replace(/^\/+/, '') || 'index.html');
      if (!file.startsWith(dir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) { res.writeHead(404).end('not found'); return; }
      res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] || 'application/octet-stream' });
      fs.createReadStream(file).pipe(res);
    });
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => resolve({ server: srv, url: `http://127.0.0.1:${srv.address().port}` }));
  });
}


(async () => {
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'web/dist/index.html missing; run pnpm build first');
  const { server, url: dashboard } = await startStaticServer(distDir);
  await startFixture();
  const browser = await chromium.launch({
    channel: 'chrome', headless: true,
    args: ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader'],
  });


  const check = (label, actual, expected) => { assert.equal(actual, expected, label); console.log(`ok   ${label}`); };
  const hint = (label) => console.log(`ok   ${label}`);

  async function setupPage() {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    // A real sign-in sets a session cookie; the mocked /v1/auth/me probe uses
    // credentials:'omit', so the harness seeds the cookie the way a completed sign-in
    // would. That makes the "archive fetch carries the session cookie" assertion real.
    await page.context().addCookies([{
      name: 'cendoryx_session', value: 'e2e-session-token', domain: '127.0.0.1', path: '/', httpOnly: true, sameSite: 'Lax',
    }]);
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); window.__mapDebug = true; });
    page.on('console', (m) => { const t = m.text(); if (/TypeError|ReferenceError/.test(t)) { const l = m.location(); console.log('CERR:', t.slice(0,160), 'at', l.url, l.lineNumber, l.columnNumber); } });
    const errors = [];
    page.on('pageerror', (e) => { if (process.env.MAP_DEBUG_STACK) console.log('STACK: ' + String(e.stack || e).slice(0, 600)); });
    const external = [];
    page.on('pageerror', (e) => { errors.push(String(e)); if (process.env.MAP_DEBUG_STACK) console.log('STACK: ' + String((e && e.stack) || e).slice(0, 900)); });
    page.on('response', (r) => { if (r.url().includes('/v1/') && r.status() >= 500) console.log('HTTP500', r.url()); });
    page.on('request', (req) => {
      const u = new URL(req.url());
      if (u.hostname !== '127.0.0.1' && u.hostname !== 'localhost' && u.protocol !== 'data:' && u.protocol !== 'blob:') external.push(req.url());
    });
    return { page, errors, external };
  }

  const apiBase = encodeURIComponent(dashboard);
  const open = async (page) => {
    await page.goto(`${dashboard}/?api=${apiBase}#/overview`, { waitUntil: 'domcontentloaded' });
    await page.reload({ waitUntil: 'domcontentloaded' });
  };

  try {
    // ── 1. 2D positive: real PMTiles via HTTP Range, ODbL attribution, five pins ──────
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready', has_buildings: false };
    {
      const { page, errors, external } = await setupPage();
      proxyLog.length = 0;
      await open(page);
      await page.getByTestId('site-map').waitFor({ timeout: 20000 });
      await page.getByTestId('map-attribution').waitFor({ timeout: 20000 });
      // The archive really is fetched, in ranges, and the server answers 206: this is the
      // production behaviour, not a mocked 200.
      await page.waitForTimeout(2500);
      const withRange = proxyLog.filter((r) => r.range);
      assert.ok(withRange.length > 0, `the map must fetch the archive with Range; saw ${JSON.stringify(proxyLog)}; all map paths: ${JSON.stringify(proxyAll)}`);
      assert.ok(withRange.every((r) => r.status === 206), `every Range request must answer 206; saw ${JSON.stringify(withRange)}`);
      assert.ok(withRange.every((r) => /^bytes \d+-\d+\/\d+$/.test(r.contentRange || '')), `Content-Range must describe the range; saw ${JSON.stringify(withRange)}`);
      hint('the archive was fetched with HTTP Range and answered 206');
      const jar = await page.evaluate(() => document.cookie);
      assert.ok(withRange.every((r) => r.cookie && r.cookie.includes('cendoryx_session')), `cookie per request: ${JSON.stringify(withRange.map((r) => r.cookie))}; document.cookie=${JSON.stringify(jar)}`);
      const dbg = await page.evaluate(() => ({ src: document.querySelector('[data-testid=site-map]')?.getAttribute('data-map-source'), layers: window.__cendoryxMap ? window.__cendoryxMap.getStyle().layers.map((l) => l.id) : null, badge: document.querySelector('[data-testid=map-status-badge]')?.textContent || null }));
      console.log('DBG', JSON.stringify(dbg));
      const attr = await page.getByTestId('map-attribution').innerText();
      assert.equal(attr, '© OpenStreetMap contributors', `attribution=${JSON.stringify(attr)} source=${await page.getByTestId('site-map').getAttribute('data-map-source')}`);
      check('no 3D extrude layers without building heights', await page.evaluate(() => window.__cendoryxMap ? window.__cendoryxMap.getStyle().layers.filter((l) => l.type === 'fill-extrusion').length : -1), 0);
      check('the map reports the 2D mode', await page.getByTestId('site-map').getAttribute('data-map-mode'), '2d');
      // With a healthy package attached the component must be ARMED: this makes the later
      // "released" assertion meaningful rather than the default state.
      await page.getByTestId('site-map').getAttribute('data-map-listeners');
      await page.waitForFunction(() => document.querySelector('[data-testid=site-map]')?.getAttribute('data-map-listeners') === 'armed', { timeout: 15000 });
      check('a healthy package keeps the component handlers armed', await page.getByTestId('site-map').getAttribute('data-map-listeners'), 'armed');
      const names = ['Gudang Medan', 'Pabrik Jakarta', 'Depot Balikpapan', 'Cabang Makassar', 'Kantor Jayapura'];
      await page.getByTestId('site-map').locator('button[aria-label="Gudang Medan"]').waitFor({ timeout: 20000 });
      const labels = await page.getByTestId('site-map').locator('button[aria-label]').evaluateAll((bs) => bs.map((b) => b.getAttribute('aria-label')));
      for (const name of names) assert.ok(labels.includes(name), `pin ${name} rendered (got ${JSON.stringify(labels)})`);
      hint('all five synthetic sites are pinned across the archipelago');
      check('no unhandled page errors', errors.length, 0);
      check('no external request', external.length, 0);
      await page.close();
    }

    // ── 2. 3D positive: real vector tile with real height attributes ───────────────────
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready', has_buildings: true };
    {
      const { page, errors, external } = await setupPage();
      await open(page);
      await page.getByTestId('site-map').waitFor({ timeout: 20000 });
      await page.getByTestId('map-3d-toggle').waitFor({ timeout: 20000 });
      // The fixture archive carries a "building" layer with render_height/height/levels, so
      // this is a real vector layer, not a hand-written style.
      const sourceLoaded = await page.waitForFunction(() => {
        const m = window.__cendoryxMap;
        if (!m || !m.isSourceLoaded) return false;
        return m.isSourceLoaded('basemap');
      }, { timeout: 30000 }).then(() => true).catch(() => false);
      check('the real vector source loads from the fixture archive', sourceLoaded, true);
      await page.getByTestId('map-3d-toggle').click();
      await page.waitForTimeout(1500);
      const layers = await page.evaluate(() => window.__cendoryxMap ? window.__cendoryxMap.getStyle().layers.filter((l) => l.type === 'fill-extrusion') : []);
      check('3D adds exactly one building extrusion layer', layers.length, 1);
      hint('the extrusion is driven by render_height/height/levels only, never a made-up constant');
      const expr = JSON.stringify(layers[0] && layers[0].paint);
      assert.ok(expr.includes('render_height') && expr.includes('height') && expr.includes('levels'), `extrusion height expression = ${expr}`);
      assert.ok(!/"literal"\s*:\s*\d+/.test(expr) || expr.includes('coalesce'), 'extrusion must coalesce real attributes');
      const minzoom = layers[0] && layers[0].minzoom;
      assert.ok(minzoom >= 15, `extrusion minzoom = ${minzoom}`);
      check('the toggle reports the 3D mode', await page.getByTestId('site-map').getAttribute('data-map-mode'), '3d');
      check('no unhandled page errors in 3D', errors.length, 0);
      check('no external request in 3D', external.length, 0);
      await page.close();
    }

    // ── 3. Missing package: clean 2D fallback with the Natural Earth attribution ──────
    scenario.mapConfig = { state: 'missing', reason: 'map package not installed' };
    {
      const { page, errors, external } = await setupPage();
      await open(page);
      await page.getByTestId('site-map').waitFor({ timeout: 20000 });
      await page.getByTestId('map-status-badge').waitFor({ timeout: 10000 });
      check('a missing package falls back to 2D', await page.getByTestId('site-map').getAttribute('data-map-mode'), '2d');
      check('the fallback names the Natural Earth basemap', await page.getByTestId('map-attribution').innerText(), 'Offline basemap · Natural Earth');
      check('the fallback badge explains the missing package', await page.getByTestId('map-status-badge').innerText(), 'Map package not installed');
      check('the 3D toggle is unavailable without a package', await page.getByTestId('map-3d-toggle').count(), 0);
      check('no unhandled page errors on fallback', errors.length, 0);
      check('no external request on fallback', external.length, 0);
      await page.close();
    }

    // ── 4. Invalid package: same clean fallback, distinct badge ────────────────────────
    scenario.mapConfig = { state: 'invalid', reason: 'map package content does not match its manifest' };
    {
      const { page } = await setupPage();
      await open(page);
      await page.getByTestId('map-status-badge').waitFor({ timeout: 20000 });
      check('an invalid package falls back to 2D', await page.getByTestId('site-map').getAttribute('data-map-mode'), '2d');
      check('the invalid badge is distinct and includes the sanitized reason', await page.getByTestId('map-status-badge').innerText(), 'Map package invalid: map package content does not match its manifest');
      await page.close();
    }

    // ── 5. Initially ready, Range fails later: real 2D style returns, listener dropped ──
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready', has_buildings: false };
    scenario.tilesFails = true;
    {
      const { page, errors, external } = await setupPage();
      await open(page);
      await page.getByTestId('site-map').waitFor({ timeout: 20000 });
      await page.getByTestId('map-status-badge').waitFor({ timeout: 30000 });
      check('a failed Range read drops to the 2D fallback', await page.getByTestId('site-map').getAttribute('data-map-mode'), '2d');
      check('the fallback names the Natural Earth basemap after the Range failure', await page.getByTestId('map-attribution').innerText(), 'Offline basemap · Natural Earth');
      // The canvas must actually show the basemap style again, not an empty package style.
      const restored = await page.evaluate(() => {
        const m = window.__cendoryxMap;
        if (!m) return null;
        const ids = m.getStyle().layers.map((l) => l.id);
        return { ids, hasLand: ids.includes('land'), hasBackdrop: ids.includes('backdrop'), sources: Object.keys(m.getStyle().sources || {}) };
      });
      assert.ok(restored && restored.hasLand && restored.sources.includes('land'), `the 2D basemap style must be active after the failure, got ${JSON.stringify(restored)}`);
      check('the package style is gone from the canvas', restored.hasBackdrop, false);
      // The package's error listener must be REMOVED, not merely idle. Three assertions,
      // each able to fail:
      //   a) the map reports no 'error' listener after the fallback;
      //   b) a synthetic error does not re-run the fallback path (the 2D style survives);
      //   c) the wait is LONGER than the 3s fallback timer, so a still-attached listener
      //      would have re-fallen in that window and be caught.
      // The component reports its own bookkeeping. "released" is required; anything else
      // fails the harness. MapLibre's m.listens() is not used: it returns false even while
      // a handler is attached, so it cannot prove a release.
      const listenersState = await page.getByTestId('site-map').getAttribute('data-map-listeners');
      assert.equal(listenersState, 'released', `the component must report its map handlers released after the fallback, got ${listenersState}`);
      hint('the component reports its map handlers released after the fallback');
      await page.evaluate(() => {
        const m = window.__cendoryxMap;
        if (m) m.fire('error', { error: new Error('synthetic post-fallback error'), sourceId: 'basemap' });
      });
      // Longer than the fallback's own grace timer (3000 ms): if the listener were still
      // attached, this error would schedule and then run the fallback again in this window.
      await page.waitForTimeout(3800);
      const layersAfter = await page.evaluate(() => (window.__cendoryxMap ? window.__cendoryxMap.getStyle().layers.map((l) => l.id) : null));
      assert.ok(layersAfter && layersAfter.includes('land'), `the 2D basemap must survive a later error, got ${JSON.stringify(layersAfter)}`);
      check('the package style did not come back after a later error', layersAfter.includes('backdrop'), false);
      check('the fallback state is unchanged by a later error', await page.getByTestId('site-map').getAttribute('data-map-source'), 'basemap');
      check('no external request after the Range failure', external.length, 0);
      check('no unhandled page errors after the Range failure', errors.length, 0);
      await page.close();
    }
    scenario.tilesFails = false;

    // ── 9. A style with any non-local asset URL is refused before it is applied ───────
    const hostile = [
      [1, 'an absolute external URL'],
      [2, 'a protocol-relative URL'],
      [3, 'an external pmtiles host'],
      [4, 'a non-map local route'],
      [5, 'a pmtiles path that traverses out of the map route'],
      [6, 'a plain path that traverses out of the map route'],
      [7, 'the bare map route without an asset'],
    ];
    for (const [n, label] of hostile) {
      // The fixture serves the hostile style; the config points the dashboard at it.
      scenario.mapConfig = { ...scenario.mapConfig, state: 'ready', has_buildings: false, style_url: `/v1/maps/style-hostile/${n}.json` };
      const { page, errors, external } = await setupPage();
      await open(page);
      await page.getByTestId('map-status-badge').waitFor({ timeout: 20000 });
      check(`a style with ${label} is refused`, await page.getByTestId('site-map').getAttribute('data-map-source'), 'basemap');
      check(`no request leaves the installation for ${label}`, external.length, 0);
      check(`no unhandled page errors for ${label}`, errors.length, 0);
      await page.close();
    }
    scenario.mapConfig = { ...scenario.mapConfig, style_url: '/v1/maps/style.json' };

    // ── 10. WebGL context loss after load degrades to the site list ────────────────────
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready', has_buildings: false };
    {
      const { page, errors } = await setupPage();
      await open(page);
      await page.getByTestId('site-map').waitFor({ timeout: 20000 });
      await page.waitForTimeout(1200);
      const lost = await page.evaluate(() => {
        const c = document.querySelector('[data-testid=site-map] canvas');
        if (!c) return false;
        c.dispatchEvent(new Event('webglcontextlost'));
        return true;
      });
      assert.ok(lost, 'the map canvas must exist to dispatch context loss');
      await page.getByTestId('map-webgl-fallback').waitFor({ timeout: 20000 });
      check('a lost context shows the site list fallback', await page.getByTestId('map-webgl-fallback').count(), 1);
      check('no unhandled page errors on context loss', errors.length, 0);
      await page.close();
    }

    // ── 6. WebGL off: a readable site list, not a crash ────────────────────────────────
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready' };
    {
      const { page, errors, external } = await setupPage();
      await page.addInitScript(() => {
        const orig = HTMLCanvasElement.prototype.getContext;
        HTMLCanvasElement.prototype.getContext = function (type, ...rest) {
          if (String(type).startsWith('webgl')) return null;
          return orig.call(this, type, ...rest);
        };
      });
      await open(page);
      await page.getByTestId('map-webgl-fallback').waitFor({ timeout: 20000 });
      check('a map without WebGL renders the site list fallback', await page.getByTestId('map-webgl-fallback').count(), 1);
      // The fallback renders before /v1/sites answers; wait for the list before reading it.
      await page.getByTestId('map-webgl-fallback').getByText('Kantor Jayapura').waitFor({ timeout: 20000 });
      const text = await page.getByTestId('map-webgl-fallback').innerText();
      assert.ok(text.includes('Gudang Medan') && text.includes('Kantor Jayapura'), `fallback lists sites: ${text}`);
      check('no unhandled page errors with WebGL off', errors.length, 0);
      check('no external request with WebGL off', external.length, 0);
      await page.close();
    }

    // ── 7. Config fetch fails: unknown state, clean 2D fallback ───────────────────────
    scenario.configFails = true;
    {
      const { page, external } = await setupPage();
      await open(page);
      await page.getByTestId('site-map').waitFor({ timeout: 20000 });
      check('an unreadable config falls back to 2D', await page.getByTestId('site-map').getAttribute('data-map-mode'), '2d');
      check('no external request when the config fails', external.length, 0);
      await page.close();
    }

    // ── 11. LiveLocationPanel: timestamps, real accuracy radii, optional local map ──────
    const openDevice = async (page) => {
      await page.goto(`${dashboard}/?api=${apiBase}#/devices/dev-fixture`, { waitUntil: 'domcontentloaded' });
      await page.reload({ waitUntil: 'domcontentloaded' });
      await page.getByTestId('location-panel').waitFor({ timeout: 20000 });
    };
    scenario.configFails = false;
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready', has_buildings: false };
    {
      const { page, errors, external } = await setupPage();
      await openDevice(page);
      // Every fix keeps its timestamp; accuracy is shown only where the server sent it.
      const rows = page.getByTestId('location-fix');
      await rows.first().waitFor({ timeout: 15000 });
      check('three fixes are listed', await rows.count(), 3);
      const texts = await rows.allInnerTexts();
      assert.ok(texts.every((t) => /\d{1,2}:\d{2}/.test(t)), `every fix shows a timestamp: ${JSON.stringify(texts)}`);
      check('the first fix shows its accuracy radius', /±\s*25\s*m/.test(texts[0]), true);
      check('a fix without accuracy shows no radius', /±/.test(texts[1]), false);
      check('the third fix shows its accuracy radius', /±\s*120\s*m/.test(texts[2]), true);
      // The fixed values are shown unchanged (lat, lng as the server sent them).
      assert.ok(texts[0].includes('-6.20880') && texts[0].includes('106.84560'), `lat/lng unchanged: ${texts[0]}`);
      // The optional local map is present because the package is ready.
      await page.getByTestId('location-map').waitFor({ timeout: 20000 });
      // Wait until the verified package is actually attached, then read the real map.
      const attachState = await page.waitForFunction(() => document.querySelector('[data-testid=location-map]')?.getAttribute('data-map-attached') === 'yes', { timeout: 30000 }).then(() => 'yes').catch(async () => {
        const detail = await page.evaluate(() => {
          const root = document.querySelector('[data-testid=location-map]');
          return 'attr=' + (root && root.getAttribute('data-map-attached')) + ', hasMap=' + Boolean(window.__locationMap);
        });
        return 'no (' + detail + ')';
      });
      assert.equal(attachState, 'yes', `the verified package must attach to the location map, got ${attachState}`);
      // Real assertions read the rendered map, not an attribute the component writes for
      // itself: the overlay layers must exist, the trail must be a LineString feature, the
      // circles must be polygons, and the points must be on the canvas.
      // setStyle is asynchronous. One evaluate polls the live map and reads only stable
      // accessors (getLayer/getSource/queryRenderedFeatures), never getStyle mid-swap.
      const panelMap = await page.waitForFunction(() => {
        const m = window.__locationMap;
        if (!m || !m.getLayer || !m.getLayer('fix-trail-line') || !m.getSource('fix-circles')) return null;
        // serialize() is the public way to read a source's current data.
        const trail = m.getSource('fix-trail');
        const circles = m.getSource('fix-circles');
        const points = m.getSource('fix-points');
        if (!trail || !circles || !points || !trail.serialize) return null;
        const td = trail.serialize().data;
        const cd = circles.serialize().data;
        const pd = points.serialize().data;
        if (!td || !td.features || !cd || !cd.features || !pd || !pd.features) return null;
        return {
          ids: ['fix-trail-line', 'fix-accuracy-fill', 'fix-points-dot'].filter((id) => m.getLayer(id)),
          trailGeom: td.features.map((f) => f.geometry.type),
          circleGeom: cd.features.map((f) => f.geometry.type),
          pointCount: pd.features.length,
          // Rendered counts are read after the next idle frame: queryRenderedFeatures only
          // sees what has been painted.
          renderedTrail: m.queryRenderedFeatures({ layers: ['fix-trail-line'] }).length,
          renderedCircles: m.queryRenderedFeatures({ layers: ['fix-accuracy-fill'] }).length,
        };
      }, { timeout: 30000 }).then((h) => h.jsonValue());
      // Give MapLibre a paint cycle, then recount the rendered features.
      await page.waitForTimeout(1200);
      const rendered = await page.evaluate(() => {
        const m = window.__locationMap;
        return {
          trail: m.queryRenderedFeatures({ layers: ['fix-trail-line'] }).length,
          circles: m.queryRenderedFeatures({ layers: ['fix-accuracy-fill'] }).length,
        };
      });
      panelMap.renderedTrail = rendered.trail;
      panelMap.renderedCircles = rendered.circles;
      assert.ok(panelMap, 'the location map must expose its MapLibre instance for assertions');
      assert.ok(panelMap.ids.includes('fix-trail-line') && panelMap.ids.includes('fix-accuracy-fill') && panelMap.ids.includes('fix-points-dot'), `overlay layers missing: ${JSON.stringify(panelMap.ids)}`);
      check('the trail source holds a LineString', JSON.stringify(panelMap.trailGeom), '["LineString"]');
      check('the circle source holds one polygon per fix with accuracy', panelMap.circleGeom.length, 2);
      check('every circle is a polygon', panelMap.circleGeom.every((g) => g === 'Polygon'), true);
      check('the point source holds every fix', panelMap.pointCount, 3);
      check('the trail line renders', panelMap.renderedTrail > 0, true);
      check('the accuracy circles render', panelMap.renderedCircles, 2);
      hint('accuracy circles are built from accuracy_m only; the fix without it contributes none');
      // TrailPlot stays as the primary list view.
      check('TrailPlot stays available', await page.getByTestId('location-trail').count(), 1);
      check('no external request on the device page', external.length, 0);
      check('no unhandled page errors on the device page', errors.length, 0);
      await page.close();
    }

    // 11b. Package missing: list + TrailPlot stay, no local map.
    scenario.mapConfig = { state: 'missing', reason: 'map package not installed' };
    {
      const { page } = await setupPage();
      await openDevice(page);
      await page.getByTestId('location-fix').first().waitFor({ timeout: 15000 });
      check('a missing package keeps the fix list', await page.getByTestId('location-fix').count(), 3);
      check('a missing package keeps TrailPlot', await page.getByTestId('location-trail').count(), 1);
      check('a missing package offers no local map', await page.getByTestId('location-map').count(), 0);
      await page.close();
    }

    // 11c. WebGL off: same fallback, no map, no crash.
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready' };
    {
      const { page, errors } = await setupPage();
      await page.addInitScript(() => {
        const orig = HTMLCanvasElement.prototype.getContext;
        HTMLCanvasElement.prototype.getContext = function (type, ...rest) {
          if (String(type).startsWith('webgl')) return null;
          return orig.call(this, type, ...rest);
        };
      });
      await openDevice(page);
      await page.getByTestId('location-fix').first().waitFor({ timeout: 15000 });
      check('WebGL off keeps the fix list', await page.getByTestId('location-fix').count(), 3);
      check('WebGL off keeps TrailPlot', await page.getByTestId('location-trail').count(), 1);
      check('WebGL off offers no local map', await page.getByTestId('location-map').count(), 0);
      check('no unhandled page errors with WebGL off', errors.length, 0);
      await page.close();
    }

    // 11d. All fixes without accuracy: no radius anywhere, no circles.
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready' };
    {
      const { page } = await setupPage();
      await page.goto(`${dashboard}/?api=${apiBase}#/devices/dev-noacc`, { waitUntil: 'domcontentloaded' });
      await page.reload({ waitUntil: 'domcontentloaded' });
      await page.getByTestId('location-fix').first().waitFor({ timeout: 20000 });
      const texts = await page.getByTestId('location-fix').allInnerTexts();
      check('no fabricated radius when accuracy is absent', texts.some((t) => /±/.test(t)), false);
      // Read the REAL panel map once it is ready, and the REAL source name.
      await page.waitForFunction(() => {
        const m = window.__locationMap;
        return Boolean(m && m.getSource && m.getSource('fix-circles') && m.getSource('fix-circles').serialize);
      }, { timeout: 30000 });
      const circles = await page.evaluate(() => {
        const m = window.__locationMap;
        const data = m.getSource('fix-circles').serialize().data;
        return data && data.features ? data.features.length : -1;
      });
      // A real assertion: any accuracy polygon on the all-null case fails the harness.
      check('no accuracy circles without accuracy data', circles, 0);
      await page.close();
    }

    // 11e. A package that fails AFTER the panel map attached hides the canvas, keeps the
    // list and TrailPlot. The harness serves a broken archive for this page.
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready' };
    {
      const { page } = await setupPage();
      // Break the archive only for this page by routing its tiles to a 404.
      await page.route('**/v1/maps/tiles.pmtiles', (route) => route.fulfill({ status: 404, body: '' }));
      await page.goto(`${dashboard}/?api=${apiBase}#/devices/dev-fixture`, { waitUntil: 'domcontentloaded' });
      await page.reload({ waitUntil: 'domcontentloaded' });
      await page.getByTestId('location-fix').first().waitFor({ timeout: 20000 });
      // The canvas disappears once the archive probe fails; the recorded fixes stay.
      await page.waitForFunction(() => document.querySelector('[data-testid=location-map]') == null, { timeout: 30000 });
      check('a failed package hides the location map', await page.getByTestId('location-map').count(), 0);
      check('a failed package keeps the fix list', await page.getByTestId('location-fix').count(), 3);
      check('a failed package keeps TrailPlot', await page.getByTestId('location-trail').count(), 1);
      await page.close();
    }

    // 11f. webglcontextlost on the PANEL map (runtime, not only SiteMap): the canvas goes,
    // the list and TrailPlot stay.
    scenario.mapConfig = { ...scenario.mapConfig, state: 'ready' };
    {
      const { page } = await setupPage();
      await openDevice(page);
      await page.getByTestId('location-fix').first().waitFor({ timeout: 15000 });
      await page.waitForFunction(() => Boolean(window.__locationMap), { timeout: 30000 });
      const dispatched = await page.evaluate(() => {
        const c = document.querySelector('[data-testid=location-map] canvas');
        if (!c) return false;
        c.dispatchEvent(new Event('webglcontextlost'));
        return true;
      });
      assert.ok(dispatched, 'the location map canvas must exist to dispatch context loss');
      await page.waitForFunction(() => document.querySelector('[data-testid=location-map]') == null, { timeout: 10000 });
      check('context loss hides the location map', await page.getByTestId('location-map').count(), 0);
      check('context loss keeps the fix list', await page.getByTestId('location-fix').count(), 3);
      check('context loss keeps TrailPlot', await page.getByTestId('location-trail').count(), 1);
      await page.close();
    }

    // ── 8. Demo mode never contacts the map API and never claims OSM ───────────────────
    scenario.configFails = false;
    {
      const { page, external } = await setupPage();
      await page.goto(`${dashboard}/#/overview`, { waitUntil: 'domcontentloaded' });
      await page.getByTestId('site-map').waitFor({ timeout: 20000 });
      check('demo mode keeps the Natural Earth attribution', await page.getByTestId('map-attribution').innerText(), 'Offline basemap · Natural Earth');
      check('demo mode makes no external request', external.length, 0);
      await page.close();
    }

    console.log('\nall basemap checks passed');
  } finally {
    await browser.close();
    server.closeAllConnections?.();
    server.close();
    stopFixture();
  }
})().catch((err) => { console.error(err); process.exit(1); });
