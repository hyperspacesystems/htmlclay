'use strict';

// The ordered room host for a served folder: plan 09's room routes (join, the establishing
// commit, frames), the save check and receipt, and the host's own commit when the last tab
// leaves a dirty room, over ClayJS's ordered room registry. A copy of ClayJS's reference host
// (tests/live-room/host/reference-host.mjs) and of hyperclay's server-lib/ordered-room, with the
// document behind a port: `read(key)` answers `{ html, etag }`, `commit(key, html, ifMatch)`
// writes through Go and answers `{ etag }` or null when the file moved, and `send(key, to,
// event)` puts a `room` event on the tabs' stream. The registry speaks the bytes inside the
// sheet's region, so `region` is ClayJS's live-room/region.js.

const CLIENT_ID = /^[A-Za-z0-9_-]{1,64}$/;
const MAX_FRAMES = 8192;
const FINAL_RETRY_MS = [1000, 5000, 30000];

function createOrderedRoomHost({ createOrderedRooms, codecs, codec = 'sheet', region, port, retryMs = FINAL_RETRY_MS, options = {}, schedule = setTimeout }) {
  const rooms = createOrderedRooms({ codecs, ...options, onSpace: (key) => broadcast(key, [{ to: '*', k: 'space' }]) });
  const clients = new Map();
  const connOf = (key, clientId) => `${key}\n${clientId}`;
  const locks = new Map();
  const answer = (status, body) => ({ status, body });

  function locked(key, work) {
    const run = (locks.get(key) ?? Promise.resolve()).then(work);
    locks.set(key, run.catch(() => {}));
    return run;
  }

  function clientsOf(key) {
    let set = clients.get(key);
    if (!set) clients.set(key, (set = new Set()));
    return set;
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
    }
    clientsOf(key).add(clientId);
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
      const written = await port.commit(key, region.spliceRegion(file.html, found, built.bytes), file.etag);
      if (!written) return answer(412, { code: 'conflict' });
      rooms.open(key, { bytes: built.bytes, etag: written.etag });
      return answer(200, { etag: written.etag });
    });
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
    if (!clientsOf(key).size) await finalSave(key);
    return result;
  }

  const regionOf = (html) => region.commitRegion(html)?.inner ?? '';

  function refuses(key, html) {
    return rooms.ends(key, regionOf(html));
  }

  function accepted(key, html, etag) {
    broadcast(key, rooms.fileAccepted(key, { bytes: regionOf(html), etag }).send);
  }

  async function commitOwn(key) {
    const live = rooms.get(key);
    const own = live && rooms.render(live);
    if (!own) return true;
    const file = await port.read(key);
    if (!file || own.ifMatch !== file.etag) return false;
    const found = region.commitRegion(file.html);
    if (!found) return false;
    const written = await port.commit(key, region.spliceRegion(file.html, found, own.bytes), file.etag);
    if (!written) return false;
    broadcast(key, rooms.fileAccepted(key, { bytes: own.bytes, etag: written.etag }).send);
    return true;
  }

  async function finalSave(key, attempt = 0) {
    let saved = false;
    try {
      saved = await locked(key, () => commitOwn(key));
    } catch {
      if (attempt < retryMs.length) schedule(() => finalSave(key, attempt + 1), retryMs[attempt]);
    }
    return saved;
  }

  async function leave(key, clientId) {
    if (!clientsOf(key).delete(clientId)) return;
    const live = rooms.get(key);
    if (!live) return;
    const left = rooms.leave(live, connOf(key, clientId));
    broadcast(key, left.send);
    if (left.empty && left.dirty) await finalSave(key);
  }

  async function flush(keys) {
    const unsaved = [];
    for (const key of keys) {
      const saved = await locked(key, () => commitOwn(key)).catch(() => false);
      if (!saved) unsaved.push(key);
    }
    return unsaved;
  }

  return { rooms, join, establish, frames, refuses, accepted, leave, flush };
}

module.exports = { createOrderedRoomHost, FINAL_RETRY_MS };
