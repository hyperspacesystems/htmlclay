'use strict';

// The server decides whether a file is a page or an attachment, and a file can get another node
// there. Catches: a page sent in the form of an attachment, which leaves unreadable text online,
// and a file moved to the trash because the node it had before is gone.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { startService } = require('./harness.cjs');
const { call, SKIP, FAKE, KEY, wait, until, recordingGo } = require('./sync-fixture.cjs');

const ROOT_ID = 'c1c2c3c4c5c6c7c8';

async function synced(t, nodes) {
  const { startFakeSyncHttp } = require(FAKE);
  const fake = await startFakeSyncHttp({
    nodes,
    key: KEY,
    actor: { id: 7, username: 'studio', person: { id: 7, name: 'Studio' } },
    accounts: [{ id: 7, kind: 'team', username: 'studio', displayName: 'Studio', role: 'owner', syncBase: '/_/sync', lifecycle: 'active', sync: { enabled: true, reason: null } }],
  });
  t.after(() => fake.close());
  const roots = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-kind-')));
  t.after(() => fs.rmSync(roots, { recursive: true, force: true }));
  const folder = path.join(roots, 'studio');
  fs.mkdirSync(folder);
  const go = await recordingGo(t, folder);
  const s = await startService(t, { go: go.url, roots: [{ id: ROOT_ID, path: folder, url: 'http://studio.htmlclay.localhost:1/' }] });
  const session = { id: 's1', rootId: ROOT_ID, accountId: 7, kind: 'team', cached: { username: 'studio', displayName: 'Studio', role: 'owner' }, paused: null, legacyMetaDir: null, enabled: true };
  const settle = () => call(s, 'POST', '/sync/v1/idle', { body: { timeoutMs: 20000 } });
  const stop = async () => {
    s.send({ sync: { v: 1, key: null } });
    await s.line('SYNC KEY CLEARED');
  };
  const start = async () => {
    s.send({ sync: { v: 1, key: KEY, serverUrl: fake.url } });
    await s.line('SYNC KEY HELD');
    const answer = await call(s, 'POST', '/sync/v1/configure', { body: { deviceId: 'device-1', paused: false, sessions: [session], roots: [{ id: ROOT_ID, path: folder }] } });
    assert.deepEqual(answer.body, { ok: true, running: ['s1'] });
    // Only a live session acts on one message; before that a full pass compares everything.
    await until('a live session', async () => (await call(s, 'POST', '/sync/v1/status', { body: {} })).body.sessions[0]?.status === 'idle');
    await settle();
  };
  await start();
  return { fake, server: fake.server, file: (name) => path.join(folder, name), settle, stop, start };
}

const textOf = (server, id) => server.nodes.get(id).content.toString('utf8');

test('an attachment that became a page online is sent as a page', { skip: SKIP }, async (t) => {
  const { server, file, stop, start } = await synced(t, [{ id: 1, type: 'upload', name: 'report.hyperclay', parentId: 0, content: '<p>one</p>' }]);
  await until('the download', () => fs.existsSync(file('report.hyperclay')));
  await stop();
  server.nodes.get(1).type = 'site';
  fs.writeFileSync(file('report.hyperclay'), '<p>edited here</p>');
  await start();
  await until('the edit online', () => textOf(server, 1) !== '<p>one</p>');
  assert.equal(textOf(server, 1), '<p>edited here</p>');
});

test('a file with capitals in its ending is sent as an attachment', { skip: SKIP }, async (t) => {
  const { server, file, stop, start } = await synced(t, []);
  await stop();
  fs.writeFileSync(file('REPORT.HTML'), '<p>from an old program</p>');
  await start();
  await until('the file online', () => server.nodes.size > 0);
  const [node] = server.nodes.values();
  assert.deepEqual([node.name, node.type, node.content.toString('utf8')], ['REPORT.HTML', 'upload', '<p>from an old program</p>']);
});

test('a file deleted and made again online stays on this computer', { skip: SKIP }, async (t) => {
  const { fake, server, file, settle, stop, start } = await synced(t, [{ id: 1, type: 'upload', name: 'notes.hyperclay', parentId: 0, content: '<p>same</p>' }]);
  await until('the download', () => fs.existsSync(file('notes.hyperclay')));
  await server.deleteNode(null, 1);
  const { id } = await server.createNode(null, { type: 'site', name: 'notes.hyperclay', parentId: 0, content: '<p>same</p>' });
  fake.push({ type: 'node-saved', nodeId: id, nodeType: 'site' });
  await wait(500);
  await settle();
  fake.push({ type: 'node-deleted', nodeId: 1, nodeType: 'upload' });
  await wait(500);
  await settle();
  assert.equal(fs.readFileSync(file('notes.hyperclay'), 'utf8'), '<p>same</p>');
  await stop();
  await start();
  assert.deepEqual([...server.nodes.keys()], [id], 'the page is still online');
  assert.equal(fs.existsSync(file('notes.hyperclay')), true);
});
