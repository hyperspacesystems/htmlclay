'use strict';

// The served folder's ordered room host over ClayJS's real registry, driven the way a room
// client and Go's save path drive it. The document sits behind a fake port that keeps one file
// per key with an ETag that moves on every write, as Go's commit does.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { createOrderedRoomHost } = require('../local/src/main/ordered-rooms.js');

const CLAYJS = path.join(__dirname, '..', '..', '..', 'clayjs');
const RECORD = { v: 2, doc: 'doc0123456789abc', gen: '0.00000000', epoch: 0, commit: 'c00000000000', parent: null, through: 0 };
const START = { wb: { rows: { r1: { pos: '1', cells: { c1: 'a' } }, r2: { pos: '2', cells: {} } } }, seen: {}, lineage: [], cut: null, floor: -1 };
const set = (row, col, value) => ({ t: 'set', row, col, value });
const whole = { commitRegion: (html) => (html.startsWith('<p>') ? null : { inner: html, codec: 'tiny', start: 0, end: html.length }), spliceRegion: (_html, _found, inner) => inner };

async function clay() {
  const load = (file) => import(pathToFileURL(path.join(CLAYJS, file)).href);
  const [rooms, record, codec, limits, tiny] = await Promise.all([
    load('src/server/rooms/index.js'),
    load('src/live-room/core/record.js'),
    load('src/live-room/core/codec.js'),
    load('src/live-room/core/limits.js'),
    load('tests/live-room/lab/codec-tiny/reducer.mjs'),
  ]);
  codec.useCodec(tiny.codec);
  return { ...rooms, ...record, labLimits: limits.labLimits, tiny: tiny.codec };
}

function fakePort() {
  const files = new Map();
  let etags = 0;
  const port = {
    sent: [],
    commits: [],
    put(key, html) {
      files.set(key, { html, etag: `"e${++etags}"` });
    },
    file: (key) => files.get(key),
    async read(key) {
      return files.get(key) ?? null;
    },
    async commit(key, html, ifMatch) {
      port.commits.push({ key, ifMatch });
      if (files.get(key)?.etag !== ifMatch) return null;
      port.put(key, html);
      return { etag: files.get(key).etag };
    },
    send(key, to, event) {
      port.sent.push({ key, to, ...event });
    },
  };
  return port;
}

async function hosted(t) {
  if (!fs.existsSync(CLAYJS)) {
    t.skip(`no ClayJS checkout at ${CLAYJS}`);
    return null;
  }
  const c = await clay();
  const port = fakePort();
  let ids = 0;
  const host = createOrderedRoomHost({
    createOrderedRooms: c.createOrderedRooms, codecs: { tiny: c.tiny }, codec: 'tiny', region: whole, port,
    options: { limits: c.labLimits(), newId: () => 1000 * ++ids }, schedule: () => {},
  });
  port.put('doc', c.serialize(RECORD, START));
  return { c, port, host };
}

const request = (c, room, client, n, action) => ({ k: 'req', gen: room.gen, c: client, n, p: n - 1, b: room.epoch, e: `${client}:${n}`, action, saw: c.tiny.seen(room.state.wb, action) });

function savedOf(c, room, bytes) {
  const { record, state } = c.parse(bytes);
  return c.serialize({ ...record, commit: 'c99999999990', parent: room.base.commit, through: room.seq }, { ...state, wb: structuredClone(room.state.wb), seen: structuredClone(room.state.seen) });
}

async function opened(h) {
  const made = await h.host.establish('doc', h.port.file('doc').etag);
  assert.equal(made.status, 200);
  return h.host.rooms.get('doc');
}

// Bug: a join attached nobody, the establishing commit skipped If-Match, or a frame reached no other tab.
test('a tab joins, establishes under If-Match, and a coworker hears its frame', async (t) => {
  const h = await hosted(t);
  if (!h) return;
  assert.deepEqual(h.host.join('doc', 'ana').body.gen, null);
  assert.equal(h.host.join('doc', 'bad id').status, 400);
  assert.equal((await h.host.establish('doc', '"e0"')).status, 412);

  const room = await opened(h);
  assert.equal(h.port.commits.at(-1).ifMatch, '"e1"');
  assert.equal(h.c.parse(h.port.file('doc').html).record.gen, room.gen);
  assert.equal(h.host.join('doc', 'ana').body.gen, room.gen);
  assert.equal(h.host.join('doc', 'ben').body.gen, room.gen);

  const sent = await h.host.frames('doc', 'ana', [request(h.c, room, 'ana', 1, set('r1', 'c1', 'ana'))]);
  assert.deepEqual(sent.body.answers, ['ok']);
  assert.equal((await h.host.frames('doc', 'ana', [])).status, 400);
  const act = h.port.sent.find((event) => event.frame.k === 'act');
  assert.equal(act.to, '*');
  assert.equal(act.frame.seq, 1);
});

// Bug: a stale save overwrote edits the room had admitted, or the room never heard that its own save landed.
test("a save that is not the room's next commit is refused, and the room's own save is accepted and told", async (t) => {
  const h = await hosted(t);
  if (!h) return;
  const stale = h.c.serialize(RECORD, { ...START, wb: { rows: { ...START.wb.rows, r1: { pos: '1', cells: { c1: 'stale' } } } } });
  const room = await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [request(h.c, room, 'ana', 1, set('r1', 'c1', 'ana'))]);
  const before = h.port.file('doc').html;

  assert.equal(h.host.refuses('doc', stale), true);
  assert.equal(h.host.refuses('doc', '<p>no sheet</p>'), true);
  const own = savedOf(h.c, room, before);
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
test('the last tab leaving a dirty room commits it with If-Match, and a moved file keeps the room instead', async (t) => {
  const h = await hosted(t);
  if (!h) return;
  const room = await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [request(h.c, room, 'ana', 1, set('r1', 'c1', 'kept'))]);
  const etag = h.port.file('doc').etag;

  await h.host.leave('doc', 'ana');

  assert.equal(h.port.commits.at(-1).ifMatch, etag);
  assert.equal(h.c.parse(h.port.file('doc').html).state.wb.rows.r1.cells.c1, 'kept');

  const g = await hosted(t);
  const other = await opened(g);
  g.host.join('doc', 'ana');
  await g.host.frames('doc', 'ana', [request(g.c, other, 'ana', 1, set('r1', 'c1', 'mine'))]);
  g.port.put('doc', g.port.file('doc').html.replace('"a"', '"theirs"'));
  const moved = g.port.file('doc');

  await g.host.leave('doc', 'ana');

  assert.equal(g.port.file('doc').etag, moved.etag);
  assert.ok(g.host.rooms.get('doc'));
});

// Bug: quitting HTML Clay dropped a room nobody had saved, without naming it.
test('flush commits every dirty room and names the ones it could not save', async (t) => {
  const h = await hosted(t);
  if (!h) return;
  const room = await opened(h);
  h.host.join('doc', 'ana');
  await h.host.frames('doc', 'ana', [request(h.c, room, 'ana', 1, set('r1', 'c1', 'flushed'))]);

  assert.deepEqual(await h.host.flush(['doc']), []);
  assert.equal(h.c.parse(h.port.file('doc').html).state.wb.rows.r1.cells.c1, 'flushed');

  await h.host.frames('doc', 'ana', [request(h.c, h.host.rooms.get('doc'), 'ana', 2, set('r1', 'c1', 'again'))]);
  h.port.put('doc', h.port.file('doc').html);
  assert.deepEqual(await h.host.flush(['doc']), ['doc']);
});
