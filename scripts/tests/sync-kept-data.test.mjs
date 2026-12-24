// A page that Claude wrote, synced between two computers. People add votes on both and on the web, and Claude Code writes
// new versions of the page. The real htmlclay and live-room service, two of them, against L1's fake sync server, which
// treats such a page as hyperclay.com does. HTMLCLAY_KEPT_SERVER names a module that starts another server (startServer
// below says what it answers). Every case runs until sync has nothing left to do: one round can look right with the bug
// in it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { existsSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { build, driver, repo, sha, wait } from '../sync-harness.mjs';

const require = createRequire(import.meta.url);
const { startFakeSyncHttp } = require(path.join(repo, 'service', 'test', 'fake', 'trial', 'fake-sync-http.cjs'));
const LUNCH = 'lunch.html';
const KEY = `hcsk_${randomBytes(32).toString('hex')}`;
const written = (title) => `<!doctype html>
<html><head><title>${title}</title></head><body><script>claude.use("db")</script></body></html>
`;
const tag = (names) => `<script type="application/json" merge="claude" clay="live kept">${JSON.stringify({ docs: Object.fromEntries(names.map((name) => [`votes/${name}`, { n: 1 }])) })}</script>`;
const votesIn = (html) => [...html.matchAll(/"votes\/(\w+)"/g)].map((match) => match[1]).sort();
const titleOf = (html) => /<title>([^<]*)/.exec(html)?.[1];

// Another server may tell a computer about votes later than the fake one does.
let patience = 30000;

async function until(what, check, timeoutMs = patience) {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const value = await check();
    if (value) return value;
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what()}`);
    await wait(100);
  }
}

// One open tab, as artifact.js talks to its host: a stream, and one frame for each change.
async function openTab({ port, host }, name) {
  const url = `http://${host}/${name}`;
  const client = `tab-${randomBytes(4).toString('hex')}`;
  const headers = { Host: host, Origin: `http://${host}`, 'Sec-Fetch-Site': 'same-origin', 'Document-URL': url };
  const ask = (method, target, body = null) => new Promise((resolve, reject) => {
    const request = http.request({ host: '127.0.0.1', port, method, path: target, headers: { ...headers, ...(body && { 'Content-Type': 'application/json' }) } }, (response) => {
      let text = '';
      response.on('data', (chunk) => { text += chunk; });
      response.on('end', () => (response.statusCode === 200 ? resolve(JSON.parse(text)) : reject(new Error(`${target} answered ${response.statusCode} ${text}`))));
    });
    request.on('error', reject);
    request.end(body && JSON.stringify(body));
  });
  const stream = http.request({ host: '127.0.0.1', port, path: `/_/sync?document-url=${encodeURIComponent(url)}&client-id=${client}&lane=live`, headers: { ...headers, Accept: 'text/event-stream' } });
  stream.on('error', () => {});
  await new Promise((resolve) => { stream.on('response', (response) => { response.resume(); resolve(); }); stream.end(); });
  let n = 0;
  const change = async (op) => {
    const { conn, epoch } = await ask('GET', `/_/sync/data?client-id=${client}`);
    n += 1;
    return ask('POST', `/_/sync/data?client-id=${client}`, { conn, epoch, n, name: 'claude', ops: [op] });
  };
  return {
    vote: (name, value = { n: 1 }) => change({ op: 'set', path: ['docs', `votes/${name}`], value }),
    remove: (name) => change({ op: 'del', path: ['docs', `votes/${name}`] }),
    close: () => stream.destroy(),
  };
}

