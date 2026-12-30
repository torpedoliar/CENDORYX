#!/usr/bin/env node
// Fake updater + License Server for the real-API e2e (dev/e2e-update-live.cjs).
// Server-side HTTP shape only: the updater endpoints are the ones in server/internal/updater/http.go
// (bearer token, /v1/health, /v1/history, /v1/preflight, /v1/old-backups, /v1/apply) and the
// License Server ones the MDM calls in server/internal/licenseserver/client.go
// (/v1/installations/releases, .../releases/{id}/download, .../update-reports, .../tasks/poll).
// Nothing is installed or restarted: a handed-over run just walks its plan and writes history.
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');

const json = (res, code, body) => { res.writeHead(code, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(body)); };
const readBody = (req) => new Promise((resolve) => { const b = []; req.on('data', (c) => b.push(c)); req.on('end', () => resolve(Buffer.concat(b))); });

/**
 * Starts both servers. opts: { updaterPort, lsPort, token, dir, version, log }
 * Returns control handles: setPlan, getHistory, getReports, close.
 */
function startUpdateFake(opts = {}) {
  const updaterPort = opts.updaterPort || 18981;
  const lsPort = opts.lsPort || 18982;
  const token = opts.token || 'lab-updater-token';
  const product = opts.product || 'cendoryx';
  const version = opts.version || '0.6.0';
  const dir = opts.dir || '';
  if (dir) fs.mkdirSync(dir, { recursive: true });
  const logFile = opts.log || (dir ? path.join(dir, 'events.log') : '');
  const log = (line) => { if (logFile) fs.appendFileSync(logFile, line + '\n'); };

  const state = {
    busy: false, seq: 0, history: [], reports: [], polls: 0,
    bundle: Buffer.from('lab-bundle'),
    releases: [],
    support: { name: 'PT Cendoryx Nusantara', phone: '+62 21 555 0101' },
    plan: { steps: ['verify', 'backup', 'install', 'migrate', 'check'], step_seconds: 0.3, outcome: 'succeeded' },
    disk: { ok: true, free_bytes: 12 * 2 ** 30, need_bytes: 2 * 2 ** 30, db_size_bytes: 123456 },
  };
  if (dir && fs.existsSync(path.join(dir, 'history.json'))) {
    try { state.history = JSON.parse(fs.readFileSync(path.join(dir, 'history.json'), 'utf8')); } catch { /* fresh */ }
  }
  const saveHistory = () => { if (dir) fs.writeFileSync(path.join(dir, 'history.json'), JSON.stringify(state.history, null, 2)); };

  function startRun(rec, plan) {
    const run = rec;
    const steps = plan.steps || ['verify', 'backup', 'install', 'migrate', 'check'];
    const stepMs = Math.max(50, Math.round((plan.step_seconds ?? 0.3) * 1000));
    let i = 0;
    const tick = () => {
      if (run.status !== 'running') return;
      if (i < steps.length) {
        const step = steps[i++];
        const now = new Date().toISOString();
        run.step = step; run.step_at = now;
        saveHistory();
        log(`updater ${run.id} step ${step}`);
        const failing = plan.outcome !== 'succeeded' && step === (plan.fail_at || 'migrate');
        if (failing) {
          setTimeout(() => {
            run.status = plan.outcome || 'rolled_back';
            run.finished_at = new Date().toISOString();
            run.error_message = plan.detail || 'migration failed';
            run.reason_code = plan.reason_code || 'migration_failed';
            run.recovered = plan.recovered === true;
            run.db_restored = plan.db_restored === true;
            run.migrations_applied = plan.migrations_applied === true;
            run.data_unchanged = plan.data_unchanged === true;
            state.busy = false;
            saveHistory();
            log(`updater ${run.id} finished ${run.status}`);
          }, stepMs);
          return;
        }
        setTimeout(tick, stepMs);
        return;
      }
      run.status = 'succeeded';
      run.finished_at = new Date().toISOString();
      run.migrations_applied = plan.migrations_applied === true;
      state.busy = false;
      saveHistory();
      log(`updater ${run.id} finished succeeded`);
    };
    setTimeout(tick, stepMs);
  }

  const auth = (req, res, next) => {
    const h = String(req.headers.authorization || '');
    if (h !== `Bearer ${token}`) return json(res, 401, { status: 'unauthenticated', reason: 'valid updater bearer token required' });
    next();
  };

  const updater = http.createServer(async (req, res) => {
    const u = new URL(req.url, 'http://127.0.0.1');
    const p = u.pathname;
    if (p === '/v1/health') return auth(req, res, () => json(res, 200, {
      status: 'ok', version, product, mode: 'native', busy: state.busy,
      rollback_available: false, rollback_to_version: '', history: state.history,
    }));
    if (p === '/v1/history') return auth(req, res, () => json(res, 200, { runs: state.history }));
    if (p === '/v1/preflight') {
      const n = Number(u.searchParams.get('bundle_bytes'));
      return auth(req, res, () => json(res, 200, Number.isFinite(n) && n > 0
        ? { ...state.disk, need_bytes: Math.max(state.disk.need_bytes, n), ok: state.disk.free_bytes >= Math.max(state.disk.need_bytes, n) }
        : { status: 'invalid_request', reason: 'bundle_bytes must be 1..1073741824' }));
    }
    if (p === '/v1/old-backups') return auth(req, res, () => json(res, 200, { deletable: [], kept: [], free_after_bytes: state.disk.free_bytes }));
    if (p === '/v1/old-backups/delete' && req.method === 'POST') {
      const raw = (await readBody(req)).toString('utf8');
      let names = []; try { names = JSON.parse(raw).names || []; } catch { /* bad body */ }
      return auth(req, res, () => json(res, 200, { results: names.map((name) => ({ name, deleted: true })) }));
    }
    if (p === '/v1/apply' && req.method === 'POST') {
      const raw = (await readBody(req)).toString('utf8');
      const field = (name) => { const m = new RegExp(`name="${name}"\\r\\n\\r\\n([^\\r\\n]*)`).exec(raw); return m ? m[1] : ''; };
      return auth(req, res, () => {
        if (state.busy) return json(res, 409, { status: 'failed', reason: 'another update is already running' });
        state.seq += 1;
        const rec = {
          id: `upd-${Date.now()}-${state.seq}`, product, from_version: field('current_version'), to_version: version,
          channel: 'stable', trigger: field('trigger') || 'manual', status: 'running', started_at: new Date().toISOString(),
          backup_file: 'pre-update-test.dump',
        };
        state.history.unshift(rec);
        state.busy = true;
        saveHistory();
        log(`updater apply trigger=${rec.trigger} from=${rec.from_version} bytes=${raw.length}`);
        const plan = { ...state.plan };
        json(res, 202, { status: 'running', run: rec });
        startRun(rec, plan);
      });
    }
    if (p === '/v1/rollback' && req.method === 'POST') return auth(req, res, () => json(res, 409, { status: 'failed', reason: 'nothing to roll back in the lab' }));
    // Test control (no auth: loopback only, never part of the real contract).
    if (p === '/__control/plan' && req.method === 'POST') {
      let body = {}; try { body = JSON.parse((await readBody(req)).toString('utf8')); } catch { /* bad */ }
      state.plan = { ...state.plan, ...body };
      return json(res, 200, state.plan);
    }
    if (p === '/__control/reset' && req.method === 'POST') {
      state.history = []; state.busy = false; state.reports = []; state.seq = 0; state.polls = 0;
      saveHistory();
      return json(res, 200, { ok: true });
    }
    if (p === '/__control/releases' && req.method === 'POST') {
      let body = {}; try { body = JSON.parse((await readBody(req)).toString('utf8')); } catch { /* bad */ }
      state.releases = body.releases || [];
      if (body.support) state.support = body.support;
      return json(res, 200, { ok: true, n: state.releases.length });
    }
    if (p === '/__control/bundle' && req.method === 'POST') {
      let body = {}; try { body = JSON.parse((await readBody(req)).toString('utf8')); } catch { /* bad */ }
      state.bundle = fs.readFileSync(body.path);
      return json(res, 200, { ok: true, bytes: state.bundle.length });
    }
    if (p === '/__control/state' && req.method === 'GET') {
      return json(res, 200, { history: state.history, busy: state.busy, reports: state.reports, polls: state.polls });
    }
    json(res, 404, { status: 'not_found', reason: 'no such updater route' });
  });

  const ls = http.createServer(async (req, res) => {
    const u = new URL(req.url, 'http://127.0.0.1');
    const p = u.pathname;
    const raw = await readBody(req);
    if (p === '/v1/installations/releases' && req.method === 'POST') {
      log('ls releases');
      return json(res, 200, {
        current_version: '0.5.0', term: 'annual', edition: 'enterprise', maintenance_until: '2027-12-31T00:00:00Z',
        releases: state.releases, support: state.support,
      });
    }
    const dl = /^\/v1\/installations\/releases\/([^/]+)\/download$/.exec(p);
    if (dl && req.method === 'POST') {
      log(`ls download ${decodeURIComponent(dl[1])}`);
      res.writeHead(200, { 'Content-Type': 'application/octet-stream' });
      return res.end(state.bundle);
    }
    if (p === '/v1/installations/update-reports' && req.method === 'POST') {
      let body = {}; try { body = JSON.parse(raw.toString('utf8')); } catch { /* bad body */ }
      state.reports.push(body);
      log(`ls report ${body.report_id || ''} kind=${body.kind || ''}`);
      if (!body.report_id) return json(res, 400, { status: 'invalid_request', reason: 'report_id required' });
      return json(res, 200, { status: 'ok', report_id: body.report_id });
    }
    if (p === '/v1/installations/tasks/poll' && req.method === 'POST') {
      state.polls += 1;
      return json(res, 200, { tasks: [], polled_at: new Date().toISOString() });
    }
    json(res, 404, { status: 'not_found', reason: 'no such license server route' });
  });

  const listen = (srv, port) => new Promise((resolve, reject) => { srv.once('error', reject); srv.listen(port, '127.0.0.1', resolve); });
  return Promise.all([listen(updater, updaterPort), listen(ls, lsPort)]).then(() => ({
    setPlan: (p) => { state.plan = { ...state.plan, ...p }; },
    setReleases: (r) => { state.releases = r; },
    setBundle: (b) => { state.bundle = b; },
    setDisk: (d) => { state.disk = { ...state.disk, ...d }; },
    getHistory: () => state.history,
    getReports: () => state.reports,
    getPolls: () => state.polls,
    getBusy: () => state.busy,
    state,
    close: () => new Promise((resolve) => { updater.close(() => ls.close(resolve)); }),
  }));
}

module.exports = { startUpdateFake };

if (require.main === module) {
  // Standalone: node dev/updatefake.cjs --updater=18981 --ls=18982 --token=... --dir=...
  const arg = (n, d) => { const a = process.argv.find((x) => x.startsWith(`--${n}=`)); return a ? a.slice(n.length + 3) : d; };
  startUpdateFake({ updaterPort: Number(arg('updater', 18981)), lsPort: Number(arg('ls', 18982)), token: arg('token', 'lab-updater-token'), dir: arg('dir', '') })
    .then((f) => {
      const rel = arg('releases', '');
      if (rel) f.setReleases(JSON.parse(fs.readFileSync(rel, 'utf8')));
      const bun = arg('bundle', '');
      if (bun) f.setBundle(fs.readFileSync(bun));
      return f;
    })
    .then(() => console.log('updatefake ready'))
    .catch((e) => { console.error(e); process.exit(1); });
}
