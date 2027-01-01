'use strict';

// The served folder's ordered room host over the registry, the sheet codec and the region helpers
// the service itself loads (service.cjs `orderedRoomKit`, from its npm ClayJS), driven the way a
// room client and Go's save path drive it. The document is the real Sheet template behind a fake
// port that keeps one file per key with an ETag that moves on every write, as Go's commit does.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { createOrderedRoomHost } = require('../local/src/main/ordered-rooms.js');
const { orderedRoomKit } = require('../local/trial/service.cjs');

const SHEET = fs.readFileSync(path.join(__dirname, 'fixtures', 'sheet.html'), 'utf8');

// `failures` decides the next commits: {} throws before the write, { lands: true } throws after
// it, and { before } waits on a promise first.
function fakePort() {
  const files = new Map();
  let etags = 0;
  const port = {
    sent: [],
    commits: [],
    pushes: [],
    recovered: [],
    failures: [],
    streams: new Map(),
    put(key, html) {
      files.set(key, { html, etag: `"e${++etags}"` });
    },
    remove(key) {
      files.delete(key);
    },
    file: (key) => files.get(key),
    async read(key) {
      return files.get(key) ?? null;
    },
    async commit(key, html, ifMatch, kind) {
      port.commits.push({ key, ifMatch, kind });
      const failure = port.failures.shift();
      if (failure?.before) await failure.before;
      if (failure && !failure.lands) throw new Error(`the ${kind} write failed`);
      if (files.get(key)?.etag !== ifMatch) return null;
      port.put(key, html);
      if (failure) throw new Error(`the ${kind} write may not have landed`);
      return { etag: files.get(key).etag };
    },
    send(key, to, event) {
      port.sent.push({ key, to, ...event });
    },
    push(key, etag) {
      port.pushes.push({ key, etag });
    },
    async recover(key, html) {
      port.recovered.push({ key, html });
    },
    streaming: (key) => port.streams.get(key) ?? [],
  };
  return port;
}

function hosted() {
  const kit = orderedRoomKit();
  const port = fakePort();
  const timers = [];
  const clock = { at: 0 };
  const host = createOrderedRoomHost({
    ...kit, port,
    schedule: (run) => {
      const timer = { run };
      timers.push(timer);
      return timer;
    },
    cancel: (timer) => {
      if (timers.includes(timer)) timers.splice(timers.indexOf(timer), 1);
    },
    now: () => clock.at,
  });
  port.put('doc', SHEET);
  return { kit, port, host, timers, clock };
}

// Runs the host's waiting final saves, as their timers would.
async function settle(h) {
  while (h.timers.length) await h.timers.shift().run();
}

const sheet = (h, html) => h.kit.codecs.sheet.read(h.kit.region.commitRegion(html).inner);
// The text of the cell every edit here sets: the Sheet's first cell in row r2.
const cell = (h, html) => sheet(h, html).doc.tabs[0].sheet.rows.find((row) => row.id === 'r2').cells[0]?.text;

function edit(h, client, n, text) {
  const room = h.host.rooms.get('doc');
  const action = { v: 1, t: 'set', sheet: 's1', cells: [['r2', 'c1', text]] };
  return { k: 'req', gen: room.gen, c: client, n, p: n - 1, b: room.epoch, e: `${client}:${n}`, action, saw: h.kit.codecs.sheet.seen(room.state.wb, action) };
}

// The page holding the room's next commit, as a tab in the room saves it.
function nextCommit(h) {
  const html = h.port.file('doc').html;
  return h.kit.region.spliceRegion(html, h.kit.region.commitRegion(html), h.host.rooms.render(h.host.rooms.get('doc')).bytes);
}

async function opened(h) {
  const made = await h.host.establish('doc', h.port.file('doc').etag);
  assert.equal(made.status, 200);
  return h.host.rooms.get('doc');
}

// Bug: a join attached nobody, the establishing commit skipped If-Match, or a frame reached no other tab.
test('a tab joins, establishes under If-Match, and a coworker hears its frame', async () => {
  const h = hosted();
  assert.deepEqual(h.host.join('doc', 'ana').body.gen, null);
  assert.equal(h.host.join('doc', 'bad id').status, 400);
  assert.equal((await h.host.establish('doc', '"e0"')).status, 412);

  const room = await opened(h);
  assert.equal(h.port.commits.at(-1).ifMatch, '"e1"');
  assert.equal(h.port.commits.at(-1).kind, 'establish');
  assert.deepEqual(h.port.pushes, [{ key: 'doc', etag: h.port.file('doc').etag }]);
  assert.equal(sheet(h, h.port.file('doc').html).record.gen, room.gen);
  assert.equal(h.host.join('doc', 'ana').body.gen, room.gen);
  assert.equal(h.host.join('doc', 'ben').body.gen, room.gen);

  const sent = await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'ana')]);
  assert.deepEqual(sent.body.answers, ['ok']);
  assert.equal((await h.host.frames('doc', 'ana', [])).status, 400);
  const act = h.port.sent.find((event) => event.frame.k === 'act');
  assert.equal(act.to, '*');
  assert.equal(act.frame.seq, 1);
});