// The account maya with one page. `vote` is a vote on the web, `put` is a new version of the page from elsewhere, and
// `patience` is how long a change may take to arrive.
async function startServer({ name, html }) {
  const fake = await startFakeSyncHttp({
    nodes: [{ id: 10, type: 'site', name, parentId: 0, content: html }],
    key: KEY,
    actor: { id: 12, username: 'maya', person: { id: 12, name: 'Maya' } },
    accounts: [{ id: 12, kind: 'personal', username: 'maya', displayName: 'maya', role: 'owner', syncBase: '/_/sync', lifecycle: 'active', sync: { enabled: true, reason: null } }],
  });
  const { server } = fake;
  const idOf = (path) => [...server.nodes.keys()].find((id) => server.relPathOf(id) === path);
  const online = async (path) => String(server.get(idOf(path))?.content ?? '');
  const put = async (text, path) => {
    await server.putNodeContent(null, idOf(path), text);
    fake.push({ type: 'node-saved', nodeId: idOf(path), nodeType: 'site' });
  };
  const withVote = (text, name) => text.replace(/(<script[^>]*live kept[^>]*>)[^<]*/, (all, open) => open + JSON.stringify({ docs: Object.fromEntries([...votesIn(text), name].map((each) => [`votes/${each}`, { n: 1 }])) }));
  return { url: fake.url, key: KEY, online, put, vote: async (name, path) => put(withVote(await online(path), name), path), close: () => fake.close() };
}

