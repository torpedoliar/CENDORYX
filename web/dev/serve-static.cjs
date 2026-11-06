#!/usr/bin/env node
// Tiny static file server for parity checks: `node dev/serve-static.cjs <dir> <port>`.
// Hash-routed SPAs need no fallback, so a plain file map is enough.
const http = require('http');
const fs = require('fs');
const path = require('path');

const dir = path.resolve(process.argv[2] || '.');
const port = Number(process.argv[3] || 8901);
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.png': 'image/png', '.woff2': 'font/woff2', '.json': 'application/json' };

http.createServer((req, res) => {
  let pathname = '/';
  try {
    pathname = decodeURIComponent(new URL(req.url, 'http://x').pathname);
  } catch { // malformed request line (e.g. "//") — serve 404, never crash the server
    res.writeHead(404).end('bad request');
    return;
  }
  const rel = pathname.replace(/^\/+/, '');
  const file = path.join(dir, rel || 'index.html');
  if (!file.startsWith(dir) || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
    res.writeHead(404).end('not found');
    return;
  }
  res.writeHead(200, { 'content-type': types[path.extname(file)] || 'application/octet-stream' });
  fs.createReadStream(file).pipe(res);
}).listen(port, '127.0.0.1', () => console.log(`serving ${dir} on http://127.0.0.1:${port}`));
