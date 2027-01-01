'use strict';

// A served folder's ordered room in the running service, over a real Sheet file and a fake Go
// that keeps the folder on disk the way Go's control API does: two tabs join, the first edit
// establishes the room through Go, one tab's frame reaches the other's live stream as a `room`
// event, and the last tab closing its stream writes the room's edits through Go.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { GO_EPOCH, startService, call } = require('./harness.cjs');
const { documentEtag } = require('../local/src/main/spec-wire.js');

const SHEET = fs.readFileSync(path.join(__dirname, 'fixtures', 'sheet.html'), 'utf8');
const HOST = 'sheets.htmlclay.localhost:1212';
const DOCUMENT_URL = `http://${HOST}/budget.html`;

const sheetCodec = (grid) => grid.setup({ app: { diag: { warn() {} } } }, {}).api.grid.roomCodec;
const region = require('@panphora/clayjs/src/live-room/region.js');
const codec = sheetCodec(require('@panphora/clayjs/src/vendor/sap-grid.vendor.js').default);
// The text of the cell the edits here set, in a page and in the file on disk.
const cellIn = (html) => codec.read(region.commitRegion(html).inner).doc.tabs[0].sheet.rows.find((row) => row.id === 'r2').cells[0]?.text;
const cellOnDisk = (file) => cellIn(fs.readFileSync(file, 'utf8'));

// Go's /v1/read, /v1/commit and /v1/artifact over one folder: a commit lands only on the version
// its If-Match names, as Go's room kinds do. `decide(body, n)` may answer the nth commit of a kind
// itself: with a control API answer, or with `{ status, delay }`, an HTTP failure after a delay.
function fakeGo(t, folder, decide = () => null) {
  const commits = [];
  const artifacts = [];
  const server = http.createServer((req, res) => {
    const url = new URL(req.url, 'http://go');
    if (url.pathname === '/v1/events') {
      res.writeHead(200, { 'content-type': 'application/x-ndjson' });
      res.flushHeaders();
      return;
    }
    let raw = '';
    req.on('data', (b) => { raw += b; });
    req.on('end', async () => {
      const answer = (body, status = 200) => {
        res.writeHead(status, { 'content-type': 'application/json' });
        res.end(JSON.stringify(body));
      };
      const onDisk = (name) => {
        const file = path.join(folder(), name);
        return fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : null;
      };
      if (url.pathname === '/v1/unconfirmed') return answer({ documents: [] });
      if (url.pathname === '/v1/read') {
        const data = onDisk(url.searchParams.get('name'));
        return answer(data === null ? { exists: false } : { exists: true, bytes: { encoding: 'utf8', data }, checksum: documentEtag(data) });
      }
      if (url.pathname === '/v1/commit') {
        const body = JSON.parse(raw);
        commits.push(body.kind);
        const decided = decide(body, commits.filter((kind) => kind === body.kind).length);
        if (decided?.delay) await new Promise((resolve) => setTimeout(resolve, decided.delay));
        if (decided?.status) return answer({ error: 'the disk refused the write' }, decided.status);
        if (decided) return answer({ opId: body.opId, reason: null, etag: null, ...decided });
        const current = onDisk(body.name);
        if (current === null || body.ifMatch !== documentEtag(current)) return answer({ opId: body.opId, outcome: 'refused', reason: 'changed' });
        fs.writeFileSync(path.join(folder(), body.name), body.bytes.data);
        return answer({ opId: body.opId, outcome: 'committed', reason: null, etag: documentEtag(body.bytes.data), stored: body.bytes, content: body.bytes });
      }
      if (url.pathname === '/v1/artifact') {
        const body = JSON.parse(raw);
        artifacts.push({ type: body.type, name: body.name, html: body.logical.data });
        return answer({ artifactId: body.artifactId, type: body.type, root: body.root, name: body.name, version: `recovered-${artifacts.length}.html` });
      }
      return answer({});
    });
  });
  t.after(() => server.closeAllConnections() || server.close());
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve({ url: `http://127.0.0.1:${server.address().port}`, commits, artifacts })));
}

