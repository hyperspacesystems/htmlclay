'use strict';

// The service half of Remote Send against a stand-in for hyperclay's device lane
// (/_/sync/agent, the paths, bodies and validation of hyperclay
// server-lib/remote-send/device-routes.js). Each test names the bug it catches.

const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('http');
const crypto = require('crypto');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { createAgentRemote, SIGNAL } = require('../agent-remote.cjs');
const { dispatchControlEnvelope } = require('../local/src/sync-engine/control-lane.js');

const KEY = `hcsk_${'a'.repeat(64)}`;
const BINDING = 'b'.repeat(32);
const SEND = '6f1c2a3b-4d5e-4f60-8a1b-2c3d4e5f6a7b';
const BINDING_RE = /^[A-Za-z0-9_-]{8,64}$/;
const DEFER = new Set(['syncing', 'sync_conflict', 'session_starting', 'passkey_new']);
const REFUSALS = new Set(['not_bound', 'folder_off', 'file_changed', 'sessions_disabled', 'caller_untrusted',
  'shared_folder', 'invalid', 'invalid_request', 'io_error', 'folder_downloads', 'not_live', 'resume_cooldown',
  'relay_failed', 'resume_failed', 'delivery_uncertain', 'rate_limited', 'passkey_mismatch']);
const PRESS = { commitment: `hyperclay-send-v1\nsend ${SEND}`, proof: { credentialId: 'cred-1', clientDataJSON: 'c', authenticatorData: 'a', signature: 's' } };
const PASSKEY = { id: 'cred-1', name: 'Phone', createdAt: '2026-12-01T00:00:00.000Z', alg: -7, spki: 'MFkw' };
const sha256 = (text) => crypto.createHash('sha256').update(text).digest('hex');

