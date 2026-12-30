'use strict';

// Somebody serves a folder with sync on and has a client's server mounted in it, with sshfs for example. The
// connection drops, or HTML Clay starts before the server is mounted again, and an empty folder is left.
// Catches: sync takes every page in it for deleted and deletes them on hyperclay.com; or it fetches them all into
// the empty folder, under the place where the server comes back; or the folder stays left alone when it is back.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { startService } = require('./harness.cjs');
const { call, SKIP, FAKE, KEY, wait, until, recordingGo } = require('./sync-fixture.cjs');

const ROOT = 'd1d2d3d4d5d6d7d8';
// A delete is held for 3 seconds before it is sent.
const PAST_THE_HOLD = 5000;

test('a server mounted in a synced folder goes away', { skip: SKIP }, async (t) => {
  const { startFakeSyncHttp } = require(FAKE);
  const fake = await startFakeSyncHttp({
    nodes: [
      { id: 1, type: 'site', name: 'index.html', parentId: 0, content: '<p>home</p>' },
      { id: 2, type: 'folder', name: 'client', parentId: 0 },
      { id: 3, type: 'site', name: 'page.html', parentId: 2, content: '<p>one</p>' },
      { id: 4, type: 'folder', name: 'deep', parentId: 2 },
      { id: 5, type: 'upload', name: 'logo.png', parentId: 4, content: 'logo' },
    ],
    key: KEY,
    actor: { id: 5, username: 'maya', person: { id: 5, name: 'Maya' } },
    accounts: [{ id: 5, kind: 'personal', username: 'maya', displayName: 'Maya', role: 'owner', syncBase: '/_/sync', lifecycle: 'active', sync: { enabled: true, reason: null } }],
  });
  t.after(() => fake.close());
  const base = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-lost-disk-')));
  t.after(() => fs.rmSync(base, { recursive: true, force: true }));
  const folder = path.join(base, 'Maya');
  const client = path.join(folder, 'client');
  const server = path.join(base, 'server');
  fs.mkdirSync(client, { recursive: true });
  fs.writeFileSync(path.join(client, '.other-disk'), '');

  const go = await recordingGo(t, { [ROOT]: folder });
  const s = await startService(t, {
    go: go.url,
    roots: [{ id: ROOT, path: folder, url: 'http://maya.htmlclay.localhost:1/' }],
    env: { NODE_OPTIONS: `--require ${path.join(__dirname, 'other-disk.cjs')}` },
  });
  s.send({ sync: { v: 1, key: KEY, serverUrl: fake.url } });
  await s.line('SYNC KEY HELD');
  const session = { id: 's-maya', rootId: ROOT, accountId: 5, kind: 'personal', cached: { username: 'maya', displayName: 'Maya', role: 'owner' }, paused: null, legacyMetaDir: null, enabled: true };
  const configure = (paused) => call(s, 'POST', '/sync/v1/configure', { body: { deviceId: 'device-1', paused, sessions: [session], roots: [{ id: ROOT, path: folder }] } });
  const idle = () => call(s, 'POST', '/sync/v1/idle', { body: { timeoutMs: 20000 } });
  const inside = ['client/deep/logo.png', 'client/deep', 'client/page.html'];
  const sent = (from) => fake.requests.slice(from).filter((r) => !['GET', 'HEAD'].includes(r.method)).map((r) => `${r.method} ${r.path}`);
  const online = () => [2, 3, 4, 5].filter((id) => fake.server.get(id));
  const unmount = () => { fs.renameSync(client, server); fs.mkdirSync(client); };
  const mount = () => { fs.rmdirSync(client); fs.renameSync(server, client); };

  await configure(false);
  await until('the first download', () => fs.existsSync(path.join(client, 'deep', 'logo.png')) && fs.existsSync(path.join(client, 'page.html')));
  await idle();

  let mark = fake.requests.length;
  await t.test('while sync runs', async () => {
    unmount();
    go.tell(ROOT, inside.map((rel) => [rel.includes('.') ? 'unlink' : 'unlinkDir', rel]));
    await wait(PAST_THE_HOLD);
    await fake.server.putNodeContent(null, 3, '<p>edited online</p>');
    fake.push({ type: 'node-saved', nodeId: 3, nodeType: 'site' });
    await wait(1500);
    assert.deepEqual(sent(mark), []);
    assert.deepEqual(online(), [2, 3, 4, 5]);
    assert.deepEqual(fs.readdirSync(client), [], 'something was written where the server is mounted');
  });

  await t.test('and sync starts without it', async () => {
    await configure(true);
    await configure(false);
    await until('the stream to open again', () => fake.openStreams() === 1);
    await idle();
    await wait(PAST_THE_HOLD);
    assert.deepEqual(sent(mark), []);
    assert.deepEqual(online(), [2, 3, 4, 5]);
    assert.deepEqual(fs.readdirSync(client), [], 'something was written where the server is mounted');
  });

  await t.test('it is back', async () => {
    mount();
    go.tell(ROOT, [...inside].reverse().map((rel) => [rel.includes('.') ? 'add' : 'addDir', rel]));
    await until('the edit made online meanwhile', () => fs.readFileSync(path.join(client, 'page.html'), 'utf8') === '<p>edited online</p>');
    await idle();
    assert.deepEqual(online(), [2, 3, 4, 5]);
    mark = fake.requests.length;
    fs.rmSync(path.join(client, 'page.html'));
    go.tell(ROOT, [['unlink', 'client/page.html']]);
    await until('a page somebody deletes there to be deleted online', () => !fake.server.get(3));
    assert.deepEqual(online(), [2, 4, 5]);
  });

  s.send({ sync: { v: 1, key: null } });
  await s.line('SYNC KEY CLEARED');
});