// Bug: a stale save overwrote edits the room had admitted, or the room never heard that its own save landed.
test("a save that is not the room's next commit is refused, and the room's own save is accepted and told", async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'ana')]);

  assert.equal(h.host.refuses('doc', SHEET), true);
  assert.equal(h.host.refuses('doc', '<p>no sheet</p>'), true);
  const own = nextCommit(h);
  assert.equal(h.host.refuses('doc', own), false);
  h.port.put('doc', own);
  h.host.accepted('doc', own, h.port.file('doc').etag);
  const receipt = h.port.sent.find((event) => event.frame.k === 'receipt');
  assert.equal(receipt.frame.through, 1);
  assert.equal(receipt.frame.etag, h.port.file('doc').etag);

  h.host.accepted('doc', '<p>no sheet</p>', '"e9"');
  assert.ok(!h.host.rooms.get('doc'));
});

// Bug: the last tab closing lost the room's unsaved edits, or the host's own commit overwrote a file another program had changed.
test('the last tab leaving a dirty room commits it with If-Match, and a moved file is never written over', async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'kept')]);
  const etag = h.port.file('doc').etag;

  await h.host.leave('doc', 'ana');
  await settle(h);

  assert.equal(h.port.commits.at(-1).ifMatch, etag);
  assert.equal(h.port.commits.at(-1).kind, 'final');
  assert.equal(cell(h, h.port.file('doc').html), 'kept');

  const g = hosted();
  await opened(g);
  g.host.join('doc', 'ana');
  await g.host.frames('doc', 'ana', [edit(g, 'ana', 1, 'mine')]);
  g.port.put('doc', g.port.file('doc').html.replace('Nov budget', 'Dec budget'));
  const moved = g.port.file('doc');

  await g.host.leave('doc', 'ana');
  await settle(g);

  assert.equal(g.port.file('doc').etag, moved.etag);
  assert.ok(g.host.rooms.get('doc'));
});

// Bug: every batch of frames from a tab whose stream had reconnected made the host write the
// whole file, or a batch that arrived after the last tab closed was never saved.
test('frames start the host\'s own commit only when no tab is on a live stream', async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.leave('doc', 'ana');
  h.port.streams.set('doc', ['ana']);

  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'streaming')]);
  await settle(h);
  assert.deepEqual(h.port.commits.map((one) => one.kind), ['establish']);

  h.port.streams.set('doc', []);
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 2, 'closed')]);
  assert.deepEqual(h.port.commits.map((one) => one.kind), ['establish']);
  await settle(h);
  assert.deepEqual(h.port.commits.map((one) => one.kind), ['establish', 'final']);
  assert.equal(cell(h, h.port.file('doc').html), 'closed');
});

// Bug: a tab that joined and crashed before its stream opened kept the room's edits out of the
// file until Hyperclay Desktop quit.
test('the sweep lets go of a tab that never opened a stream, and the room is saved', async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  h.host.join('doc', 'ben');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'swept')]);
  h.port.streams.set('doc', ['ana']);
  await h.host.leave('doc', 'ana');
  h.port.streams.set('doc', []);
  await settle(h);
  assert.deepEqual(h.port.commits.map((one) => one.kind), ['establish']);

  h.clock.at = 60 * 1000;
  h.host.sweep();
  await settle(h);

  assert.deepEqual(h.port.commits.map((one) => one.kind), ['establish', 'final']);
  assert.equal(cell(h, h.port.file('doc').html), 'swept');
});

// Bug: a text editor's or a sync download's write over a dirty room dropped the edits the room had
// admitted since its last commit.
test('a write from outside the room hands back the page holding the edits it ends', async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'unsaved')]);
  h.port.put('doc', SHEET);

  const kept = h.host.accepted('doc', SHEET, h.port.file('doc').etag);

  assert.equal(cell(h, kept), 'unsaved');
  assert.ok(!h.host.rooms.get('doc'));
  assert.equal(h.host.accepted('doc', SHEET, h.port.file('doc').etag), null);
});

// Bug: quitting Hyperclay Desktop dropped a room nobody had saved, without naming it.
test('flush commits every dirty room and names the ones it could not save', async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'flushed')]);

  assert.deepEqual(await h.host.flush(['doc']), []);
  assert.equal(cell(h, h.port.file('doc').html), 'flushed');

  await h.host.frames('doc', 'ana', [edit(h, 'ana', 2, 'again')]);
  h.port.put('doc', h.port.file('doc').html);
  assert.deepEqual(await h.host.flush(['doc']), ['doc']);
  assert.equal(cell(h, h.port.recovered.at(-1).html), 'again');
});

