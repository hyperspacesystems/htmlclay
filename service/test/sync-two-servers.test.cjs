'use strict';

// Account 5 of hyperclay.com and account 5 of a person's own server are two accounts.
// Go sends a folder's session only to the server it belongs to (cmd/htmlclay/sync.go);
// this is what the service does with one that arrives at the other server.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { startService } = require('./harness.cjs');
const { call, FAKE, KEY, wait, until, recordingGo } = require('./sync-fixture.cjs');

const ROOT_ID = 'a1a2a3a4a5a6a7a8';
const OTHER_KEY = `hcsk_${'7a'.repeat(32)}`;

const serverWith = (key, content) => require(FAKE).startFakeSyncHttp({
  nodes: [{ id: 1, type: 'site', name: 'index.html', parentId: 0, content }],
  key,
  actor: { id: 5, username: 'maya', person: { id: 5, name: 'Maya' } },
  accounts: [{ id: 5, kind: 'personal', username: 'maya', displayName: 'maya', role: 'owner', syncBase: '/_/sync', lifecycle: 'active', sync: { enabled: true, reason: null } }],
});

// A folder still starting when the person connects elsewhere must not go on with the other
// server's key: the network gate opens for the first server again the moment it is back.
test('a start cut short by a connect to another server never takes that server\'s key', async (t) => {
  const first = await serverWith(KEY, '<p>first</p>');
  const second = await serverWith(OTHER_KEY, '<p>second</p>');
  t.after(() => Promise.all([first.close(), second.close()]));
  const heard = [];
  let delay = 0;
  const slow = http.createServer(async (request, response) => {
    heard.push(request.headers['x-api-key']);
    if (delay && request.url.includes('/accounts')) await wait(delay);
    const target = new URL(first.url);
    const onward = http.request({ host: target.hostname, port: target.port, method: request.method, path: request.url, headers: request.headers }, (answer) => {
      response.writeHead(answer.statusCode, answer.headers);
      answer.pipe(response);
    });
    onward.on('error', () => response.destroy());
    response.on('close', () => onward.destroy());
    request.pipe(onward);
  });
  await new Promise((resolve) => { slow.listen(0, '127.0.0.1', resolve); });
  t.after(() => { slow.closeAllConnections(); slow.close(); });
  const slowUrl = `http://127.0.0.1:${slow.address().port}`;
  const top = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-sync-')));
  t.after(() => fs.rmSync(top, { recursive: true, force: true }));
  const folder = path.join(top, 'maya');
  fs.mkdirSync(folder);
  const go = await recordingGo(t, folder);
  const s = await startService(t, { go: go.url, roots: [{ id: ROOT_ID, path: folder, url: 'http://maya.htmlclay.localhost:1/' }] });
  const session = { id: 's1', rootId: ROOT_ID, accountId: 5, kind: 'personal', cached: { username: 'maya', displayName: 'maya', role: 'owner' }, paused: null, legacyMetaDir: null, enabled: true };
  const root = { id: ROOT_ID, path: folder };
  const configure = (server, sessions) => call(s, 'POST', '/sync/v1/configure', { body: { server, deviceId: 'device-1', paused: false, sessions, roots: [root] } }).then((r) => r.body);
  const hold = async (serverUrl, key) => {
    s.send({ sync: { v: 1, key, serverUrl } });
    await s.line('SYNC KEY HELD');
  };

  await hold(slowUrl, KEY);
  const bound = await call(s, 'POST', '/sync/v1/bind', { body: { server: slowUrl, deviceId: 'device-1', session, root, mode: 'empty' } });
  assert.equal(bound.body.ok, true, JSON.stringify(bound.body));
  await hold(second.url, OTHER_KEY);
  await hold(slowUrl, KEY);
  heard.length = 0;
  delay = 1000;
  const starting = configure(slowUrl, [session]);
  await until('the start to ask the first server', () => heard.length > 0);
  // The second server refuses the connect, so Go hands the first key over again.
  await hold(second.url, OTHER_KEY);
  await starting;
  await wait(1500);
  delay = 0;
  await hold(slowUrl, KEY);
  await configure(slowUrl, [session]);
  await wait(6000);
  assert.equal(heard.includes(OTHER_KEY), false, 'the first server was sent the second one\'s key');
  const status = await call(s, 'POST', '/sync/v1/status', { body: {} });
  assert.deepEqual(status.body.sessions.map((row) => [row.sessionId, row.paused]), [['s1', null]]);
});