// deviceLane is the stand-in server. It records every request and refuses what
// the real lane refuses.
async function deviceLane(t) {
  const lane = { requests: [], keys: new Set([KEY]), folders: new Map(), links: new Map(), sends: new Map(), failAck: 0, dropLinks: 0, passkeys: [PASSKEY] };
  lane.setFolder = (id, on) => {
    lane.folders.set(id, on);
    if (!on) lane.links.delete(id);
  };
  const server = http.createServer((req, res) => {
    let raw = '';
    req.on('data', (chunk) => { raw += chunk; });
    req.on('end', () => {
      const body = raw ? JSON.parse(raw) : undefined;
      lane.requests.push({ method: req.method, url: req.url, body, key: req.headers['x-api-key'], protocol: req.headers['x-sync-protocol'], account: req.headers['x-sync-account-id'] });
      const send = (status, value) => { res.writeHead(status, { 'content-type': 'application/json' }); res.end(JSON.stringify(value)); };
      const fail = (status, code) => send(status, { msg: code, msgType: 'error', code });
      if (!lane.keys.has(req.headers['x-api-key'])) return fail(401, 'unauthorized');
      let m;
      if (req.method === 'PUT' && (m = req.url.match(/^\/_\/sync\/agent\/folders\/(\d+)$/))) {
        if (typeof body?.on !== 'boolean') return fail(400, 'invalid_request');
        if (lane.nested === Number(m[1])) return fail(409, 'nested_folder');
        if (lane.ineligible === Number(m[1])) return fail(403, 'not_eligible');
        lane.setFolder(Number(m[1]), body.on);
        return send(200, { folder: { nodeId: Number(m[1]), on: body.on } });
      }
      if (req.method === 'PUT' && (m = req.url.match(/^\/_\/sync\/agent\/folders\/(\d+)\/links$/))) {
        const links = body?.links;
        if (!Array.isArray(links) || links.some((l) => !Number.isSafeInteger(l.nodeId) || !BINDING_RE.test(l.binding) || Object.keys(l).length !== 2)) return fail(400, 'invalid_request');
        if (lane.folders.get(Number(m[1])) !== true) return fail(409, 'folder_off');
        lane.links.set(Number(m[1]), links);
        if (lane.dropLinks > 0) { lane.dropLinks -= 1; return req.socket.destroy(); }
        return send(200, { links: links.length, skipped: [] });
      }
      if (req.method === 'GET' && req.url === '/_/sync/agent/passkeys') {
        return lane.passkeys ? send(200, { passkeys: lane.passkeys }) : fail(503, 'unavailable');
      }
      if (req.method === 'GET' && req.url === '/_/sync/agent/sends') {
        const sends = [...lane.sends.values()].filter((s) => s.status === 'pending')
          .map((s) => ({ id: s.id, nodeId: s.nodeId, binding: s.binding, action: s.action, etag: s.etag, waitReason: s.waitReason, expiresAt: s.expiresAt }));
        return send(200, { sends });
      }
      if (req.method === 'POST' && (m = req.url.match(/^\/_\/sync\/agent\/sends\/([^/]+)\/lease$/))) {
        const s = lane.sends.get(m[1]);
        if (!s) return fail(404, 'not_found');
        if (s.status !== 'pending') return fail(409, s.status === 'leased' ? 'leased' : 'already_final');
        s.status = 'leased';
        s.lease = crypto.randomBytes(8).toString('hex');
        return send(200, { send: { id: s.id, nodeId: s.nodeId, binding: s.binding, action: s.action, etag: s.etag, contentSha256: s.contentSha256, expiresAt: s.expiresAt, commitment: s.commitment, proof: s.proof }, lease: s.lease, leaseExpiresAt: s.expiresAt });
      }
      if (req.method === 'POST' && (m = req.url.match(/^\/_\/sync\/agent\/sends\/([^/]+)\/ack$/))) {
        const s = lane.sends.get(m[1]);
        const { lease, outcome, code } = body || {};
        if (typeof lease !== 'string' || !(outcome === 'delivered' ? code === undefined : outcome === 'deferred' ? DEFER.has(code) : outcome === 'refused' && REFUSALS.has(code))) return fail(400, 'invalid_request');
        if (lane.failAck > 0) { lane.failAck -= 1; return fail(503, 'unavailable'); }
        if (!s) return fail(404, 'not_found');
        if (s.lease !== lease) return fail(409, 'lease_lost');
        if (outcome === 'deferred') Object.assign(s, { status: 'pending', waitReason: code, lease: null });
        else Object.assign(s, { status: outcome, code: code ?? null });
        return send(200, { send: { id: s.id, status: s.status } });
      }
      return fail(404, 'not_found');
    });
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => new Promise((resolve) => server.close(resolve)));
  lane.url = `http://127.0.0.1:${server.address().port}`;
  lane.waiting = (overrides = {}) => {
    const s = { id: SEND, nodeId: 11, binding: BINDING, action: 'answers', etag: 'etag-1', waitReason: null, expiresAt: '2026-12-19T00:00:00.000Z', status: 'pending', contentSha256: '', ...PRESS, ...overrides };
    lane.sends.set(s.id, s);
    return s;
  };
  lane.calls = (method, pattern) => lane.requests.filter((r) => r.method === method && pattern.test(r.url));
  return lane;
}

// fixture is one personal session: a folder on disk with forms/q.html, the node
// map that names it, the stand-in server, and a Go that answers its wanted state
// and records each Send it is asked to relay.
async function fixture(t, { goAnswer = { outcome: 'delivered', via: 'message' }, conflicts = [] } = {}) {
  const lane = await deviceLane(t);
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), 'agent-remote-'));
  t.after(() => fs.rmSync(folder, { recursive: true, force: true }));
  fs.mkdirSync(path.join(folder, 'forms'));
  const html = '<html><body>answers</body></html>';
  fs.writeFileSync(path.join(folder, 'forms', 'q.html'), html);
  const repo = new Map([['10', { type: 'folder', path: 'forms' }], ['11', { type: 'site', path: 'forms/q.html' }], ['12', { type: 'folder', path: 'later-moved' }]]);
  const engine = { conn: { serverUrl: lane.url, syncBase: '/_/sync', apiKey: KEY, accountId: 7, protocol: 2 }, repo, syncFolder: folder };
  const f = {
    lane, folder, html, engine, go: [],
    wanted: { sessionId: 's1', rootId: 'root-1', folders: [{ rel: 'forms', on: true }], links: [{ folder: 'forms', rel: 'forms/q.html', binding: BINDING }, { folder: 'forms', rel: 'forms/new.html', binding: BINDING }] },
    sends: () => f.go.filter((call) => call.pathname === '/v1/agent/remote-send'),
  };
  const goCall = async (method, pathname, body) => {
    f.go.push({ method, pathname, body });
    if (pathname === '/v1/agent/remote-wanted') return typeof f.wanted === 'function' ? f.wanted() : f.wanted;
    if (pathname === '/v1/agent/remote-passkeys') return {};
    if (typeof goAnswer === 'function') return goAnswer(body, f);
    if (goAnswer instanceof Error) throw goAnswer;
    return goAnswer;
  };
  f.agent = createAgentRemote({
    goCall, sessionFor: (id) => (id === 's1' ? { engine, rootId: 'root-1', conflicts } : null), wakeMs: 5, pollMs: 60_000, sendTimeoutMs: 200, wantedTimeoutMs: 200,
  });
  t.after(() => f.agent.stop());
  return f;
}