const forwarded = (s, pathname, opts = {}) => call(s, opts.method ?? 'GET', `/v1/route${pathname}`, {
  ...opts,
  headers: {
    'x-trial-root': 'sheets', 'x-trial-public-host': HOST, 'x-trial-epoch': GO_EPOCH, 'x-trial-peer-epoch': s.ready.epoch,
    origin: `http://${HOST}`, 'sec-fetch-site': 'same-origin', 'document-url': DOCUMENT_URL, ...opts.headers,
  },
});

// A tab's live stream, read as it arrives: `events` holds every `room` event's payload.
async function liveTab(s, clientId) {
  const res = await forwarded(s, `/live-sync/stream?lane=live&client-id=${clientId}&document-url=${encodeURIComponent(DOCUMENT_URL)}`, { stream: true });
  assert.equal(res.statusCode, 200);
  const tab = { res, events: [] };
  let text = '';
  res.on('data', (b) => {
    text += b;
    for (let end = text.indexOf('\n\n'); end !== -1; end = text.indexOf('\n\n')) {
      const block = text.slice(0, end);
      text = text.slice(end + 2);
      if (block.startsWith('event: room\n')) tab.events.push(JSON.parse(block.slice(block.indexOf('data: ') + 6)));
    }
  });
  return tab;
}

