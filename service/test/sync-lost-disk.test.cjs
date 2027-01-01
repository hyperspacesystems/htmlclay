'use strict';

// Somebody serves a folder with sync on and has a client's server mounted in it, with sshfs for example, or a disk.
// The connection drops, another disk takes the place, or Hyperclay Desktop starts before the server is mounted again.
// Catches: what is missing is taken for deleted and deleted on hyperclay.com; or a page is put into the empty folder,
// under the place where the server comes back; or the folder stays left alone when it is back or given up; or a page that
// is not on it when it is back is deleted online, or put back, before the person has answered.

const { describe, test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { startService } = require('./harness.cjs');
const { call, FAKE, KEY, wait, until, recordingGo } = require('./sync-fixture.cjs');

const ROOT = 'd1d2d3d4d5d6d7d8';
// A delete is held for 3 seconds before it is sent.
const PAST_THE_HOLD = 5000;
// The watcher tells of a change a second later.
const HEARD_AFTER = 1000;
const EVERYTHING = ['1:index.html', '2:client', '3:page.html', '4:deep', '5:logo.png'];

const names = (dir, parent = '') => fs.readdirSync(path.join(dir, parent), { withFileTypes: true }).filter((e) => e.name !== '.other-disk')
  .flatMap((e) => [`${parent}${e.name}`, ...(e.isDirectory() ? names(dir, `${parent}${e.name}/`) : [])]);

// The folder Maya is synced, and the folder client in it, or in a folder in it, is on another disk.
async function mayasFolder(t, within = '', marker = '') {
  const { startFakeSyncHttp } = require(FAKE);
  const fake = await startFakeSyncHttp({
    nodes: [
      { id: 1, type: 'site', name: 'index.html', parentId: 0, content: '<p>home</p>' },
      ...(within ? [{ id: 6, type: 'folder', name: within, parentId: 0 }] : []),
      { id: 2, type: 'folder', name: 'client', parentId: within ? 6 : 0 },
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
  const client = path.join(folder, within, 'client');
  const server = path.join(base, 'server');
  fs.mkdirSync(client, { recursive: true });
  const onAnotherDisk = () => fs.writeFileSync(path.join(client, '.other-disk'), marker);
  onAnotherDisk();
  const go = await recordingGo(t, { [ROOT]: folder });

  let s;
  const session = { id: 's-maya', rootId: ROOT, accountId: 5, kind: 'personal', cached: { username: 'maya', displayName: 'Maya', role: 'owner' }, paused: null, legacyMetaDir: null, enabled: true };
  const configure = (paused) => call(s, 'POST', '/sync/v1/configure', { body: { deviceId: 'device-1', paused, sessions: [session], roots: [{ id: ROOT, path: folder }] } });
  const idle = () => call(s, 'POST', '/sync/v1/idle', { body: { timeoutMs: 20000 } });
  const start = async () => {
    s = await startService(t, {
      go: go.url,
      dataDir: path.join(base, 'data'),
      roots: [{ id: ROOT, path: folder, url: 'http://maya.htmlclay.localhost:1/' }],
      env: { NODE_OPTIONS: `--require ${path.join(__dirname, 'other-disk.cjs')}` },
    });
    s.send({ sync: { v: 1, key: KEY, serverUrl: fake.url } });
    await s.line('SYNC KEY HELD');
    await configure(false);
    await until('the stream to open', () => fake.openStreams() === 1);
    await idle();
  };
  const quit = async () => {
    const gone = new Promise((resolve) => s.child.once('exit', resolve));
    s.child.kill('SIGTERM');
    await gone;
    await until('the stream to close', () => fake.openStreams() === 0);
  };
  const pages = ['client/page.html', 'client/deep', 'client/deep/logo.png'].map((rel) => path.posix.join(within, rel));
  const tell = (event, rels) => go.tell(ROOT, rels.map((rel) => [rel.includes('.') ? event : `${event}Dir`, rel]));

  await start();
  await until('the first download', () => fs.existsSync(path.join(client, 'deep', 'logo.png')) && fs.existsSync(path.join(client, 'page.html')));
  await idle();
  // The first look after the download is the one that knows the pages and their disk.
  tell('add', pages);
  await wait(1500);
  await idle();
  const from = fake.requests.length;
  return {
    fake, folder, client, server, go, start, quit, idle, tell, onAnotherDisk,
    unmount() {
      fs.renameSync(client, server);
      fs.mkdirSync(client);
      setTimeout(() => tell('unlink', [...pages].reverse()), HEARD_AFTER);
    },
    mount() {
      fs.rmSync(client, { recursive: true });
      fs.renameSync(server, client);
      setTimeout(() => tell('add', pages), HEARD_AFTER);
    },
    async save(content) {
      await fake.server.putNodeContent(null, 3, content);
      fake.push({ type: 'node-saved', nodeId: 3, nodeType: 'site' });
    },
    held() {
      const reports = go.calls.filter((c) => c.path === '/v1/sync/report').flatMap((c) => c.body.sessions || []);
      return (reports.at(-1)?.removalsHeld || []);
    },
    async asked(reason) {
      await until(`the question about ${reason}`, () => this.held().some((held) => held.reason === reason));
      return this.held().find((held) => held.reason === reason);
    },
    answer: async (key, choice) => (await call(s, 'POST', '/sync/v1/removal', { body: { sessionId: session.id, key, choice } })).body,
    online: () => [...fake.server.nodes.values()].map((node) => `${node.id}:${node.name}`).sort(),
    deleted: () => fake.requests.slice(from).filter((request) => request.method === 'DELETE').map((request) => request.path),
    sent: () => fake.requests.slice(from).filter((request) => !['GET', 'HEAD'].includes(request.method)).map((request) => `${request.method} ${request.path}`),
    content: (rel) => fs.readFileSync(path.join(folder, rel), 'utf8'),
  };
}

describe('a server or a disk mounted in a synced folder', { concurrency: 4 }, () => {
  test('goes away while sync runs, is away when it starts, and comes back', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(PAST_THE_HOLD);
    await maya.save('<p>edited online</p>');
    await wait(1500);
    await maya.quit();
    await maya.start();
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.sent(), []);
    assert.deepEqual(names(maya.client), [], 'something was written where the server is mounted');

    maya.mount();
    await until('the edit made online meanwhile', () => maya.content('client/page.html') === '<p>edited online</p>');
    await maya.idle();
    assert.deepEqual(maya.online(), EVERYTHING);
    fs.rmSync(path.join(maya.client, 'page.html'));
    maya.tell('unlink', ['client/page.html']);
    await until('a page somebody deletes there to be deleted online', () => !maya.fake.server.get(3));
    assert.deepEqual(maya.online(), EVERYTHING.filter((node) => node !== '3:page.html'));
  });

  test('gets pages while it is away', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(PAST_THE_HOLD);
    const made = await maya.fake.server.createNode(null, { type: 'site', name: 'new.html', parentId: 2, content: '<p>made online</p>' });
    maya.fake.push({ type: 'node-saved', nodeId: made.id, nodeType: 'site' });
    await maya.fake.server.moveNode(null, 1, 2, null);
    maya.fake.push({ type: 'node-moved', nodeId: 1 });
    await wait(2500);
    assert.deepEqual(names(maya.client), [], 'a page was put where the server is mounted');
    fs.writeFileSync(path.join(maya.client, 'mine.html'), '<p>mine</p>');
    maya.tell('add', ['client/mine.html']);
    await wait(2500);
    await maya.idle();
    assert.deepEqual(maya.sent(), [], 'a page that the server will hide was sent');

    maya.mount();
    await until('what came online meanwhile', () => ['client/new.html', 'client/index.html'].every((rel) => fs.existsSync(path.join(maya.folder, rel))));
    await wait(PAST_THE_HOLD);
    await maya.idle();
    assert.deepEqual(maya.deleted(), []);
    assert.deepEqual(maya.online(), [...EVERYTHING, `${made.id}:new.html`].sort());
  });

  test('has another one in its place', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(PAST_THE_HOLD);
    maya.onAnotherDisk();
    maya.tell('add', ['client']);
    await wait(PAST_THE_HOLD);
    await maya.quit();
    fs.writeFileSync(path.join(maya.client, 'other.html'), '<p>other</p>');
    await maya.start();
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.sent(), []);

    fs.writeFileSync(path.join(maya.client, 'page.html'), '<p>one</p>');
    maya.tell('add', ['client/page.html']);
    await until('the rest to be fetched', () => fs.existsSync(path.join(maya.client, 'deep', 'logo.png')));
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.deleted(), []);
  });

  test('has another client in its place, within a second and with a page of the same name', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    maya.onAnotherDisk();
    fs.writeFileSync(path.join(maya.client, 'page.html'), '<p>client B</p>');
    fs.writeFileSync(path.join(maya.client, 'other.html'), '<p>client B</p>');
    maya.tell('add', ['client/page.html', 'client/other.html']);
    await wait(PAST_THE_HOLD + 2000);
    assert.deepEqual(maya.sent(), [], "a client's pages were changed online");
    assert.deepEqual(names(maya.client), ['other.html', 'page.html'], "a client's pages were written on the other's server");
  });

  test('is saved online as it goes and as it comes back', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(300);
    await maya.save('<p>two</p>');
    await wait(PAST_THE_HOLD + 2000);
    assert.deepEqual(names(maya.client), [], 'something was written where the server is mounted');
    await maya.fake.server.putNodeContent(null, 5, 'new logo');
    maya.fake.push({ type: 'node-saved', nodeId: 5, nodeType: 'upload' });
    await wait(1000);
    maya.mount();
    await maya.save('<p>three</p>');
    await until('what was saved online', () => maya.content('client/page.html') === '<p>three</p>' && maya.content('client/deep/logo.png') === 'new logo');
    assert.deepEqual(maya.online(), EVERYTHING);
  });

  test('is away while somebody deletes the folder it is in', async (t) => {
    const maya = await mayasFolder(t, 'work');
    maya.unmount();
    await wait(PAST_THE_HOLD);
    fs.rmSync(path.join(maya.folder, 'work'), { recursive: true });
    maya.tell('unlink', ['work/client', 'work']);
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.deleted(), [], 'what is still on the server was deleted online');
    await maya.quit();
    await maya.start();
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.deleted(), [], 'what is still on the server was deleted online after a start');
  });

  test('has other names for everything when the app starts', async (t) => {
    const maya = await mayasFolder(t);
    await maya.quit();
    fs.renameSync(path.join(maya.client, 'page.html'), path.join(maya.client, 'start.html'));
    fs.renameSync(path.join(maya.client, 'deep'), path.join(maya.client, 'images'));
    await maya.start();
    await until('the new names online', () => String(maya.online()) === '1:index.html,2:client,3:start.html,4:images,5:logo.png');
    await maya.save('<p>edited online</p>');
    await until('an edit made online', () => maya.content('client/start.html') === '<p>edited online</p>');
    assert.deepEqual(names(maya.client).sort(), ['images', 'images/logo.png', 'start.html']);
  });

  test('is edited online again and again while it is away', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(PAST_THE_HOLD);
    const reads = () => maya.fake.requests.filter((request) => request.method === 'GET').length;
    const before = reads();
    for (let i = 0; i < 5; i += 1) {
      await maya.save(`<p>${i}</p>`);
      await wait(800);
    }
    await wait(2000);
    assert.ok(reads() - before <= 5, `five edits made ${reads() - before} requests`);
  });

  test('is away while the synced folder is put back from a copy', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(PAST_THE_HOLD);
    await maya.quit();
    fs.renameSync(maya.folder, `${maya.folder} old`);
    fs.cpSync(`${maya.folder} old`, maya.folder, { recursive: true, preserveTimestamps: true });
    await maya.start();
    await wait(PAST_THE_HOLD);
    assert.deepEqual(names(maya.client), [], 'a page was put where the server is mounted');
    assert.deepEqual(maya.sent(), []);
    maya.mount();
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.online(), EVERYTHING);
  });

  test('has only folders on it when another one takes its place', async (t) => {
    const maya = await mayasFolder(t);
    fs.rmSync(path.join(maya.client, 'page.html'));
    fs.rmSync(path.join(maya.client, 'deep', 'logo.png'));
    maya.tell('unlink', ['client/page.html', 'client/deep/logo.png']);
    await until('the pages to be deleted online', () => String(maya.online()) === '1:index.html,2:client,4:deep');
    await maya.idle();
    fs.renameSync(maya.client, maya.server);
    fs.mkdirSync(path.join(maya.client, 'deep'), { recursive: true });
    maya.onAnotherDisk();
    fs.writeFileSync(path.join(maya.client, 'deep', 'private.html'), '<p>another client</p>');
    maya.tell('add', ['client/deep', 'client/deep/private.html']);
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.online(), ['1:index.html', '2:client', '4:deep'], 'a page of another client was sent');
  });

  test('is renamed online while it is away', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(PAST_THE_HOLD);
    await maya.fake.server.renameNode(null, 2, 'customer');
    maya.fake.push({ type: 'node-renamed', nodeId: 2, nodeType: 'folder' });
    await wait(2500);
    maya.mount();
    await wait(PAST_THE_HOLD + 3000);
    const paths = [...maya.fake.server.nodes.keys()].map((id) => maya.fake.server.relPathOf(id)).sort();
    assert.deepEqual(paths, ['customer', 'customer/deep', 'customer/deep/logo.png', 'customer/page.html', 'index.html'], 'it is there twice');
  });

  test('is given up for a normal folder that lacks one of the pages', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(PAST_THE_HOLD);
    fs.writeFileSync(path.join(maya.client, 'page.html'), '<p>one</p>');
    maya.tell('add', ['client/page.html']);
    await until('the one that was left out', () => fs.existsSync(path.join(maya.client, 'deep', 'logo.png')));
    await maya.idle();
    fs.writeFileSync(path.join(maya.client, 'page.html'), '<p>edited here</p>');
    maya.tell('change', ['client/page.html']);
    await until('an edit to go online', () => String(maya.fake.server.get(3).content) === '<p>edited here</p>');
    fs.rmSync(path.join(maya.client, 'page.html'));
    maya.tell('unlink', ['client/page.html']);
    await until('a deleted page to be deleted online', () => !maya.fake.server.get(3));
    assert.deepEqual(maya.online(), EVERYTHING.filter((node) => node !== '3:page.html'));
  });

  test('goes away while sync compares at its start', async (t) => {
    const maya = await mayasFolder(t);
    await maya.quit();
    await maya.fake.server.putNodeContent(null, 1, '<p>edited online while the app was off</p>');
    const answer = maya.fake.server.getNodeContent.bind(maya.fake.server);
    let dropped = false;
    maya.fake.server.getNodeContent = async (connection, id) => {
      if (id === 1 && !dropped) {
        dropped = true;
        maya.unmount();
      }
      return answer(connection, id);
    };
    await maya.start();
    await wait(PAST_THE_HOLD);
    assert.ok(dropped);
    assert.deepEqual(maya.deleted(), []);
    assert.deepEqual(maya.online(), EVERYTHING);
  });

  test('is back without some pages, and the person says that they are deleted', async (t) => {
    const maya = await mayasFolder(t);
    await maya.quit();
    fs.rmSync(path.join(maya.client, 'deep'), { recursive: true });
    await maya.start();
    const { key, ...held } = await maya.asked('disk');
    assert.deepEqual(held, { reason: 'disk', folder: 'client', files: 1, replaced: false });
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.online(), EVERYTHING, 'a page was deleted online before the answer');
    assert.deepEqual(names(maya.client), ['page.html'], 'a page was put back before the answer');
    await maya.save('<p>edited online</p>');
    await until('an edit of another page there', () => maya.content('client/page.html') === '<p>edited online</p>');

    await maya.quit();
    await maya.start();
    assert.equal((await maya.asked('disk')).key, key, 'the question is another one after a start');
    assert.deepEqual(await maya.answer('000000000000', 'delete'), { ok: false, error: 'no-removal' });
    assert.deepEqual(maya.online(), EVERYTHING);
    assert.deepEqual(await maya.answer(key, 'delete'), { ok: true });
    assert.deepEqual(maya.online(), ['1:index.html', '2:client', '3:page.html']);
    await until('the question to go', () => maya.held().length === 0);
  });

  test('is back without some pages, and the person wants them back', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    await wait(PAST_THE_HOLD);
    fs.rmSync(path.join(maya.server, 'page.html'));
    maya.mount();
    const { key } = await maya.asked('disk');
    const answered = Date.now();
    assert.deepEqual(await maya.answer(key, 'restore'), { ok: true });
    await until('the page', () => fs.existsSync(path.join(maya.client, 'page.html')));
    assert.ok(Date.now() - answered < 5000, `it took ${Date.now() - answered} ms`);
    await until('the question to go', () => maya.held().length === 0);
    assert.deepEqual(maya.online(), EVERYTHING);
  });

  test('is given up from the dashboard, but not while another one is there', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    const away = await maya.asked('away');
    assert.deepEqual([away.folder, away.files, away.replaced], ['client', 2, false]);
    fs.writeFileSync(path.join(maya.client, 'other.html'), '<p>another client</p>');
    assert.deepEqual(await maya.answer(away.key, 'delete'), { ok: false, error: 'no-removal' });
    assert.deepEqual(maya.sent(), []);
    fs.rmSync(path.join(maya.client, 'other.html'));
    await maya.save('<p>edited online</p>');

    assert.deepEqual(await maya.answer(away.key, 'delete'), { ok: true });
    await until('the page edited online meanwhile to come back', () => fs.existsSync(path.join(maya.client, 'page.html')));
    assert.deepEqual(maya.online(), ['1:index.html', '2:client', '3:page.html']);
    fs.writeFileSync(path.join(maya.client, 'mine.html'), '<p>mine</p>');
    maya.tell('add', ['client/mine.html']);
    await until('a new page in the folder to go online', () => maya.online().some((node) => node.endsWith(':mine.html')));
    assert.deepEqual(maya.held(), []);
  });

  for (const choice of ['delete', 'restore']) test(`is back without a page, and the folder of the page is renamed before the answer ${choice}`, async (t) => {
    const maya = await mayasFolder(t);
    await maya.quit();
    fs.rmSync(path.join(maya.client, 'deep', 'logo.png'));
    await maya.start();
    const { key } = await maya.asked('disk');
    fs.renameSync(path.join(maya.client, 'deep'), path.join(maya.client, 'images'));
    maya.tell('unlink', ['client/deep']);
    maya.tell('add', ['client/images']);
    await until('the new name online', () => maya.online().includes('4:images'));
    await wait(PAST_THE_HOLD + 2000);
    assert.ok(maya.online().includes('5:logo.png'), 'the missing page was deleted online without an answer');
    assert.equal(maya.held()[0]?.key, key, 'the question is gone');
    assert.deepEqual(await maya.answer(key, choice), { ok: true });
    if (choice === 'restore') await until('the page', () => fs.existsSync(path.join(maya.client, 'images', 'logo.png')));
    await wait(PAST_THE_HOLD);
    assert.equal(maya.online().includes('5:logo.png'), choice === 'restore');
    assert.ok(maya.online().includes('4:images'));
  });

  test('is given up after a teammate renamed a folder on it and added a page', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    const { key } = await maya.asked('away');
    await maya.fake.server.renameNode(null, 4, 'archive');
    await maya.fake.server.createNode(null, { type: 'site', name: 'plan.html', parentId: 4, content: '<p>plan</p>' });
    maya.fake.push({ type: 'node-renamed', nodeId: 4, nodeType: 'folder' });
    assert.deepEqual(await maya.answer(key, 'delete'), { ok: true });
    await until('the folder under its new name', () => fs.existsSync(path.join(maya.client, 'archive', 'plan.html')));
    await wait(PAST_THE_HOLD);
    assert.ok(maya.online().includes('4:archive'), "the teammate's folder was deleted online");
    assert.ok(maya.online().some((node) => node.endsWith(':plan.html')), "the teammate's page was deleted online");
    assert.ok(!maya.online().includes('3:page.html'));
  });

  test('is given up while a teammate adds a page', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    const { key } = await maya.asked('away');
    const { server } = maya.fake;
    const list = server.inventory.bind(server);
    let added = false;
    // Right after the list that sync judges by. As on hyperclay.com, a new page changes the version of its folder.
    server.inventory = () => {
      const listed = list();
      if (!added) {
        added = true;
        setImmediate(async () => {
          await server.createNode(null, { type: 'site', name: 'plan.html', parentId: 4, content: '<p>plan</p>' });
          server.get(4).version += 1;
        });
      }
      return listed;
    };
    assert.deepEqual(await maya.answer(key, 'delete'), { ok: true });
    await until('the new page here', () => fs.existsSync(path.join(maya.client, 'deep', 'plan.html')));
    assert.ok(added && maya.online().some((node) => node.endsWith(':plan.html')), "the teammate's page was deleted online");
    assert.ok(!maya.online().includes('3:page.html'), 'one page that stays ended the rest');
  });

  test('is given up, and the connection fails halfway', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    const { key } = await maya.asked('away');
    const { server } = maya.fake;
    const remove = server.deleteNode.bind(server);
    let failed = false;
    server.deleteNode = async (connection, id, options) => {
      if (Number(id) === 3 && !failed) {
        failed = true;
        throw Object.assign(new Error('out of order'), { statusCode: 500 });
      }
      return remove(connection, id, options);
    };
    const first = await maya.answer(key, 'delete').catch(() => ({ ok: false }));
    await until('a question about the rest', () => maya.held().some((held) => held.key !== key && held.files === 1));
    assert.ok(failed && first?.ok !== true, 'it said that all is deleted');
    assert.deepEqual(await maya.answer(maya.held()[0].key, 'delete'), { ok: true });
    assert.deepEqual(maya.online(), ['1:index.html', '2:client']);
  });

  test('is back without a page, and the app stops before the page that was asked for is there', async (t) => {
    const maya = await mayasFolder(t);
    await maya.quit();
    fs.rmSync(path.join(maya.client, 'page.html'));
    await maya.start();
    const { key } = await maya.asked('disk');
    const { server } = maya.fake;
    const answer = server.getNodeContent.bind(server);
    server.getNodeContent = async (connection, id) => {
      if (id === 3) throw Object.assign(new Error('out of order'), { statusCode: 503 });
      return answer(connection, id);
    };
    assert.deepEqual(await maya.answer(key, 'restore'), { ok: true });
    await maya.quit();
    server.getNodeContent = answer;
    const before = maya.go.calls.length;
    await maya.start();
    await until('the page', () => fs.existsSync(path.join(maya.client, 'page.html')));
    const reports = maya.go.calls.slice(before).filter((c) => c.path === '/v1/sync/report').flatMap((c) => c.body.sessions || []);
    assert.deepEqual(reports.flatMap((session) => session.removalsHeld), [], 'it asked again');
    assert.deepEqual(maya.online(), EVERYTHING);
  });

  test('is back without a page that a teammate then deletes online', async (t) => {
    const maya = await mayasFolder(t);
    await maya.quit();
    fs.rmSync(path.join(maya.client, 'page.html'));
    await maya.start();
    await maya.asked('disk');
    await maya.fake.server.deleteNode(null, 3);
    maya.fake.push({ type: 'node-deleted', nodeId: 3, nodeType: 'site' });
    await until('the question to go', () => maya.held().length === 0);
  });

  test('is given up after a teammate added a page at its top', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    const { key } = await maya.asked('away');
    const made = await maya.fake.server.createNode(null, { type: 'site', name: 'plan.html', parentId: 2, content: '<p>plan</p>' });
    maya.fake.push({ type: 'node-saved', nodeId: made.id, nodeType: 'site' });
    await wait(1000);
    assert.deepEqual(await maya.answer(key, 'delete'), { ok: true });
    await until("the teammate's page", () => fs.existsSync(path.join(maya.client, 'plan.html')));
    assert.deepEqual(maya.online(), ['1:index.html', '2:client', `${made.id}:plan.html`]);
  });

  test('is a server without times of creation, and lacks a page whose number another file has now', async (t) => {
    const maya = await mayasFolder(t, '', 'no birth time');
    await maya.quit();
    fs.linkSync(path.join(maya.client, 'page.html'), path.join(maya.client, 'again.html'));
    fs.rmSync(path.join(maya.client, 'page.html'));
    await maya.start();
    assert.equal((await maya.asked('disk')).files, 1);
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.deleted(), []);
  });

  test('is a server without times of creation, and another one is in its place', async (t) => {
    const maya = await mayasFolder(t, '', 'no birth time');
    await maya.quit();
    fs.renameSync(maya.client, maya.server);
    fs.mkdirSync(maya.client);
    maya.onAnotherDisk();
    fs.writeFileSync(path.join(maya.client, 'page.html'), '<p>client B</p>');
    await maya.start();
    const { replaced } = await maya.asked('away');
    assert.equal(replaced, true);
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.sent(), []);
    assert.deepEqual(names(maya.client), ['page.html']);
  });

  test('is back with nothing that was on it', async (t) => {
    const maya = await mayasFolder(t);
    await maya.quit();
    fs.rmSync(path.join(maya.client, 'deep'), { recursive: true });
    fs.rmSync(path.join(maya.client, 'page.html'));
    fs.writeFileSync(path.join(maya.client, 'new.html'), '<p>new</p>');
    await maya.start();
    const { files } = await maya.asked('disk');
    assert.equal(files, 2);
    await until('its new page to go online', () => maya.online().some((node) => node.endsWith(':new.html')));
    await wait(PAST_THE_HOLD);
    assert.deepEqual(maya.deleted(), []);
  });

  test('has an empty one in its place', async (t) => {
    const maya = await mayasFolder(t);
    maya.unmount();
    maya.onAnotherDisk();
    const { key, replaced } = await maya.asked('away');
    assert.equal(replaced, true);
    assert.deepEqual(await maya.answer(key, 'delete'), { ok: false, error: 'no-removal' });
    assert.deepEqual(maya.sent(), []);
  });

  test('is back without a page, while another one that belongs in it is away', async (t) => {
    const maya = await mayasFolder(t);
    await maya.quit();
    const inner = path.join(maya.client, 'deep', '.other-disk');
    fs.writeFileSync(inner, '');
    await maya.start();
    await wait(1500);
    await maya.idle();
    await maya.quit();
    fs.rmSync(inner);
    fs.rmSync(path.join(maya.client, 'deep', 'logo.png'));
    fs.rmSync(path.join(maya.client, 'page.html'));
    fs.writeFileSync(path.join(maya.client, 'stays.html'), '<p>stays</p>');
    await maya.start();
    const { key, files } = await maya.asked('disk');
    assert.equal(files, 1, 'the question counts what is on the other disk');
    assert.equal((await maya.asked('away')).folder, 'client/deep');
    assert.deepEqual(await maya.answer(key, 'delete'), { ok: true });
    assert.ok(maya.online().includes('5:logo.png'), 'a page on the disk that is away was deleted online');
    assert.ok(!maya.online().includes('3:page.html'));
  });

  test('is emptied by somebody while it stays', async (t) => {
    const maya = await mayasFolder(t);
    fs.rmSync(path.join(maya.client, 'deep'), { recursive: true });
    fs.rmSync(path.join(maya.client, 'page.html'));
    maya.tell('unlink', ['client/deep/logo.png', 'client/deep', 'client/page.html']);
    await until('everything in it to be deleted online', () => maya.online().length === 2);
    assert.deepEqual(maya.online(), ['1:index.html', '2:client']);
  });
});