test('a page that keeps data, on two computers and on the web', { timeout: 900000 }, async (t) => {
  const base = realpathSync(mkdtempSync(path.join(os.homedir(), '.htmlclay-kept-test-')));
  const computers = [];
  let server = null;
  t.after(async () => {
    for (const { d } of computers) {
      await d.send('stop').catch(() => {});
      d.child.disconnect();
    }
    await server?.close();
    rmSync(base, { recursive: true, force: true });
  });
  const { bin, serviceCmd } = build(base);
  const start = process.env.HTMLCLAY_KEPT_SERVER ? (await import(process.env.HTMLCLAY_KEPT_SERVER)).startServer : startServer;
  server = await start({ name: LUNCH, html: written('Lunch').replace('</head>', `${tag(['ann'])}</head>`) });
  patience = server.patience ?? patience;
  const online = (name = LUNCH) => server.online(name);
  const voteOnTheWeb = (who, name = LUNCH) => server.vote(who, name);

  async function computer(name) {
    const d = driver();
    computers.push({ d });
    await d.ready;
    const folder = path.join(base, name, 'maya');
    const file = (rel = LUNCH) => path.join(folder, rel);
    await d.send('start', { bin, configBase: path.join(base, `config-${name}`), log: path.join(base, `${name}.log`), syncServer: server.url, serviceCmd });
    await d.send('connect', { key: server.key });
    await d.send('setUp', { account: 'maya', folder });
    await d.send('landed', { folder, files: { [LUNCH]: sha(await online()) }, timeoutMs: 60000 });
    await d.send('idle', { timeoutMs: 60000 });
    const row = (await d.send('snapshot')).folders.find((each) => each.fullPath === folder || each.path === folder);
    const served = new URL(row.url);
    return {
      name, d, folder, file,
      read: (rel) => (existsSync(file(rel)) ? readFileSync(file(rel), 'utf8') : ''),
      write: (html, rel) => writeFileSync(file(rel), html),
      tab: (rel = LUNCH) => openTab({ host: served.host, port: Number(served.port) }, rel),
      offline: () => d.send('pause', { paused: true }),
      online: () => d.send('pause', { paused: false }),
      conflicts: () => d.send('conflicts'),
      versions: () => readdirSync(path.join(folder, '.hyperclay', 'versions', 'lunch')).filter((each) => !each.startsWith('.')).length,
    };
  }
  const mac = await computer('mac');
  const pc = await computer('pc');

  // Every place shows this page with these votes, nobody is asked anything, and it stays so.
  async function agree(title, votes, name = LUNCH) {
    const right = (html) => titleOf(html) === title && votesIn(html).join() === [...votes].sort().join();
    let pages = [];
    const look = async () => { pages = [await online(name), mac.read(name), pc.read(name)]; return pages.every(right); };
    await until(() => `${title} with ${votes}: ${JSON.stringify(pages.map((html) => [titleOf(html), votesIn(html)]))}`, look);
    await wait(1500);
    await look();
    assert.deepEqual(pages.filter((html) => !right(html)), []);
    for (const each of [mac, pc]) assert.deepEqual(await each.conflicts(), []);
  }

  // Catches: a conflict, or a lost vote, when a vote lands on the web and on a computer at the same time.
  await t.test('votes on both sides at once', async () => {
    const tab = await mac.tab();
    await tab.vote('mac');
    await voteOnTheWeb('web');
    await agree('Lunch', ['ann', 'mac', 'web']);
    tab.close();
  });

  // Catches: a question which file is right, for a person who only voted while another computer sent a new page.
  await t.test('both computers offline, and one gets a new version from Claude Code', async () => {
    await mac.offline();
    await pc.offline();
    const [here, there] = [await mac.tab(), await pc.tab()];
    await here.vote('bob');
    await there.vote('cy');
    await until(() => 'the votes to be saved', () => votesIn(mac.read()).includes('bob') && votesIn(pc.read()).includes('cy'));
    mac.write(written('Dinner'));
    await voteOnTheWeb('eve');
    await mac.online();
    await until(() => 'the new version online', async () => titleOf(await online()) === 'Dinner');
    await pc.online();
    await agree('Dinner', ['ann', 'mac', 'web', 'bob', 'cy', 'eve']);
    here.close();
    there.close();
  });

  // Catches: an entry that a person took out in the page and that sync brings back.
  await t.test('a vote that was taken back', async () => {
    const tab = await pc.tab();
    await tab.remove('ann');
    await agree('Dinner', ['mac', 'web', 'bob', 'cy', 'eve']);
    tab.close();
  });

  // Catches: a history of a page that holds only votes, because each download makes a version.
  await t.test('votes that come down do not fill the history', async () => {
    const before = mac.versions();
    for (const name of ['fay', 'gus', 'hal', 'ida']) {
      await voteOnTheWeb(name);
      await until(() => `the vote of ${name}`, () => votesIn(mac.read()).includes(name));
    }
    assert.ok(mac.versions() <= before + 1, `${before} versions, then ${mac.versions()}`);
    await agree('Dinner', ['mac', 'web', 'bob', 'cy', 'eve', 'fay', 'gus', 'hal', 'ida']);
  });

  // Catches: votes that are gone everywhere because one version came without them, from an older app or a server that does
  // not join.
  await t.test('a version that arrives without the votes', async () => {
    await server.put(written('Supper'), LUNCH);
    await agree('Supper', ['mac', 'web', 'bob', 'cy', 'eve', 'fay', 'gus', 'hal', 'ida']);
  });

  // Catches: votes deleted online because Claude Code wrote the page again while the app was closed, and sync was faster
  // than the look at that page. And: "Keep theirs" that drops the votes cast here.
  await t.test('a page rewritten while the app was closed, and one changed on both sides', async () => {
    await mac.d.send('stop');
    mac.write(written('Breakfast'));
    await mac.d.send('start', { bin, configBase: path.join(base, 'config-mac'), log: path.join(base, 'mac-2.log'), syncServer: server.url, serviceCmd });
    await agree('Breakfast', ['mac', 'web', 'bob', 'cy', 'eve', 'fay', 'gus', 'hal', 'ida']);

    await mac.offline();
    const tab = await mac.tab();
    await tab.vote('jo');
    await until(() => 'the vote of jo', () => votesIn(mac.read()).includes('jo'));
    tab.close();
    mac.write(mac.read().replace('Breakfast', 'Snack'));
    pc.write(pc.read().replace('Breakfast', 'Brunch'));
    await until(() => 'Brunch online', async () => titleOf(await online()) === 'Brunch');
    await mac.online();
    const [conflict] = await until(() => 'the conflict', async () => { const held = await mac.conflicts(); return held.length ? held : null; });
    // The list on disk is written before the report that Go answers from.
    await until(() => 'the question about it', async () => (await mac.d.send('snapshot')).waiting.some((item) => item.id === `w-${conflict.id}`));
    await mac.d.send('resolve', { conflict, keep: 'theirs' });
    await agree('Brunch', ['mac', 'web', 'bob', 'cy', 'eve', 'fay', 'gus', 'hal', 'ida', 'jo']);
  });

  // Catches: a page that loses its votes on its first way up, or whose votes from the web do not come down to it.
  await t.test('a page that starts on a computer', async () => {
    mac.write(written('Picnic'), 'picnic.html');
    const tab = await mac.tab('picnic.html');
    await tab.vote('kim');
    await until(() => 'the page and its vote online', async () => votesIn(await online('picnic.html')).includes('kim'));
    await voteOnTheWeb('lea', 'picnic.html');
    await tab.vote('max');
    await agree('Picnic', ['kim', 'lea', 'max'], 'picnic.html');
    tab.close();
  });
});