async function until(what, check, ms = 5000) {
  const deadline = Date.now() + ms;
  while (Date.now() < deadline) {
    const value = check();
    if (value) return value;
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  assert.fail(`no ${what} within ${ms} ms`);
}

// The running service serving one folder that holds the real Sheet as budget.html.
async function servedSheet(t, decide) {
  let dir = null;
  const go = await fakeGo(t, () => dir, decide);
  const s = await startService(t, { go: go.url });
  dir = s.folder('sheets');
  const file = path.join(dir, 'budget.html');
  fs.writeFileSync(file, SHEET);
  const added = await call(s, 'POST', '/v1/roots', { body: { add: [{ id: 'sheets', path: dir, url: `http://${HOST}` }] } });
  assert.deepEqual(added.body.added, ['sheets']);
  return { s, go, file };
}

const establish = (s, etag) => forwarded(s, '/_/sync/room?op=establish', { method: 'POST', body: {}, headers: { 'if-match': etag } });

// Two tabs on live streams in an open room, and ana's edit heard on ben's stream while the file
// does not have it yet.
async function roomWithEdit(t, decide) {
  const served = await servedSheet(t, decide);
  const { s, go, file } = served;
  const ana = await liveTab(s, 'ana');
  const ben = await liveTab(s, 'ben');
  const before = await forwarded(s, '/_/sync/room?client-id=ana');
  assert.equal(before.status, 200, JSON.stringify(before.body));
  assert.equal(before.body.gen, null);

  const established = await establish(s, documentEtag(SHEET));
  assert.equal(established.status, 200, JSON.stringify(established.body));
  assert.deepEqual(go.commits, ['room-establish']);
  assert.equal(established.body.etag, documentEtag(fs.readFileSync(file, 'utf8')));

  const joined = await forwarded(s, '/_/sync/room?client-id=ana');
  assert.equal((await forwarded(s, '/_/sync/room?client-id=ben')).body.gen, joined.body.gen);
  const { doc, record } = codec.read(region.commitRegion(fs.readFileSync(file, 'utf8')).inner);
  assert.equal(record.gen, joined.body.gen);
  const action = { v: 1, t: 'set', sheet: 's1', cells: [['r2', 'c1', 'Rent from ana']] };
  const frame = { k: 'req', gen: record.gen, c: 'ana', n: 1, p: 0, b: record.epoch, e: 'ana:1', action, saw: codec.seen(doc, action) };
  // The room client posts its frames as text/plain (live-room/browser.js), as hyperclay reads them.
  const sent = await forwarded(s, '/_/sync/room?client-id=ana', { method: 'POST', body: { frames: [frame] }, headers: { 'content-type': 'text/plain;charset=UTF-8' } });
  assert.deepEqual(sent.body, { answers: ['ok'] });

  const heard = await until("ana's edit on ben's stream", () => ben.events.find((event) => event.frame.k === 'act'));
  assert.deepEqual(heard.frame.action, action);
  assert.ok(!fs.readFileSync(file, 'utf8').includes('Rent from ana'), 'the edit waits in the room until a commit');
  return { ...served, ana, ben };
}

// Bug: the routes never reached the room, a frame never reached the other tab's stream, the
// establishing commit or the final save skipped Go or its If-Match, a tab from before the room
// saved over the edits the room had admitted, or the last tab closing its stream left the room's
// edits unsaved.
test('two tabs share a Sheet through the ordered room, a stale save is refused, and the last tab to close saves it through Go', async (t) => {
  const { s, go, file, ana, ben } = await roomWithEdit(t);

  const onDisk = fs.readFileSync(file, 'utf8');
  const stat = fs.statSync(file, { bigint: true });
  const stale = await call(s, 'POST', '/v1/admit', { body: {
    consultId: 'stale-tab', opId: 'stale-tab', opHandle: null, root: 'sheets', name: 'budget.html', canonicalPath: fs.realpathSync(file),
    lane: 'save', origin: 'browser', versions: [], dataLossPrev: null, headers: {}, edit: false, safety: false, explicitCreate: false, recover: false,
    current: { exists: true, bytes: { encoding: 'utf8', data: onDisk }, logical: { encoding: 'utf8', data: onDisk }, identity: { dev: String(stat.dev), ino: String(stat.ino), size: String(stat.size), mtimeNs: String(stat.mtimeNs) } },
    incoming: { encoding: 'utf8', data: SHEET },
  }, headers: { 'x-trial-epoch': GO_EPOCH, 'x-trial-peer-epoch': s.ready.epoch } });
  assert.equal(stale.body.decision, 'refuse', JSON.stringify(stale.body));
  assert.deepEqual([stale.body.status, stale.body.code, stale.body.body.etag], [409, 'not-next-commit', documentEtag(onDisk)]);

  ana.res.destroy();
  ben.res.destroy();
  await until('the final save', () => go.commits.includes('room-final'));
  assert.equal(cellOnDisk(file), 'Rent from ana');
});

// Bug: a served folder never said it runs ordered rooms, so a Sheet there stayed on plain page
// saves and two windows never saw each other's edits; or never said it relays editing presence, so
// a Sheet tab there never sent or drew a coworker's cursor.
test('a served folder announces ordered-room and presence-editing', async (t) => {
  const s = await startService(t);
  const dir = s.folder('sheets');
  await call(s, 'POST', '/v1/roots', { body: { add: [{ id: 'sheets', path: dir, url: `http://${HOST}` }] } });
  const meta = await forwarded(s, '/_/meta');
  assert.equal(meta.status, 200);
  assert.ok(meta.body.extensions.includes('ordered-room'), meta.body.extensions.join(','));
  assert.ok(meta.body.extensions.includes('presence-editing'), meta.body.extensions.join(','));
});

// Bug: Hyperclay Desktop re-vendors a ClayJS whose sheet codec moved on while the service keeps an older
// one, so every tab's join throws "sheet codec" and the sheet stops saving.
test("the service's room host reads the sheet codec version of the ClayJS Go serves to pages", async () => {
  const { orderedRoomKit } = require('../local/trial/service.cjs');
  const assets = path.join(__dirname, '..', '..', 'internal', 'clayruntime', 'assets');
  const { selected } = JSON.parse(fs.readFileSync(path.join(assets, 'lock.json'), 'utf8'));
  const page = await import(pathToFileURL(path.join(assets, selected, 'src', 'vendor', 'sap-grid.vendor.js')).href);
  const kit = orderedRoomKit();
  assert.equal(typeof kit.createOrderedRooms, 'function');
  assert.equal(kit.codecs.sheet.version, sheetCodec(page.default).version);
});

// Bug: Go answered the establishing commit `indeterminate`, nothing caught the host's throw, and
// the service process exited, taking every folder's live streams and rooms with it.
test('an establishing commit Go cannot confirm answers 503, and the service stays up to open the room', async (t) => {
  const { s, go } = await servedSheet(t, (body, n) => (body.kind === 'room-establish' && n === 1 ? { outcome: 'indeterminate', reason: 'EIO' } : null));
  const first = await establish(s, documentEtag(SHEET));
  assert.equal(first.status, 503, JSON.stringify(first.body));
  const second = await establish(s, documentEtag(SHEET));
  assert.equal(second.status, 200, JSON.stringify(second.body));
  assert.deepEqual(go.commits, ['room-establish', 'room-establish']);
});

// Bug: the final save's failed try re-armed a save the quit's flush had taken, the TypeError ended
// the service before the flush's own save ran, and the edit never reached the file.
test("a quit's flush while Go fails the final save saves the room, and the service stays up", async (t) => {
  let failing = true;
  const { s, go, file, ana, ben } = await roomWithEdit(t, (body) => (body.kind === 'room-final' && failing ? { status: 500, delay: 1500 } : null));
  ana.res.destroy();
  ben.res.destroy();
  await until('the first final save', () => go.commits.includes('room-final'));
  failing = false;

  const flushed = await call(s, 'POST', '/v1/flush', { body: { deadlineMs: 10000 } });

  assert.equal(flushed.status, 200, JSON.stringify(flushed.body));
  assert.deepEqual(flushed.body.unsaved, []);
  assert.equal(cellOnDisk(file), 'Rent from ana');
  assert.equal((await forwarded(s, '/_/sync/room?client-id=ana')).status, 200);
});

// Bug: Go refused the final save as `unconfirmed` (it was still checking the file after a service
// restart), the host took the refusal for a moved file and dropped the save, and the edit stayed in
// memory until Hyperclay Desktop quit.
test('a final save Go refuses for now is tried again until the edit reaches the file', async (t) => {
  const unconfirmed = { outcome: 'refused', reason: 'unconfirmed', refusal: { status: 503, code: 'unconfirmed', body: { reason: 'unconfirmed', retryable: true }, headers: { 'Retry-After': '1' } } };
  const { go, file, ana, ben } = await roomWithEdit(t, (body, n) => (body.kind === 'room-final' && n === 1 ? unconfirmed : null));
  ana.res.destroy();
  ben.res.destroy();
  await until('the edit in the file', () => cellOnDisk(file) === 'Rent from ana', 10000);
  assert.deepEqual(go.commits, ['room-establish', 'room-final', 'room-final']);
});

// Bug: Hyperclay Desktop quit ("Quit anyway") while a room held edits for a file another program had
// deleted, and the edits were lost with no copy kept.
test("a quit's flush that cannot save a room keeps its edits as a recovered copy", async (t) => {
  const { s, go, file } = await roomWithEdit(t);
  fs.rmSync(file);

  const flushed = await call(s, 'POST', '/v1/flush', { body: { deadlineMs: 5000 } });

  assert.ok(flushed.body.unsaved.some((one) => one.name === 'budget.html'), JSON.stringify(flushed.body));
  const copy = await until('a recovered copy', () => go.artifacts.find((one) => one.type === 'recovered-copy'));
  assert.equal(copy.name, 'budget.html');
  assert.equal(cellIn(copy.html), 'Rent from ana');
});

// Bug: the service's room wrote no formula results, so a room save left a formula's cell blank
// and marked the table stale, and the file showed nothing there until someone opened it again.
test('a formula typed in a room reaches the file with its result', async (t) => {
  const { s, go, file } = await servedSheet(t);
  const ana = await liveTab(s, 'ana');
  assert.equal((await establish(s, documentEtag(SHEET))).status, 200);
  const joined = await forwarded(s, '/_/sync/room?client-id=ana');
  const { doc, record } = codec.read(region.commitRegion(fs.readFileSync(file, 'utf8')).inner);
  assert.equal(record.gen, joined.body.gen);
  const action = { v: 1, t: 'set', sheet: 's1', cells: [['r2', 'c1', { f: '=20+22' }]] };
  const frame = { k: 'req', gen: record.gen, c: 'ana', n: 1, p: 0, b: record.epoch, e: 'ana:1', action, saw: codec.seen(doc, action) };
  const sent = await forwarded(s, '/_/sync/room?client-id=ana', { method: 'POST', body: { frames: [frame] }, headers: { 'content-type': 'text/plain;charset=UTF-8' } });
  assert.deepEqual(sent.body, { answers: ['ok'] });

  ana.res.destroy();
  await until('the final save', () => go.commits.includes('room-final'));
  const saved = fs.readFileSync(file, 'utf8');
  const cell = saved.match(/<tr data-id="r2"[^>]*>\s*(<td[^>]*>[^<]*<\/td>)/)?.[1] ?? '';
  assert.equal(cell, '<td n f="=20+22">42</td>');
  assert.ok(!/<table grid stale/.test(saved), 'the saved table is not marked stale');
});
