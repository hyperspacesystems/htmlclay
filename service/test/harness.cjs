'use strict';

// Starts the service as Go does (READY, then an attach line naming a stub Go)
// and calls its listener with the bearer.

const http = require('node:http');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { randomBytes } = require('node:crypto');

const MAIN = path.join(__dirname, '..', 'main.cjs');
const GO_EPOCH = 'a1b2c3d4e5f60718';

function stubGo(t) {
  const server = http.createServer((req, res) => {
    if (req.url.startsWith('/v1/events')) {
      res.writeHead(200, { 'content-type': 'application/x-ndjson' });
      res.flushHeaders();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(req.url.startsWith('/v1/unconfirmed') ? '{"documents":[]}' : '{}');
  });
  t.after(() => server.closeAllConnections() || server.close());
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(`http://127.0.0.1:${server.address().port}`)));
}

// Stands in for Go's folder watcher too: `folders` are the served folders by root id, listed on
// GET /v1/tree, and push(frame) is a change Go noticed in `notes`. `streams` are the open event
// streams and `looks` the bodies of POST /v1/look. restart() is Go starting again. `extra` are listed
// files that are not on disk, and restructure(request) makes a command's change.
async function watchingGo(t, folders) {
  const go = { folders, extra: [], streams: new Set(), looks: [] };
  let epoch = 'e0000001';
  let frames = [];
  const cursor = () => `${epoch}:${frames.length}`;
  const line = (frame) => `${JSON.stringify(frame)}\n`;
  const list = (dir, parent = '') => fs.readdirSync(path.join(dir, parent)).filter((name) => !name.startsWith('.')).flatMap((name) => {
    const rel = parent ? `${parent}/${name}` : name;
    const stat = fs.lstatSync(path.join(dir, rel));
    if (!stat.isDirectory()) return stat.isFile() ? [[rel, 'f', stat.size, Math.floor(stat.mtimeMs)]] : [];
    return [[rel, 'd', 0, Math.floor(stat.mtimeMs)], ...list(dir, rel)];
  });
  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url, 'http://go');
    if (url.pathname === '/v1/events') {
      const stream = { res, since: url.searchParams.get('since'), view: url.searchParams.get('view') };
      res.writeHead(200, { 'content-type': 'application/x-ndjson' });
      res.flushHeaders();
      const [from, seq] = (stream.since ?? cursor()).split(':');
      if (from !== epoch) res.write(line({ type: 'gap', cursor: cursor() }));
      else for (const frame of frames.slice(Number(seq))) res.write(line(frame));
      go.streams.add(stream);
      res.on('close', () => go.streams.delete(stream));
      return;
    }
    let body = '';
    for await (const chunk of req) body += chunk;
    let answer = {};
    if (url.pathname === '/v1/unconfirmed') answer = { documents: [] };
    if (url.pathname === '/v1/look') go.looks.push(JSON.parse(body));
    if (url.pathname === '/v1/restructure') {
      const request = JSON.parse(body);
      go.restructure(request);
      answer = { outcome: 'committed', completed: request.steps.length };
    }
    if (url.pathname === '/v1/tree') {
      const dir = go.folders[url.searchParams.get('root')];
      const missing = !fs.existsSync(dir);
      answer = { cursor: cursor(), missing, entries: missing ? [] : [...list(dir), ...go.extra] };
    }
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify(answer));
  });
  t.after(() => server.closeAllConnections() || server.close());
  go.push = (frame) => {
    const told = { type: 'change', root: 'notes', ...frame, cursor: `${epoch}:${frames.length + 1}` };
    frames.push(told);
    for (const { res } of go.streams) res.write(line(told));
  };
  go.gap = () => { for (const { res } of go.streams) res.write(line({ type: 'gap', cursor: cursor() })); };
  go.restart = () => {
    epoch = 'e0000002';
    frames = [];
    for (const { res } of go.streams) res.destroy();
  };
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  go.url = `http://127.0.0.1:${server.address().port}`;
  return go;
}

// A service's directory goes only once the service has exited: a service still
// writing there fails the removal, and a hook that throws skips every later one.
function removeAfterExit(t, child, dir) {
  const exited = new Promise((resolve) => child.once('exit', resolve));
  t.after(async () => {
    child.kill('SIGKILL');
    await exited;
    fs.rmSync(dir, { recursive: true, force: true });
  });
}

async function startService(t, { attach = true, go = null, roots = [], env = {}, dataDir = null } = {}) {
  const tmp = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-roots-')));
  const child = spawn(process.execPath, [MAIN, '--data-dir', dataDir ?? path.join(tmp, 'data')], { stdio: ['pipe', 'pipe', 'inherit'], env: { ...process.env, ...env } });
  removeAfterExit(t, child, tmp);
  let out = '';
  let buf = '';
  const lines = [];
  let cursor = 0;
  const listeners = new Set();
  child.stdout.on('data', (b) => {
    const chunk = String(b);
    out += chunk;
    buf += chunk;
    for (;;) {
      const nl = buf.indexOf('\n');
      if (nl === -1) break;
      lines.push(buf.slice(0, nl).replace(/\r$/, ''));
      buf = buf.slice(nl + 1);
    }
    for (const fn of [...listeners]) fn();
  });
  const line = (prefix) => new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      listeners.delete(look);
      reject(new Error(`no ${prefix} line; stdout ${JSON.stringify(out)}`));
    }, 20000);
    const look = () => {
      for (let i = cursor; i < lines.length; i++) {
        if (lines[i].startsWith(prefix)) {
          cursor = i + 1;
          clearTimeout(timer);
          listeners.delete(look);
          resolve(lines[i]);
          return;
        }
      }
    };
    listeners.add(look);
    look();
  });
  const secret = randomBytes(32).toString('hex');
  child.stdin.write(`${JSON.stringify({ v: 1, secret })}\n`);
  const ready = JSON.parse((await line('READY ')).slice('READY '.length));
  if (attach) {
    child.stdin.write(`${JSON.stringify({ host: { url: go || await stubGo(t), secret: randomBytes(32).toString('hex'), epoch: GO_EPOCH, roots } })}\n`);
    await line('ATTACHED');
  }
  const folder = (name) => {
    const dir = path.join(tmp, name);
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, 'index.html'), '<!DOCTYPE html><html><body><p>x</p></body></html>');
    return dir;
  };
  const send = (message) => child.stdin.write(`${JSON.stringify(message)}\n`);
  return { ready, secret, folder, tmp, send, line, output: () => out, child };
}

function call(s, method, pathname, { body, headers = {}, stream = false } = {}) {
  const url = new URL(s.ready.url);
  return new Promise((resolve, reject) => {
    const req = http.request({
      host: url.hostname, port: url.port, method, path: pathname,
      headers: { authorization: `Bearer ${s.secret}`, ...(body && { 'content-type': 'application/json' }), ...headers },
    }, (res) => {
      if (stream) {
        resolve(res);
        return;
      }
      let text = '';
      res.on('data', (b) => { text += b; });
      res.on('end', () => resolve({ status: res.statusCode, body: text ? JSON.parse(text) : null }));
    });
    req.on('error', reject);
    req.end(body ? JSON.stringify(body) : undefined);
  });
}

module.exports = { GO_EPOCH, stubGo, watchingGo, startService, removeAfterExit, call };
