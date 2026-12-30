'use strict';

// The dashboard's file list costs nothing while nothing changes, whatever the size of the folder.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { execFileSync } = require('node:child_process');
const { GO_EPOCH, startService, watchingGo, call } = require('./harness.cjs');

const FILES = 3000;
const SECONDS = 10;
const LIMIT = 2;
const DASHBOARD = 'http://htmlclay.localhost:1212';

function cpuSeconds(pid) {
  const clock = execFileSync('ps', ['-o', 'time=', '-p', String(pid)], { encoding: 'utf8' }).trim();
  return clock.split(':').reduce((sum, part) => sum * 60 + Number(part), 0);
}

const wait = (seconds) => new Promise((resolve) => setTimeout(resolve, seconds * 1000));

// Catches: the service watching or reading the listed files itself. With chokidar 3,000 files took 23% of a core, and
// 96% on a folder of a real size.
test('the file list costs under 2% of a core while nothing changes', { skip: process.platform !== 'darwin' && 'ps counts whole seconds elsewhere' }, async (t) => {
  const go = await watchingGo(t, {});
  const s = await startService(t, { go: go.url, env: { NODE_OPTIONS: `--require ${path.join(__dirname, 'no-fsevents.cjs')}` } });
  const dir = s.folder('notes');
  go.folders.notes = dir;
  for (let i = 0; i < FILES; i += 1) {
    const sub = path.join(dir, `d${i % 100}`);
    if (i < 100) fs.mkdirSync(sub);
    fs.writeFileSync(path.join(sub, `f${i}.html`), `<!DOCTYPE html><html><body><p>${i}</p></body></html>`);
  }
  await call(s, 'POST', '/v1/roots', { body: { add: [{ id: 'notes', path: dir, url: 'http://notes.htmlclay.localhost:1212' }] } });
  const headers = { 'x-trial-public-origin': DASHBOARD, 'x-trial-epoch': GO_EPOCH, 'x-trial-peer-epoch': s.ready.epoch };
  const dashboard = await call(s, 'GET', '/v1/shell/api/events', { headers, stream: true });
  dashboard.resume();
  const tree = await call(s, 'GET', '/v1/shell/api/roots/notes/tree', { headers });
  assert.equal(tree.body.entries.length, FILES + 101);

  await wait(5);
  const before = cpuSeconds(s.ready.pid);
  await wait(SECONDS);
  const percent = (cpuSeconds(s.ready.pid) - before) / SECONDS * 100;
  t.diagnostic(`${percent.toFixed(1)}% of a core`);
  assert.ok(percent < LIMIT, `the service used ${percent.toFixed(1)}% of a core while nothing changed`);
});