// goInOrder stands in for Go's order: a Send with a receipt is answered from it,
// a Send the service holds back waits with that code, a Send whose bytes on disk
// are not the sent version waits as syncing, and any other Send is delivered and
// gets a receipt.
const goInOrder = (receipts = new Map()) => (body, f) => {
  if (receipts.has(body.sendId)) return receipts.get(body.sendId);
  if (body.wait) return { outcome: 'deferred', code: body.wait };
  const bytes = fs.readFileSync(path.join(f.folder, ...body.rel.split('/')));
  if (sha256(bytes) !== body.contentSha256) return { outcome: 'deferred', code: 'syncing' };
  const answer = { outcome: 'delivered', via: 'message' };
  receipts.set(body.sendId, answer);
  return answer;
};

test('switches the folder on and sends only node ids and bindings for files the node map has', async (t) => {
  // Bug it catches: a path or a file with no node reaching hyperclay.com, or links sent before the folder is on.
  const f = await fixture(t);
  await f.agent.run();
  assert.deepEqual(f.lane.calls('PUT', /\/folders\/10$/).map((r) => r.body), [{ on: true }]);
  assert.deepEqual(f.lane.links.get(10), [{ nodeId: 11, binding: BINDING }]);
  const put = f.lane.calls('PUT', /\/folders\/10\/links$/)[0];
  assert.equal(put.protocol, '2');
  assert.equal(put.account, '7');
  assert.deepEqual(f.agent.report(), { sessionId: 's1', folders: [{ rel: 'forms', state: 'on', code: null, waiting: 0 }] });
});

test('with no personal session Go wants nothing and hyperclay.com is never asked', async (t) => {
  // Bug it catches: listing or leasing Sends for a computer that cannot deliver them,
  // or Settings still showing a folder on after the personal session stopped.
  const f = await fixture(t);
  const none = { sessionId: '', rootId: '', folders: [], links: [] };
  f.wanted = none;
  await f.agent.run();
  assert.equal(f.lane.requests.length, 0);
  assert.equal(f.agent.report(), null);

  const later = await fixture(t);
  await later.agent.run();
  assert.equal(later.agent.report().folders[0].state, 'on');
  later.wanted = none;
  const asked = later.lane.requests.length;
  await later.agent.run();
  assert.equal(later.lane.requests.length, asked);
  assert.equal(later.agent.report(), null);
});