// Bug: the final save's failed try re-armed a save the quit's flush had already taken, which threw
// and ended the whole service with the room unsaved.
test("a quit's flush that runs while the final save is failing saves the room", async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'quit')]);
  await h.host.leave('doc', 'ana');
  let release;
  h.port.failures.push({ before: new Promise((resolve) => { release = resolve; }) });

  const final = h.timers.shift().run();
  const flushed = h.host.flush(['doc']);
  release();
  await final;

  assert.deepEqual(await flushed, []);
  assert.equal(cell(h, h.port.file('doc').html), 'quit');
  await settle(h);
  assert.deepEqual(h.port.commits.map((one) => one.kind), ['establish', 'final', 'final']);
});

// Bug: Go wrote the establishing commit but its answer was lost, so the tab's establish failed
// while the file already held a room the host never opened.
test('an establishing write whose answer was lost opens the room when the file holds it', async () => {
  const h = hosted();
  h.port.failures.push({ lands: true });
  const made = await h.host.establish('doc', h.port.file('doc').etag);
  assert.equal(made.status, 200);
  assert.equal(made.body.etag, h.port.file('doc').etag);
  assert.equal(sheet(h, h.port.file('doc').html).record.gen, h.host.rooms.get('doc').gen);
  assert.deepEqual(h.port.pushes, [{ key: 'doc', etag: h.port.file('doc').etag }]);

  const g = hosted();
  g.port.failures.push({});
  await assert.rejects(g.host.establish('doc', g.port.file('doc').etag));
  assert.equal(g.port.file('doc').html, SHEET);
  assert.ok(!g.host.rooms.get('doc'));
  assert.equal((await g.host.establish('doc', g.port.file('doc').etag)).status, 200);
});

// Bug: a final save that found the file moved gave up at once, although the room had not yet heard
// of the write, and a write outside the Sheet (its title) keeps the room: the edit never reached the file.
test('a final save over a moved file tries again once the room has heard of the write', async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'retried')]);
  await h.host.leave('doc', 'ana');
  h.port.put('doc', h.port.file('doc').html.replace('<title>Sheet</title>', '<title>Budget</title>'));

  await h.timers.shift().run();
  h.host.accepted('doc', h.port.file('doc').html, h.port.file('doc').etag);
  await settle(h);

  assert.equal(cell(h, h.port.file('doc').html), 'retried');
  assert.ok(h.port.file('doc').html.includes('<title>Budget</title>'));
  assert.deepEqual(h.port.commits.map((one) => one.kind), ['establish', 'final']);
});

// Bug: a final save Go kept failing gave up with the room's edits only in memory, so a crash or a
// "Quit anyway" lost them with no copy kept.
test("a final save that gives up keeps the room's edits as a recovered copy, and the room stays to be saved later", async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'kept aside')]);
  await h.host.leave('doc', 'ana');
  h.port.failures.push({}, {}, {});

  await settle(h);

  assert.deepEqual(h.port.commits.map((one) => one.kind), ['establish', 'final', 'final', 'final']);
  assert.equal(h.port.recovered.length, 1);
  assert.equal(cell(h, h.port.recovered[0].html), 'kept aside');
  assert.deepEqual(await h.host.flush(['doc']), []);
  assert.equal(cell(h, h.port.file('doc').html), 'kept aside');
});

// Bug: nothing kept the room's unsaved edits when the file was deleted (the outside-write path
// never runs for a deletion) or when another program removed its Sheet (no region to splice into).
test("a deleted file, or one whose Sheet was removed, still leaves the room's edits in a recovered copy", async () => {
  const h = hosted();
  await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [edit(h, 'ana', 1, 'deleted')]);
  await h.host.leave('doc', 'ana');
  h.port.remove('doc');

  await settle(h);

  assert.equal(h.port.recovered.length, 1);
  assert.equal(cell(h, h.port.recovered[0].html), 'deleted');
  assert.deepEqual(await h.host.flush(['doc']), ['doc']);

  const g = hosted();
  await opened(g);
  g.host.join('doc', 'ana');
  await g.host.frames('doc', 'ana', [edit(g, 'ana', 1, 'cut')]);
  const plain = '<!DOCTYPE html><html><body><p>no sheet</p></body></html>';
  g.port.put('doc', plain);

  const kept = g.host.accepted('doc', plain, g.port.file('doc').etag);

  assert.equal(cell(g, kept), 'cut');
  assert.ok(!g.host.rooms.get('doc'));
});