test('a folder of one server never syncs with the same account number on another', async (t) => {
  const first = await serverWith(KEY, '<p>first</p>');
  const second = await serverWith(OTHER_KEY, '<p>second</p>');
  t.after(() => Promise.all([first.close(), second.close()]));
  const top = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-sync-')));
  t.after(() => fs.rmSync(top, { recursive: true, force: true }));
  const folder = path.join(top, 'maya');
  fs.mkdirSync(folder);
  const go = await recordingGo(t, folder);
  const s = await startService(t, { go: go.url, roots: [{ id: ROOT_ID, path: folder, url: 'http://maya.htmlclay.localhost:1/' }] });
  const page = path.join(folder, 'index.html');
  const read = () => fs.readFileSync(page, 'utf8');

  const session = { id: 's1', rootId: ROOT_ID, accountId: 5, kind: 'personal', cached: { username: 'maya', displayName: 'maya', role: 'owner' }, paused: null, legacyMetaDir: null, enabled: true };
  const root = { id: ROOT_ID, path: folder };
  const configure = (server) => call(s, 'POST', '/sync/v1/configure', { body: { ...(server ? { server } : {}), deviceId: 'device-1', paused: false, sessions: [session], roots: [root] } }).then((r) => r.body);
  const hold = async (serverUrl, key) => {
    s.send({ sync: { v: 1, key, serverUrl } });
    await s.line('SYNC KEY HELD');
  };

  await hold(first.url, KEY);
  const bound = await call(s, 'POST', '/sync/v1/bind', { body: { server: first.url, deviceId: 'device-1', session, root, mode: 'empty' } });
  assert.equal(bound.body.ok, true, JSON.stringify(bound.body));
  assert.equal(read(), '<p>first</p>');

  await hold(second.url, OTHER_KEY);
  await t.test('a state meant for the first server is refused while the second is held', async () => {
    assert.deepEqual(await configure(first.url), { ok: false, error: 'other-server' });
    assert.deepEqual((await call(s, 'POST', '/sync/v1/preview', { body: { server: first.url, accountId: 5 } })).body, { ok: false, error: 'other-server' });
    const again = await call(s, 'POST', '/sync/v1/bind', { body: { server: first.url, deviceId: 'device-1', session: { ...session, id: 's2' }, root, mode: 'existing' } });
    assert.deepEqual(again.body, { ok: false, error: 'other-server', resumable: false });
    assert.equal(second.requests.length, 0, 'the second server heard nothing');
    const status = await call(s, 'POST', '/sync/v1/status', { body: {} });
    assert.equal(status.body.server, second.url);
  });

  await t.test('the engine refuses the session too, by the server its records name', async () => {
    fs.writeFileSync(page, '<p>edited here</p>');
    await configure(second.url);
    await wait(1500);
    const asked = second.requests.filter((r) => /\/(nodes|stream)/.test(r.path));
    assert.deepEqual(asked, [], 'no file of the folder was asked about or sent');
    assert.equal(read(), '<p>edited here</p>');
  });

  await t.test('back on the first server the edit made meanwhile goes up', async () => {
    await hold(first.url, KEY);
    assert.deepEqual(await configure(first.url), { ok: true, running: ['s1'] });
    await until('the edit to reach the first server', () => first.requests.some((r) => r.method === 'PUT' && r.path.includes('/nodes/1/content')));
    assert.equal(read(), '<p>edited here</p>');
  });
});