test('a folder with no node yet waits as pending and is never switched', async (t) => {
  // Bug it catches: switching on a folder the server has not created, or reporting it on.
  const f = await fixture(t);
  f.wanted = { ...f.wanted, folders: [{ rel: 'not-uploaded', on: true }], links: [] };
  await f.agent.run();
  assert.equal(f.lane.calls('PUT', /\/folders\//).length, 0);
  assert.deepEqual(f.agent.report().folders, [{ rel: 'not-uploaded', state: 'pending', code: 'not-uploaded', waiting: 0 }]);
});

test('a refusal from the lane is the folder error, with its code', async (t) => {
  // Bug it catches: a nested folder shown as on.
  const f = await fixture(t);
  f.lane.nested = 10;
  await f.agent.run();
  assert.deepEqual(f.agent.report().folders, [{ rel: 'forms', state: 'error', code: 'nested_folder', waiting: 0 }]);
  assert.equal(f.lane.calls('PUT', /\/links$/).length, 0);
});

test('links refused folder_off switch the folder on again on the next pass', async (t) => {
  // Bug it catches: a folder another computer switched off staying off here while Settings shows it on.
  const f = await fixture(t);
  await f.agent.run();
  f.lane.folders.set(10, false);
  f.engine.repo.set('13', { type: 'site', path: 'forms/new.html' });
  await f.agent.run();
  assert.deepEqual(f.agent.report().folders, [{ rel: 'forms', state: 'pending', code: 'folder_off', waiting: 0 }]);
  await f.agent.run();
  assert.equal(f.lane.folders.get(10), true);
  assert.deepEqual(f.lane.links.get(10), [{ nodeId: 11, binding: BINDING }, { nodeId: 13, binding: BINDING }]);
  assert.equal(f.agent.report().folders[0].state, 'on');
});

test('delivers a Send whose disk bytes are the sent version, through Go once, and acknowledges it delivered', async (t) => {
  // Bug it catches: Go called with anything the server chose (a path), or the ack sent before Go answers.
  const f = await fixture(t);
  f.lane.waiting({ contentSha256: sha256(f.html) });
  await f.agent.run();
  assert.equal(f.sends().length, 1);
  assert.deepEqual(f.sends()[0], { method: 'POST', pathname: '/v1/agent/remote-send', body: { v: 1, sendId: SEND, rootId: 'root-1', rel: 'forms/q.html',
    nodeId: 11, folderNodeId: 10, binding: BINDING, action: 'answers', contentSha256: sha256(f.html), ...PRESS } });
  const acks = f.lane.calls('POST', /\/ack$/);
  assert.equal(acks.length, 1);
  assert.deepEqual(Object.keys(acks[0].body).sort(), ['lease', 'outcome']);
  assert.equal(f.lane.sends.get(SEND).status, 'delivered');
});

test('hands Go the owner\u2019s passkeys before any Send, and leaves Go\u2019s list alone when hyperclay.com cannot list them', async (t) => {
  // Bug it catches: Go checking a press against a list that missed a passkey the owner just added, or an
  // unreadable list sent to Go as empty, which would forget every passkey the person trusted.
  const f = await fixture(t);
  f.lane.waiting({ contentSha256: sha256(f.html) });
  await f.agent.run();
  const order = f.go.map((call) => call.pathname).filter((p) => p !== '/v1/agent/remote-wanted');
  assert.deepEqual(order, ['/v1/agent/remote-passkeys', '/v1/agent/remote-send']);
  assert.deepEqual(f.go.find((call) => call.pathname === '/v1/agent/remote-passkeys').body,
    { v: 1, passkeys: [{ id: 'cred-1', name: 'Phone', alg: -7, spki: 'MFkw', added: '2026-12-01T00:00:00.000Z' }] });

  const offline = await fixture(t);
  offline.lane.passkeys = null;
  offline.lane.waiting({ contentSha256: sha256(offline.html) });
  await offline.agent.run();
  assert.equal(offline.go.filter((call) => call.pathname === '/v1/agent/remote-passkeys').length, 0);
});

test('hands Go the owner\u2019s passkeys even when no folder is switched on', async (t) => {
  // Bug it catches: Settings showing an empty trusted-passkeys list until a folder is on and a pass
  // has run, and a passkey removed while every folder is off staying listed as trusted.
  const f = await fixture(t);
  f.wanted = { sessionId: 's1', rootId: 'root-1', folders: [{ rel: 'forms', on: false }], links: [] };
  await f.agent.run();
  const listed = f.go.filter((call) => call.pathname === '/v1/agent/remote-passkeys');
  assert.equal(listed.length, 1);
  assert.deepEqual(listed[0].body,
    { v: 1, passkeys: [{ id: 'cred-1', name: 'Phone', alg: -7, spki: 'MFkw', added: '2026-12-01T00:00:00.000Z' }] });
});

test('bytes still arriving go to Go, which defers the Send as syncing, and the file is never touched', async (t) => {
  // Bug it catches: delivering an older version, rewriting the file to match, or the
  // service deferring on its own so Go never answers a Send that has a receipt.
  const f = await fixture(t, { goAnswer: goInOrder() });
  f.lane.waiting({ contentSha256: sha256('<html><body>newer answers</body></html>') });
  await f.agent.run();
  assert.equal(f.sends().length, 1);
  assert.equal(f.sends()[0].body.wait, undefined);
  assert.equal(f.lane.sends.get(SEND).status, 'pending');
  assert.equal(f.lane.sends.get(SEND).waitReason, 'syncing');
  assert.equal(fs.readFileSync(path.join(f.folder, 'forms', 'q.html'), 'utf8'), f.html);
});

test('a held sync conflict goes to Go held as sync_conflict, and Go defers it', async (t) => {
  // Bug it catches: delivering while the computer and hyperclay.com disagree about the
  // file, or deferring without asking Go, so a delivered Send waits on the conflict.
  const f = await fixture(t, { goAnswer: goInOrder(), conflicts: [{ path: 'forms/q.html', kind: 'content' }] });
  f.lane.waiting({ contentSha256: sha256('<html><body>answers</body></html>') });
  await f.agent.run();
  assert.equal(f.sends().length, 1);
  assert.equal(f.sends()[0].body.wait, 'sync_conflict');
  assert.equal(f.lane.sends.get(SEND).waitReason, 'sync_conflict');
});

test('a Send for a file the node map or the disk does not have yet goes to Go held as syncing', async (t) => {
  // Bug it catches: refusing a Send for a form that is still downloading, or deferring
  // it without asking Go.
  const later = '0b1c2d3e-4f50-4a61-9b72-c3d4e5f60718';
  const f = await fixture(t, { goAnswer: goInOrder() });
  f.engine.repo.set('13', { type: 'site', path: 'forms/new.html' });
  f.lane.waiting({ nodeId: 99, contentSha256: sha256(f.html) });
  f.lane.waiting({ id: later, nodeId: 13, contentSha256: sha256(f.html) });
  await f.agent.run();
  const asked = new Map(f.sends().map((call) => [call.body.sendId, call.body]));
  assert.deepEqual([asked.get(SEND).rel, asked.get(SEND).wait], ['', 'syncing']);
  assert.deepEqual([asked.get(later).rel, asked.get(later).wait], ['forms/new.html', 'syncing']);
  assert.equal(f.lane.sends.get(SEND).waitReason, 'syncing');
  assert.equal(f.lane.sends.get(later).waitReason, 'syncing');
});

test("a delivered Send leased again after its file changed is acknowledged delivered from Go's receipt", async (t) => {
  // Bug it catches: the service deferring on its own byte check before Go reads the
  // receipt, so a Send the agent already has waits as syncing once the file changes.
  const deliver = goInOrder();
  let lost = true;
  const f = await fixture(t, { goAnswer: (body, f) => {
    const answer = deliver(body, f);
    if (lost) Object.assign(f.lane.sends.get(body.sendId), { status: 'pending', lease: null });
    lost = false;
    return answer;
  } });
  f.lane.waiting({ contentSha256: sha256(f.html) });
  await f.agent.run();
  assert.equal(f.lane.sends.get(SEND).status, 'pending');
  fs.writeFileSync(path.join(f.folder, 'forms', 'q.html'), '<html><body>answers, then the agent marked it read</body></html>');
  await f.agent.run();
  assert.equal(f.sends().length, 2);
  assert.equal(f.lane.sends.get(SEND).status, 'delivered');
});

test('a Send for a form this install never linked is neither leased nor counted', async (t) => {
  // Bug it catches: two computers on one sync key, where one leases a Send for a form
  // bound on the other and Go here refuses it not_bound for good.
  const f = await fixture(t);
  f.lane.waiting({ binding: 'c'.repeat(32), contentSha256: sha256(f.html) });
  await f.agent.run();
  assert.equal(f.lane.calls('POST', /\/lease$/).length, 0);
  assert.equal(f.sends().length, 0);
  assert.equal(f.lane.sends.get(SEND).status, 'pending');
  assert.equal(f.agent.report().folders[0].waiting, 0);
});

test('links are sent again after a refused upload once the folder is switched on again', async (t) => {
  // Bug it catches: another computer switches the folder off, which clears its links,
  // a link change here is refused folder_off, the change is undone, and the links the
  // service sent before are taken as still on hyperclay.com, so no Send reaches the form.
  const f = await fixture(t);
  await f.agent.run();
  f.lane.setFolder(10, false);
  f.engine.repo.set('13', { type: 'site', path: 'forms/new.html' });
  await f.agent.run();
  assert.equal(f.agent.report().folders[0].code, 'folder_off');
  f.engine.repo.delete('13');
  await f.agent.run();
  assert.equal(f.lane.folders.get(10), true);
  assert.deepEqual(f.lane.links.get(10), [{ nodeId: 11, binding: BINDING }]);
});

test('links whose answer was lost are sent again even when they change back', async (t) => {
  // Bug it catches: hyperclay.com keeps a link the answer to was lost, the link is
  // undone here, and the earlier links are taken as sent, so the server keeps offering
  // a form this computer no longer delivers to.
  const f = await fixture(t);
  await f.agent.run();
  f.engine.repo.set('13', { type: 'site', path: 'forms/new.html' });
  f.lane.dropLinks = 1;
  await f.agent.run();
  assert.equal(f.lane.links.get(10).length, 2);
  f.engine.repo.delete('13');
  await f.agent.run();
  assert.deepEqual(f.lane.links.get(10), [{ nodeId: 11, binding: BINDING }]);
});

test('a new sync key switches the folders and sends the links again', async (t) => {
  // Bug it catches: connecting another key or account, after which the folders and
  // links sent with the old key are taken as sent, so hyperclay.com never offers the form.
  const f = await fixture(t);
  await f.agent.run();
  const other = `hcsk_${'e'.repeat(64)}`;
  f.lane.keys = new Set([other]);
  f.lane.folders.clear();
  f.lane.links.clear();
  f.engine.conn = { ...f.engine.conn, apiKey: other };
  await f.agent.run();
  assert.equal(f.lane.folders.get(10), true);
  assert.deepEqual(f.lane.links.get(10), [{ nodeId: 11, binding: BINDING }]);
});

test('a folder refused nested_folder or not_eligible is not asked again until its switch changes or a forced pass', async (t) => {
  // Bug it catches: a refusal that cannot change asked again on every pass, every few seconds, for good.
  for (const [field, code] of [['nested', 'nested_folder'], ['ineligible', 'not_eligible']]) {
    const f = await fixture(t);
    f.lane[field] = 10;
    await f.agent.run();
    await f.agent.run();
    const switches = () => f.lane.calls('PUT', /\/folders\/10$/).length;
    assert.equal(switches(), 1, code);
    assert.deepEqual(f.agent.report().folders, [{ rel: 'forms', state: 'error', code, waiting: 0 }]);
    f.agent.live();
    for (let i = 0; i < 100 && switches() === 1; i += 1) await new Promise((resolve) => setTimeout(resolve, 10));
    assert.equal(switches(), 2, code);
    delete f.lane[field];
    f.wanted = { ...f.wanted, folders: [{ rel: 'forms', on: false }] };
    await f.agent.run();
    f.wanted = { ...f.wanted, folders: [{ rel: 'forms', on: true }] };
    await f.agent.run();
    assert.equal(f.agent.report().folders[0].state, 'on', code);
  }
});

test("Go's refusal is acknowledged with its code, and Go's silence leaves the Send unacknowledged", async (t) => {
  // Bug it catches: acknowledging delivered when Go refused, or acknowledging anything when Go never answered.
  const refused = await fixture(t, { goAnswer: { outcome: 'refused', code: 'not_bound' } });
  refused.lane.waiting({ contentSha256: sha256(refused.html) });
  await refused.agent.run();
  assert.equal(refused.lane.sends.get(SEND).status, 'refused');
  assert.equal(refused.lane.sends.get(SEND).code, 'not_bound');

  const silent = await fixture(t, { goAnswer: new Error('Go /v1/agent/remote-send answered 503') });
  silent.lane.waiting({ contentSha256: sha256(silent.html) });
  await silent.agent.run();
  assert.equal(silent.sends().length, 1);
  assert.equal(silent.lane.calls('POST', /\/ack$/).length, 0);
  assert.equal(silent.lane.sends.get(SEND).status, 'leased');
});

// ended answers how a pass finished: 'ended', or 'still waiting on Go' after 5 s.
const ended = (agent) => Promise.race([
  agent.run().then(() => 'ended'),
  new Promise((resolve) => setTimeout(() => resolve('still waiting on Go'), 5000).unref()),
]);
const never = () => new Promise(() => {});

test('a Go that never answers a Send leaves it leased and unacknowledged, and the next Send still goes', async (t) => {
  // Bug it catches: one stuck relay holding every Send behind it, or a Send acknowledged
  // refused or delivered while its relay may still be running.
  const stuck = '0b1c2d3e-4f50-4a61-9b72-c3d4e5f60718';
  let answerStuck = never;
  const f = await fixture(t, { goAnswer: (body) => (body.sendId === stuck ? answerStuck() : { outcome: 'delivered', via: 'message' }) });
  f.lane.waiting({ id: stuck, contentSha256: sha256(f.html) });
  f.lane.waiting({ contentSha256: sha256(f.html) });
  assert.equal(await ended(f.agent), 'ended');
  assert.equal(f.lane.calls('POST', new RegExp(`/sends/${stuck}/ack$`)).length, 0);
  assert.equal(f.lane.sends.get(stuck).status, 'leased');
  assert.equal(f.lane.sends.get(SEND).status, 'delivered');

  await f.agent.run();
  assert.equal(f.sends().filter((call) => call.body.sendId === stuck).length, 1);

  answerStuck = () => ({ outcome: 'refused', code: 'delivery_uncertain' });
  Object.assign(f.lane.sends.get(stuck), { status: 'pending', lease: null });
  await f.agent.run();
  assert.equal(f.lane.sends.get(stuck).status, 'refused');
  assert.equal(f.lane.sends.get(stuck).code, 'delivery_uncertain');
});

test('a Go that does not say what it wants in time ends the pass and leaves Settings as it was', async (t) => {
  // Bug it catches: a stuck Go holding every pass forever, or a late answer read as
  // "no personal session", which blanks every folder's state in Settings.
  const f = await fixture(t);
  await f.agent.run();
  const before = f.agent.report();
  assert.equal(before.folders[0].state, 'on');
  f.wanted = never;
  const asked = f.lane.requests.length;
  assert.equal(await ended(f.agent), 'ended');
  assert.equal(f.lane.requests.length, asked);
  assert.deepEqual(f.agent.report(), before);
});

test('an acknowledgement that does not arrive is sent again with the same lease on the next pass', async (t) => {
  // Bug it catches: dropping a delivered outcome, so the Send waits and is leased and relayed again.
  const f = await fixture(t);
  f.lane.waiting({ contentSha256: sha256(f.html) });
  f.lane.failAck = 1;
  await f.agent.run();
  assert.equal(f.lane.sends.get(SEND).status, 'leased');
  const lease = f.lane.sends.get(SEND).lease;
  await f.agent.run();
  const acks = f.lane.calls('POST', /\/ack$/);
  assert.equal(acks.length, 2);
  assert.equal(acks[1].body.lease, lease);
  assert.equal(f.lane.sends.get(SEND).status, 'delivered');
  assert.equal(f.sends().length, 1);
});

test('the agent/sends-waiting signal for this session wakes a pass', async (t) => {
  // Bug it catches: the signal handler not registered, so a Send waits for the timer.
  const f = await fixture(t);
  await f.agent.run();
  const before = f.lane.calls('GET', /\/sends$/).length;
  const result = await dispatchControlEnvelope({ type: SIGNAL, v: 1, payload: {} }, { engine: f.engine, baseDir: f.folder });
  assert.equal(result.applied, true);
  for (let i = 0; i < 100 && f.lane.calls('GET', /\/sends$/).length === before; i += 1) {
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  assert.ok(f.lane.calls('GET', /\/sends$/).length > before);
});

test('switching off sends on false and reports the folder off', async (t) => {
  // Bug it catches: an off switch that never reaches hyperclay.com, so the form stays offered.
  const f = await fixture(t);
  await f.agent.run();
  f.wanted = { ...f.wanted, folders: [{ rel: 'forms', on: false }], links: [] };
  await f.agent.run();
  assert.equal(f.lane.folders.get(10), false);
  assert.deepEqual(f.agent.report().folders, [{ rel: 'forms', state: 'off', code: null, waiting: 0 }]);
});

test('counts waiting Sends per switched-on folder for the settings row', async (t) => {
  // Bug it catches: a count that includes Sends of files outside the folder.
  const f = await fixture(t, { goAnswer: new Error('Go is busy') });
  f.lane.waiting({ contentSha256: sha256(f.html) });
  f.lane.waiting({ id: '0b1c2d3e-4f50-4a61-9b72-c3d4e5f60718', nodeId: 77, contentSha256: 'x' });
  await f.agent.run();
  assert.deepEqual(f.agent.report().folders, [{ rel: 'forms', state: 'on', code: null, waiting: 1 }]);
});

test('a lost acknowledgement is sent before anything that can refuse the Send', async (t) => {
  // Bug it catches: an ack for a delivered Send sent after the links change, so a Send the
  // agent already has is refused already_final and the page says it was not delivered.
  const f = await fixture(t);
  f.lane.waiting({ contentSha256: sha256(f.html) });
  f.lane.failAck = 1;
  await f.agent.run();
  assert.equal(f.lane.sends.get(SEND).status, 'leased');
  f.wanted = { ...f.wanted, links: [{ folder: 'forms', rel: 'forms/q.html', binding: 'c'.repeat(32) }] };
  const before = f.lane.requests.length;
  await f.agent.run();
  const second = f.lane.requests.slice(before);
  const ackAt = second.findIndex((r) => r.method === 'POST' && /\/ack$/.test(r.url));
  const linksAt = second.findIndex((r) => r.method === 'PUT' && /\/links$/.test(r.url));
  assert.ok(ackAt >= 0 && linksAt >= 0, 'the ack and the links change are both sent');
  assert.ok(ackAt < linksAt, `the ack (${ackAt}) came after the links change (${linksAt})`);
  assert.equal(f.lane.sends.get(SEND).status, 'delivered');
});

test('the waiting count drops once a Send settles', async (t) => {
  // Bug it catches: Settings showing "1 waiting" for a minute after the Send reached the agent.
  const f = await fixture(t);
  f.lane.waiting({ contentSha256: sha256(f.html) });
  await f.agent.run();
  assert.equal(f.lane.sends.get(SEND).status, 'delivered');
  assert.equal(f.agent.report().folders[0].waiting, 0);
});
