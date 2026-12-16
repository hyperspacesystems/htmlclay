'use strict';

// The ordered room host for a served folder: plan 09's room routes (join, the establishing
// commit, frames), the save check and receipt, and the host's own commit when the last tab
// leaves a dirty room, over ClayJS's ordered room registry. A copy of ClayJS's reference host
// (tests/live-room/host/reference-host.mjs) and of hyperclay's server-lib/ordered-room, with the
// document behind a port: `read(key)` answers `{ html, etag }`, `commit(key, html, ifMatch, kind)`
// writes through Go (kind 'establish' or 'final') and answers `{ etag }`, or null when the file
// moved, and throws when Go could not write it now, `send(key, to, event)` puts a `room` event on
// the tabs' stream, `push(key, etag)` tells every tab the file changed, `recover(key, html)` keeps
// a page as a recovered copy, and `streaming(key)` names the client ids with a live stream on the
// document. The registry speaks the bytes inside the sheet's region, so `region` is ClayJS's
// live-room/region.js.

const CLIENT_ID = /^[A-Za-z0-9_-]{1,64}$/;
const MAX_FRAMES = 8192;
const FINAL_RETRY_MS = [1000, 5000, 30000];
// A tab that joined and never opened a stream is let go after this long, so it cannot keep a room
// from saving.
const UNSEEN_MS = 60 * 1000;

