'use strict';

// The dashboard's workspace API on the service (shell.cjs): Go forwards an
// admitted /api/ request to /v1/shell/api/... with the bearer, both epochs and the
// dashboard's origin; Local's own routes answer it from the roots Go sent.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { GO_EPOCH, startService, watchingGo, call } = require('./harness.cjs');

const DASHBOARD = 'http://htmlclay.localhost:1212';
const NOTES = 'http://notes.htmlclay.localhost:1212';
const MANIFEST = require('../../internal/dashboard/assets/local-app/manifest.json');

const shell = (s, pathname, { method = 'GET', origin = DASHBOARD, epoch = true, body } = {}) => call(s, method, `/v1/shell${pathname}`, {
  body,
  headers: {
    ...(origin && { 'x-trial-public-origin': origin }),
    ...(epoch && { 'x-trial-epoch': GO_EPOCH, 'x-trial-peer-epoch': s.ready.epoch }),
  },
});

async function until(read, ok, what) {
  const deadline = Date.now() + 10000;
  for (;;) {
    const value = await read();
    if (ok(value)) return value;
    if (Date.now() > deadline) assert.fail(`${what}: last answer ${JSON.stringify(value)}`);
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
}

async function servedNotes(t) {
  const go = await watchingGo(t, {});
  const s = await startService(t, { go: go.url });
  const dir = s.folder('notes');
  go.folders.notes = dir;
  fs.mkdirSync(path.join(dir, 'sub'));
  fs.writeFileSync(path.join(dir, 'sub', 'b.html'), '<!DOCTYPE html><html><body>b</body></html>');
  fs.mkdirSync(path.join(dir, '.trash'));
  fs.writeFileSync(path.join(dir, '.trash', 'old.html'), 'old');
  const added = await call(s, 'POST', '/v1/roots', { body: { add: [{ id: 'notes', path: dir, url: NOTES }] } });
  assert.deepEqual(added.body.added, ['notes']);
  return { s, dir, go };
}

// An open dashboard: `heard` is every event it got, and close() is its tab closing.
async function openDashboard(s) {
  const events = await call(s, 'GET', '/v1/shell/api/events', { stream: true, headers: {
    'x-trial-public-origin': DASHBOARD, 'x-trial-epoch': GO_EPOCH, 'x-trial-peer-epoch': s.ready.epoch,
  } });
  const heard = [];
  let text = '';
  events.on('data', (chunk) => {
    text += chunk;
    const lines = text.split('\n');
    text = lines.pop();
    for (const line of lines) if (line.startsWith('{')) heard.push(JSON.parse(line));
  });
  events.on('error', () => {});
  return { heard, close: () => events.destroy(), changed: () => heard.filter((event) => event.type === 'changed').flatMap((event) => event.paths) };
}

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const listed = async (s) => (await shell(s, '/api/roots/notes/tree')).body.entries;
// The streams that follow a list, which go on from its cursor.
const followed = (go) => [...go.streams].filter((stream) => stream.since);
const paths = (entries) => entries.map((entry) => entry.path);
const page = (dir, rel) => {
  const stat = fs.lstatSync(path.join(dir, rel));
  return { size: stat.size, mtime: Math.floor(stat.mtimeMs) };
};

test('bootstrap lists the roots Go sent, and the tree and list answer from the folder', async (t) => {
  const { s } = await servedNotes(t);
  const boot = await shell(s, '/api/bootstrap');
  assert.equal(boot.status, 200);
  assert.equal(boot.body.protocol, MANIFEST.protocol);
  assert.equal(boot.body.shellOrigin, DASHBOARD);
  assert.deepEqual(boot.body.account, { signedIn: false, username: null });
  assert.equal(boot.body.roots.length, 1);
  assert.deepEqual({ ...boot.body.roots[0], name: undefined }, { id: 'notes', name: undefined, kind: 'local', origin: NOTES, sync: 'off', teamName: null });

  const tree = await shell(s, '/api/roots/notes/tree');
  assert.equal(tree.status, 200);
  assert.deepEqual(tree.body.entries.map((entry) => entry.path), ['index.html', 'sub', 'sub/b.html']);
  const list = await shell(s, '/api/roots/notes/list');
  assert.deepEqual(list.body.items.map((entry) => entry.path), ['index.html', 'sub']);

  const document = await shell(s, '/api/roots/notes/document?path=sub%2Fb.html');
  assert.equal(document.status, 200);
  assert.match(document.body.frameUrl, /^http:\/\/notes\.htmlclay\.localhost:1212\/sub\/b\.html\?workspace-frame=\d+$/);
});

// Catches: a list that opens the pages in it, which fails on one that this user may not read, downloads one that is only
// online, and keeps a folder of any size busy.
test('a page that cannot be read is listed, with its size and its time', { skip: process.platform === 'win32' && 'needs permissions' }, async (t) => {
  const { s, dir } = await servedNotes(t);
  const at = new Date(1700000000500);
  fs.utimesSync(path.join(dir, 'sub', 'b.html'), at, at);
  fs.chmodSync(path.join(dir, 'sub', 'b.html'), 0);
  const entries = await listed(s);
  assert.deepEqual(entries.find((entry) => entry.path === 'sub/b.html'), {
    path: 'sub/b.html', kind: 'document', name: 'b.html', updatedAt: at.toISOString(), size: 42, etag: null, replication: 'local-only', nodeId: null,
  });
  assert.equal(entries.find((entry) => entry.path === 'sub').kind, 'folder');
});

// Catches: a change Go reports that never reaches the list or an open dashboard, a link that is listed, and a page that is
// not read again after an edit that Go has told of without its size.
test('the list follows what Go reports', async (t) => {
  const { s, go } = await servedNotes(t);
  const dashboard = await openDashboard(s);
  assert.deepEqual(paths(await listed(s)), ['index.html', 'sub', 'sub/b.html']);

  go.push({ event: 'addDir', rel: 'made', size: 0, mtime: 1700000000000 });
  go.push({ event: 'add', rel: 'made/new.html', size: 5, mtime: 1700000000000 });
  go.push({ event: 'add', rel: 'link.html', link: true });
  go.push({ event: 'add', rel: 'assets\\logo.html', size: 5, mtime: 1700000000000 });
  go.push({ event: 'change', rel: 'index.html', size: 7, mtime: 1700000000123 });
  go.push({ event: 'unlink', rel: 'sub/b.html' });
  go.push({ event: 'unlinkDir', rel: 'sub' });
  await until(() => dashboard.changed(), (names) => names.includes('sub'), 'the changes reach an open dashboard');
  assert.deepEqual([...new Set(dashboard.changed())].sort(), ['index.html', 'made', 'made/new.html', 'sub', 'sub/b.html']);
  const entries = await listed(s);
  assert.deepEqual(paths(entries), ['index.html', 'made', 'made/new.html']);
  assert.deepEqual([entries[0].size, entries[0].updatedAt], [7, new Date(1700000000123).toISOString()]);

  dashboard.heard.length = 0;
  go.push({ event: 'change', rel: 'index.html' });
  await until(() => dashboard.changed(), (names) => names.includes('index.html'), 'an edit without a size reaches the dashboard');
  assert.equal((await listed(s))[0].size, 7);
  go.push({ event: 'change', rel: 'index.html', link: true });
  await until(() => listed(s), (rows) => !paths(rows).includes('index.html'), 'a page that became a link leaves the list');

  go.extra = [['assets\\logo.html', 'f', 5, 1700000000000]];
  go.gap();
  await until(() => listed(s), (rows) => paths(rows).includes('sub'), 'the list is loaded again');
  assert.deepEqual(paths(await listed(s)), ['index.html', 'sub', 'sub/b.html'], 'a name with a backslash, which the dashboard cannot take, is left out');
  go.push({ event: 'add', rel: 'again/deep/page.html', size: 5, mtime: 1700000000000 });
  await until(() => listed(s), (rows) => paths(rows).join() === 'again,again/deep,again/deep/page.html,index.html,sub,sub/b.html', 'a folder that was made again is listed with its page');
});

// Catches: a list that stays as it was after Go lost changes, started again, or found the whole folder gone or back.
test('after a gap, a new Go, and a folder that leaves and returns, the list is right again', async (t) => {
  const { s, dir, go } = await servedNotes(t);
  const dashboard = await openDashboard(s);
  await listed(s);
  const shows = async (what, names, changed) => {
    await until(() => listed(s), (rows) => paths(rows).join() === names.join(), what);
    await until(() => dashboard.changed().sort(), (told) => told.join() === changed.join(), `${what}, and the dashboard hears which`);
    dashboard.heard.length = 0;
  };

  await until(() => followed(go), (open) => open.length > 0, 'the list follows Go');
  fs.writeFileSync(path.join(dir, 'lost.html'), 'lost');
  go.gap();
  await shows('a gap', ['index.html', 'lost.html', 'sub', 'sub/b.html'], ['lost.html']);

  fs.rmSync(path.join(dir, 'lost.html'));
  go.restart();
  await shows('a Go that started again', ['index.html', 'sub', 'sub/b.html'], ['lost.html']);

  fs.renameSync(dir, `${dir}-away`);
  go.push({ type: 'folder', present: false });
  await shows('a folder that is gone', [], ['index.html', 'sub', 'sub/b.html']);
  fs.renameSync(`${dir}-away`, dir);
  go.push({ type: 'folder', present: true });
  await shows('a folder that is back', ['index.html', 'sub', 'sub/b.html'], ['index.html', 'sub', 'sub/b.html']);
});

// Catches: Go checking for a dashboard nobody has open, or not checking for one that is; a folder on the screen Go is not
// told of; and a change that is lost while a dashboard opens or closes.
test('Go is told when a dashboard is open and which folder it shows', async (t) => {
  const { s, go } = await servedNotes(t);
  await listed(s);
  const views = () => followed(go).map((stream) => stream.view).join();
  await until(() => followed(go), (open) => open.length === 1, 'the list follows Go');
  assert.equal(views(), '');

  const dashboard = await openDashboard(s);
  go.push({ event: 'add', rel: 'first.html', size: 5, mtime: 1700000000000 });
  await until(views, (open) => open === 'notes', 'an open dashboard is a view of the folder');
  assert.equal((await shell(s, '/api/roots/notes/list?parent=sub')).status, 200);
  assert.equal((await shell(s, '/api/roots/notes/list')).status, 200);
  await until(() => go.looks, (looks) => looks.length === 2, 'both folders are looked at');
  assert.deepEqual(go.looks, [{ root: 'notes', folder: 'sub' }, { root: 'notes', folder: '' }]);

  dashboard.close();
  await until(views, (open) => open === '', 'the view ends with the dashboard');
  assert.equal(followed(go)[0].since, 'e0000001:1', 'the list goes on from the last frame it heard');
  go.push({ event: 'add', rel: 'second.html', size: 5, mtime: 1700000000000 });
  await until(() => listed(s), (rows) => paths(rows).join() === 'first.html,index.html,second.html,sub,sub/b.html', 'no change was lost');
});

// Catches: a dashboard that asks for its whole list again a second after each of its own commands, or whose new name shows
// only when Go has seen it.
test('a command shows at once, and Go seeing it later changes nothing', async (t) => {
  const { s, dir, go } = await servedNotes(t);
  const dashboard = await openDashboard(s);
  await listed(s);
  const command = (body) => shell(s, '/api/roots/notes/commands', { method: 'POST', body });
  go.restructure = ({ steps: [{ from, to }], kind }) => {
    if (kind === 'duplicate') fs.cpSync(path.join(dir, from), path.join(dir, to), { recursive: true });
    else fs.renameSync(path.join(dir, from), path.join(dir, to));
  };

  assert.equal((await command({ command: 'duplicate', path: 'sub', name: 'copy' })).status, 200);
  assert.deepEqual(paths(await listed(s)), ['copy', 'copy/b.html', 'index.html', 'sub', 'sub/b.html']);
  assert.equal((await command({ command: 'rename', path: 'sub', name: 'kept' })).status, 200);
  assert.deepEqual(paths(await listed(s)), ['copy', 'copy/b.html', 'index.html', 'kept', 'kept/b.html']);

  await wait(200);
  dashboard.heard.length = 0;
  for (const rel of ['sub/b.html', 'sub']) go.push({ event: rel === 'sub' ? 'unlinkDir' : 'unlink', rel });
  for (const rel of ['copy/b.html', 'kept/b.html']) go.push({ event: 'add', rel, ...page(dir, rel) });
  await wait(300);
  assert.deepEqual(dashboard.heard, []);
});

// Catches: an agent that changes one file after another in a large folder keeps this service and the browser busy making and
// reading the whole list.
test('a large list is asked for again less often than a small one', async (t) => {
  const { s, go } = await servedNotes(t);
  const dashboard = await openDashboard(s);
  go.extra = Array.from({ length: 60000 }, (_, i) => [`page-${i}.html`, 'f', 5, 1700000000000]);
  await listed(s);
  const start = Date.now();
  for (let i = 0; i < 20; i += 1) {
    go.push({ event: 'change', rel: 'index.html', size: i, mtime: 1700000000000 });
    await wait(50);
  }
  const told = dashboard.heard.length;
  const seconds = (Date.now() - start) / 1000;
  assert.ok(told >= 1 && told <= 2 * seconds + 2, `the dashboard was told ${told} times in ${seconds} seconds`);
  go.push({ event: 'add', rel: 'last.html', size: 5, mtime: 1700000000000 });
  await until(() => dashboard.changed(), (names) => names.includes('last.html'), 'the last change is told too');
});

test('a document opens: its consents read answers with no decisions, and a consent write stays refused', async (t) => {
  const { s, dir } = await servedNotes(t);
  const consents = await shell(s, '/api/roots/notes/consents?path=sub%2Fb.html');
  assert.equal(consents.status, 200, JSON.stringify(consents.body));
  assert.deepEqual(consents.body, { granted: [], denied: [] });
  assert.equal((await shell(s, '/api/roots/notes/consents?path=missing.html')).status, 404, 'a missing document');
  const before = fs.readdirSync(dir).sort();
  const write = await shell(s, '/api/roots/notes/consents', { method: 'POST', body: { path: 'sub/b.html', permission: 'camera', decision: 'grant' } });
  assert.equal(write.status, 501, 'a consent write is not switched on');
  assert.deepEqual(fs.readdirSync(dir).sort(), before, 'nothing was written');
});

test('commands not switched on answer 501, and a request must come through Go for the dashboard', async (t) => {
  const { s, dir } = await servedNotes(t);
  const before = fs.readdirSync(dir).sort();
  const unknown = await shell(s, '/api/roots/notes/commands', { method: 'POST', body: { command: 'auto-name', path: 'index.html' } });
  assert.equal(unknown.status, 501, 'a command not switched on');
  assert.equal((await shell(s, '/api/roots/notes/upload', { method: 'POST', body: {} })).status, 501, 'uploads are not switched on');
  assert.deepEqual(fs.readdirSync(dir).sort(), before, 'nothing was written');

  assert.equal((await shell(s, '/api/roots', { origin: null })).status, 400);
  assert.equal((await shell(s, '/api/roots', { epoch: false })).status, 409);
  assert.equal((await shell(s, '/api/roots')).status, 200);
  assert.equal((await shell(s, '/api/roots', { origin: 'http://evil.localhost:1212' })).status, 400);
  assert.equal((await call(s, 'GET', '/v1/shell/api/roots', { headers: { authorization: 'Bearer nope' } })).status, 401);
});

test('a root Go stops serving leaves the workspace', async (t) => {
  const { s, go } = await servedNotes(t);
  await listed(s);
  await until(() => followed(go), (open) => open.length === 1, 'the list follows Go');
  assert.equal((await shell(s, '/api/roots')).body.length, 1);
  await call(s, 'POST', '/v1/roots', { body: { remove: ['notes'] } });
  assert.deepEqual((await shell(s, '/api/roots')).body, []);
  assert.equal((await shell(s, '/api/roots/notes/tree')).status, 404);
  await until(() => followed(go), (open) => open.length === 0, 'nothing follows a folder that is not served');
});

test('a template preview comes through Go for the dashboard\'s cards', async (t) => {
  const { s } = await servedNotes(t);
  const preview = await call(s, 'GET', '/v1/shell/templates/kanban.svg', { stream: true, headers: {
    'x-trial-public-origin': DASHBOARD, 'x-trial-epoch': GO_EPOCH, 'x-trial-peer-epoch': s.ready.epoch,
  } });
  preview.resume();
  assert.equal(preview.statusCode, 200, 'the kanban preview');
  assert.equal(preview.headers['content-type'], 'image/svg+xml');
  assert.equal((await shell(s, '/templates/no-such-template.svg')).status, 404);
});