function createOrderedRoomHost({ createOrderedRooms, codecs, codec = 'sheet', region, port, retryMs = FINAL_RETRY_MS, unseenMs = UNSEEN_MS, options = {}, schedule = setTimeout, cancel = clearTimeout, now = Date.now }) {
  const rooms = createOrderedRooms({ codecs, ...options, onSpace: (key) => broadcast(key, [{ to: '*', k: 'space' }]) });
  // key -> Map(client id -> when it joined): the tabs attached to the room.
  const clients = new Map();
  const connOf = (key, clientId) => `${key}\n${clientId}`;
  const locks = new Map();
  // key -> { tries, timer }: the host's own commit, waiting to run.
  const finals = new Map();
  // key -> the last whole page the host saw holding the room's region: where the room's edits go
  // as a recovered copy when the file is gone or no longer holds a region.
  const pages = new Map();
  const answer = (status, body) => ({ status, body });

  function locked(key, work) {
    const run = (locks.get(key) ?? Promise.resolve()).then(work);
    const tail = run.then(() => {}, () => {});
    locks.set(key, tail);
    tail.then(() => {
      if (locks.get(key) === tail) locks.delete(key);
    });
    return run;
  }

  const inRoom = (key) => (clients.get(key)?.size ?? 0) > 0;

  function dirty(key) {
    const room = rooms.get(key);
    return Boolean(room) && room.seq > room.base.through;
  }

  function broadcast(key, send) {
    const live = rooms.get(key);
    const log = live?.log ?? [];
    for (const frame of send) {
      const at = frame.to === undefined ? log.lastIndexOf(frame) : -1;
      port.send(key, frame.to === undefined ? '*' : frame.to, { gen: live?.gen ?? null, at, frame: JSON.parse(JSON.stringify(frame)) });
    }
  }

  function join(key, clientId) {
    if (typeof clientId !== 'string' || !CLIENT_ID.test(clientId)) return answer(400, { code: 'invalid-request' });
    const instance = rooms.instance(key, codec);
    if (!instance) return answer(503, { code: 'busy' });
    let attached = null;
    if (instance.gen) {
      attached = rooms.attach(instance, clientId, connOf(key, clientId));
      if (!attached) return answer(400, { code: 'invalid-request' });
      if (!clients.has(key)) clients.set(key, new Map());
      clients.get(key).set(clientId, now());
    }
    return answer(200, { id: instance.id, ...(attached ?? { gen: null, base: null, tail: [] }), floor: instance.floor ?? 0 });
  }

  function establish(key, ifMatch) {
    if (!ifMatch || String(ifMatch).trim() === '*') return Promise.resolve(answer(428, { code: 'if-match-required' }));
    return locked(key, async () => {
      const file = await port.read(key);
      if (!file) return answer(404, { code: 'not-found' });
      if (file.etag !== ifMatch) return answer(412, { code: 'conflict', etag: file.etag });
      const found = region.commitRegion(file.html);
      if (!found) return answer(422, { code: 'no-commit-record' });
      let built;
      try {
        built = rooms.establish(key, { bytes: found.inner, etag: file.etag, codec: found.codec });
      } catch {
        return answer(422, { code: 'bad-commit-record' });
      }
      if (!built) return answer(503, { code: 'busy' });
      const page = region.spliceRegion(file.html, found, built.bytes);
      const written = await port.commit(key, page, file.etag, 'establish').catch((error) => landed(key, built.bytes, error));
      if (!written) return answer(412, { code: 'conflict' });
      rooms.open(key, { bytes: built.bytes, etag: written.etag });
      pages.set(key, page);
      port.push(key, written.etag);
      return answer(200, { etag: written.etag });
    });
  }

  // A write whose answer was lost may have landed: the file holding the region the host built is
  // the answer it never got.
  async function landed(key, bytes, error) {
    const file = await port.read(key).catch(() => null);
    if (file && region.commitRegion(file.html)?.inner === bytes) return { etag: file.etag };
    throw error;
  }

  async function frames(key, clientId, batch) {
    if (!Array.isArray(batch) || batch.length === 0 || batch.length > MAX_FRAMES) return answer(400, { code: 'bad-frame' });
    const result = await locked(key, () => {
      const answers = [];
      for (const frame of batch) {
        const live = rooms.get(key);
        if (!live) {
          answers.push('closed');
          continue;
        }
        const admitted = rooms.frame(live, clientId, frame);
        answers.push(admitted.answer);
        broadcast(key, admitted.send);
      }
      return answer(200, { answers });
    });
    // Frames that arrive after the document's last live stream closed (a tab closed with a request
    // on the way) get the final save the leave would have made.
    if (!port.streaming(key).length) scheduleFinal(key);
    return result;
  }

  const regionOf = (html) => region.commitRegion(html)?.inner ?? '';

  function refuses(key, html) {
    return rooms.ends(key, regionOf(html));
  }

  function accepted(key, html, etag) {
    const found = region.commitRegion(html);
    const bytes = found?.inner ?? '';
    const live = rooms.ends(key, bytes) ? rooms.get(key) : null;
    const own = live ? rooms.render(live) : null;
    const told = rooms.fileAccepted(key, { bytes, etag });
    broadcast(key, told.send);
    const last = pages.get(key);
    if (told.answer === 'outside') pages.delete(key);
    else if (found && rooms.get(key)) pages.set(key, html);
    return own && told.answer === 'outside' ? pageWith(found ? html : last, own.bytes) : null;
  }

  // `html` with its region holding `bytes`, or null when it holds no region.
  function pageWith(html, bytes) {
    const found = html && region.commitRegion(html);
    return found ? region.spliceRegion(html, found, bytes) : null;
  }

  // Keeps a room's unsaved edits as a recovered copy when its save gave up, in the last page the
  // host saw: the file may be gone or no longer hold a region.
  async function keep(key) {
    const live = rooms.get(key);
    const own = live && rooms.render(live);
    const page = own && pageWith(pages.get(key), own.bytes);
    if (page) await port.recover(key, page);
  }

  // Lets go of tabs that joined and never opened a stream, gives a dirty room nobody is in a final
  // save, and drops idle rooms. Answers the keys the host no longer holds anything for.
  function sweep() {
    const at = now();
    for (const [key, ids] of [...clients]) {
      const streaming = new Set(port.streaming(key));
      for (const [clientId, since] of ids) {
        if (at - since >= unseenMs && !streaming.has(clientId)) leave(key, clientId);
      }
    }
    const dropped = rooms.sweep((key) => port.streaming(key).length);
    for (const key of dropped) pages.delete(key);
    return dropped.filter((key) => !inRoom(key) && !finals.has(key) && !locks.has(key));
  }

  async function commitOwn(key) {
    const live = rooms.get(key);
    const own = live && rooms.render(live);
    if (!own) return true;
    const file = await port.read(key);
    if (!file || own.ifMatch !== file.etag) return false;
    const found = region.commitRegion(file.html);
    if (!found) return false;
    const page = region.spliceRegion(file.html, found, own.bytes);
    const written = await port.commit(key, page, file.etag, 'final');
    if (!written) return false;
    pages.set(key, page);
    broadcast(key, rooms.fileAccepted(key, { bytes: own.bytes, etag: written.etag }).send);
    return true;
  }

  // The host's own commit when no tab is left in a dirty room, tried after 1, 5 and 30 seconds. A
  // tab back in the room by then (a reload) saves the room itself. A try that fails, over a moved
  // file too, is tried again: by then the room has heard of a write it had not seen.
  function scheduleFinal(key) {
    if (finals.has(key) || !dirty(key)) return;
    finals.set(key, { tries: 0, timer: null });
    armFinal(key);
  }

  function armFinal(key) {
    const pending = finals.get(key);
    if (!pending) return;
    pending.timer = schedule(() => runFinal(key), retryMs[pending.tries++]);
    pending.timer?.unref?.();
  }

  async function runFinal(key) {
    const pending = finals.get(key);
    if (!pending) return;
    pending.timer = null;
    const saved = inRoom(key) || !dirty(key) || await locked(key, () => commitOwn(key)).catch(() => false);
    if (finals.get(key) !== pending) return;
    if (saved || !dirty(key)) finals.delete(key);
    else if (pending.tries < retryMs.length) armFinal(key);
    else {
      finals.delete(key);
      await keep(key);
    }
  }

  async function leave(key, clientId) {
    const ids = clients.get(key);
    if (!ids?.delete(clientId)) return;
    if (!ids.size) clients.delete(key);
    const live = rooms.get(key);
    if (!live) return;
    const left = rooms.leave(live, connOf(key, clientId));
    broadcast(key, left.send);
    if (left.empty && left.dirty) scheduleFinal(key);
  }

  async function flush(keys) {
    const unsaved = [];
    for (const key of keys) {
      const pending = finals.get(key);
      if (pending?.timer) cancel(pending.timer);
      finals.delete(key);
      const saved = await locked(key, () => commitOwn(key)).catch(() => false);
      if (saved) continue;
      unsaved.push(key);
      await keep(key);
    }
    return unsaved;
  }

  return { rooms, join, establish, frames, refuses, accepted, leave, flush, sweep };
}

module.exports = { createOrderedRoomHost, FINAL_RETRY_MS };
