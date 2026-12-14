'use strict';

// Send from hyperclay.com, the service's half (the device lane is hyperclay's
// /_/sync/agent). Before each pass the service asks Go what it wants: the personal
// session, its folders with their switch, and the forms bound to an agent session
// here. It switches the folders on hyperclay.com, sends the links by node id, and
// lists, leases and acknowledges the Sends waiting for this install's links. It
// hands Go every Send it leases, naming the file only by the served root and the
// slash path its own node map holds, with what sync holds the Send back for; Go
// answers from its receipt first and checks the bytes itself. It never writes a
// file to make a Send fit.

const crypto = require('crypto');
const fs = require('fs/promises');
const path = require('path');
const { syncUrl, authHeaders } = require('./local/src/sync-engine/api-client.js');
const { registerControlHandler } = require('./local/src/sync-engine/control-lane.js');

const SIGNAL = 'agent/sends-waiting';
const POLL_MS = Number(process.env.HTMLCLAY_AGENT_POLL_MS) > 0 ? Number(process.env.HTMLCLAY_AGENT_POLL_MS) : 60 * 1000;
const WAKE_MS = 2000;
// How long the service waits for Go. A Send's answer comes once its relay ends,
// and the longest relay is a Claude Code relay that fails at its 150 s limit and
// then reopens the session in the background, up to 60 s more
// (internal/sessions/relay.go); 30 s more covers finding the session, the page
// gate and the receipt writes. The wanted state is two file reads.
const GO_SEND_MS = 240 * 1000;
const GO_WANTED_MS = 15 * 1000;
const OUTCOMES = new Set(['delivered', 'deferred', 'refused']);
// A folder switch hyperclay.com refuses for good: it is not tried again until the
// switch changes or a forced pass.
const SETTLED_REFUSALS = new Set(['not_eligible', 'nested_folder']);

const live = new Set();
registerControlHandler(SIGNAL, (payload, ctx) => {
  if (ctx.v !== 1) return false;
  for (const agent of live) agent.signal(ctx.engine);
  return true;
});

const sha256 = (text) => crypto.createHash('sha256').update(text).digest('hex');

// accountOf names the server, account and key a connection uses, so links sent
// with one key are never taken as sent with the next.
const accountOf = (conn) => sha256(`${conn.serverUrl}\n${conn.accountId}\n${conn.apiKey}`);

const onDisk = (folder, rel) => fs.stat(path.join(folder, ...rel.split('/'))).then(() => true, () => false);

// withTimeout stops waiting for a call to Go after ms. The call itself runs on: a
// relay Go started ends and records its receipt, and the receipt answers the
// Send's next lease.
function withTimeout(promise, ms, message) {
  let timer = null;
  const timeout = new Promise((resolve, reject) => {
    timer = setTimeout(() => reject(new Error(message)), ms);
    timer.unref?.();
  });
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer));
}

// lane is one device lane request. It answers the status and the JSON body and
// throws only when the server could not be reached.
async function lane(conn, method, suffix, body) {
  const init = { method, headers: authHeaders(conn, body === undefined ? {} : { 'Content-Type': 'application/json' }) };
  if (body !== undefined) init.body = JSON.stringify(body);
  const response = await fetch(syncUrl(conn, `/agent${suffix}`), init);
  let data = {};
  try {
    data = (await response.json()) || {};
  } catch {
    data = {};
  }
  return { status: response.status, data };
}

// nodeIndex maps each slash path the engine's node map holds to its node.
function nodeIndex(engine) {
  const index = new Map();
  for (const [id, entry] of engine.repo.entries()) {
    if (entry && entry.path) index.set(entry.path, { id: Number(id), type: entry.type });
  }
  return index;
}

const inside = (rel, folder) => rel.startsWith(`${folder}/`);

// readWanted asks Go for its wanted state, or null when no personal session can
// take a Send. It throws when Go did not answer, in time or at all.
async function readWanted(goCall, ms) {
  const next = await withTimeout(goCall('POST', '/v1/agent/remote-wanted', { v: 1 }), ms, 'Go did not answer remote-wanted in time');
  if (!next || typeof next.sessionId !== 'string' || next.sessionId === '' || typeof next.rootId !== 'string' ||
    !Array.isArray(next.folders) || !Array.isArray(next.links)) return null;
  return {
    sessionId: next.sessionId,
    rootId: next.rootId,
    folders: next.folders.filter((f) => f && typeof f.rel === 'string' && typeof f.on === 'boolean'),
    links: next.links.filter((l) => l && typeof l.folder === 'string' && typeof l.rel === 'string' && typeof l.binding === 'string'),
  };
}

// createAgentRemote runs one install's half of Send from hyperclay.com. goCall
// reaches Go's control listener; sessionFor answers a running session's engine,
// root id and held conflicts; onChange asks for a sync report.
function createAgentRemote({
  goCall, sessionFor, onChange = () => {}, pollMs = POLL_MS, wakeMs = WAKE_MS, sendTimeoutMs = GO_SEND_MS, wantedTimeoutMs = GO_WANTED_MS,
}) {
  let wanted = null;
  let folders = new Map();
  let waiting = new Map();
  const sentLinks = new Map();
  let sentFor = null;
  const unacked = new Map();
  let running = null;
  let again = false;
  let refresh = false;
  let wakeTimer = null;
  let pollTimer = null;
  let stopped = false;

  function setFolder(rel, state, code = null) {
    const before = folders.get(rel);
    if (before && before.state === state && before.code === code) return;
    folders.set(rel, { rel, state, code });
    onChange();
  }

  function current() {
    if (!wanted) return null;
    const session = sessionFor(wanted.sessionId);
    return session && session.engine && session.engine.repo && session.rootId === wanted.rootId ? session : null;
  }

  async function reconcile(session, force) {
    const { engine } = session;
    const nodes = nodeIndex(engine);
    for (const folder of wanted.folders) {
      const before = folders.get(folder.rel);
      const settled = before && (before.state === (folder.on ? 'on' : 'off') ||
        (folder.on && before.state === 'error' && SETTLED_REFUSALS.has(before.code)));
      const node = nodes.get(folder.rel);
      if (!node || node.type !== 'folder') {
        setFolder(folder.rel, folder.on ? 'pending' : 'off', folder.on ? 'not-uploaded' : null);
        continue;
      }
      if (settled && !force) continue;
      sentLinks.delete(folder.rel);
      let answer;
      try {
        answer = await lane(engine.conn, 'PUT', `/folders/${node.id}`, { on: folder.on });
      } catch {
        setFolder(folder.rel, 'pending', 'offline');
        continue;
      }
      if (answer.status === 200 && answer.data.folder) {
        setFolder(folder.rel, answer.data.folder.on ? 'on' : 'off');
      } else {
        setFolder(folder.rel, 'error', answer.data.code || `http-${answer.status}`);
      }
    }
    for (const folder of wanted.folders) {
      const node = nodes.get(folder.rel);
      if (!folder.on || !node || (folders.get(folder.rel) || {}).state !== 'on') continue;
      const links = wanted.links
        .filter((link) => link.folder === folder.rel && inside(link.rel, folder.rel))
        .map((link) => ({ node: nodes.get(link.rel), binding: link.binding }))
        .filter((link) => link.node && link.node.type === 'site')
        .map((link) => ({ nodeId: link.node.id, binding: link.binding }));
      const fingerprint = JSON.stringify(links);
      if (!force && sentLinks.get(folder.rel) === fingerprint) continue;
      sentLinks.delete(folder.rel);
      try {
        const answer = await lane(engine.conn, 'PUT', `/folders/${node.id}/links`, { links });
        if (answer.status === 200) sentLinks.set(folder.rel, fingerprint);
        else if (answer.data.code === 'folder_off') setFolder(folder.rel, 'pending', 'folder_off');
        else if (answer.data.code) setFolder(folder.rel, 'error', answer.data.code);
      } catch {
        // Offline, or the answer was lost: the next pass sends the links again.
      }
    }
  }

  async function ack(conn, id, body) {
    try {
      const answer = await lane(conn, 'POST', `/sends/${encodeURIComponent(id)}/ack`, body);
      if (answer.status === 200 || answer.status === 409 || answer.status === 404) {
        unacked.delete(id);
        return;
      }
    } catch {
      // Kept below and sent again on the next pass, with the same lease.
    }
    unacked.set(id, body);
  }

  async function deliverOne(session, item) {
    const { engine, conflicts = [] } = session;
    let leased;
    try {
      leased = await lane(engine.conn, 'POST', `/sends/${encodeURIComponent(item.id)}/lease`);
    } catch {
      return false;
    }
    if (leased.status !== 200 || !leased.data.send || typeof leased.data.lease !== 'string') return false;
    const { send, lease } = leased.data;
    const entry = engine.repo.get(String(send.nodeId));
    const rel = entry && entry.type === 'site' && typeof entry.path === 'string' ? entry.path : '';
    const folder = rel && wanted.folders.find((f) => f.on && inside(rel, f.rel));
    const folderNode = folder && nodeIndex(engine).get(folder.rel);
    let wait = null;
    if (!rel) wait = 'syncing';
    else if (conflicts.some((conflict) => conflict && conflict.path === rel)) wait = 'sync_conflict';
    else if (!(await onDisk(engine.syncFolder, rel))) wait = 'syncing';
    let answer;
    try {
      answer = await withTimeout(goCall('POST', '/v1/agent/remote-send', {
        v: 1, sendId: send.id, rootId: wanted.rootId, rel, nodeId: send.nodeId, folderNodeId: folderNode ? folderNode.id : 0,
        binding: send.binding, action: send.action, contentSha256: send.contentSha256, commitment: send.commitment, proof: send.proof,
        ...(wait ? { wait } : {}),
      }), sendTimeoutMs, 'Go did not answer remote-send in time');
    } catch (error) {
      console.error('[htmlclay-service] remote send: Go did not answer:', error && error.message);
      return false;
    }
    if (!answer || !OUTCOMES.has(answer.outcome)) return false;
    const body = { lease, outcome: answer.outcome };
    if (answer.outcome !== 'delivered') body.code = answer.code;
    await ack(engine.conn, send.id, body);
    return answer.outcome !== 'deferred';
  }

  // The owner's passkeys as hyperclay.com lists them now. Go keeps which of them
  // the person trusts on this computer and checks every Send's press against
  // those, so a list that could not be read leaves Go's list as it was.
  async function listPasskeys(conn) {
    let listed;
    try {
      listed = await lane(conn, 'GET', '/passkeys');
    } catch {
      return;
    }
    if (listed.status !== 200 || !Array.isArray(listed.data.passkeys)) return;
    const passkeys = listed.data.passkeys
      .filter((key) => key && typeof key.id === 'string' && typeof key.spki === 'string' && Number.isInteger(key.alg))
      .map((key) => ({ id: key.id, name: typeof key.name === 'string' ? key.name : '', alg: key.alg, spki: key.spki,
        added: typeof key.createdAt === 'string' ? key.createdAt : '' }));
    try {
      await withTimeout(goCall('POST', '/v1/agent/remote-passkeys', { v: 1, passkeys }), wantedTimeoutMs,
        'Go did not take the passkeys in time');
    } catch (error) {
      console.error('[htmlclay-service] remote send: Go did not take the passkeys:', error && error.message);
    }
  }

  function forget() {
    if (!folders.size && !waiting.size) return;
    folders = new Map();
    waiting = new Map();
    onChange();
  }

  async function pass() {
    let next;
    try {
      next = await readWanted(goCall, wantedTimeoutMs);
    } catch (error) {
      console.error('[htmlclay-service] remote send: Go did not say what it wants:', error && error.message);
      return;
    }
    if (!next || (wanted && wanted.sessionId !== next.sessionId)) {
      sentLinks.clear();
      forget();
    }
    wanted = next;
    const session = current();
    if (!session) return;
    const account = accountOf(session.engine.conn);
    if (account !== sentFor) {
      sentFor = account;
      sentLinks.clear();
      refresh = true;
    }
    const known = new Set(wanted.folders.map((f) => f.rel));
    for (const rel of [...folders.keys()]) {
      if (!known.has(rel)) {
        folders.delete(rel);
        sentLinks.delete(rel);
        onChange();
      }
    }
    const force = refresh;
    refresh = false;
    for (const [id, body] of [...unacked]) await ack(session.engine.conn, id, body);
    await reconcile(session, force);
    await listPasskeys(session.engine.conn);
    if (![...folders.values()].some((folder) => folder.state === 'on')) {
      if (waiting.size) {
        waiting = new Map();
        onChange();
      }
      return;
    }
    const { engine } = session;
    let listed;
    try {
      listed = await lane(engine.conn, 'GET', '/sends');
    } catch {
      return;
    }
    if (listed.status !== 200 || !Array.isArray(listed.data.sends)) return;
    const mine = new Set(wanted.links.map((link) => link.binding));
    const sends = listed.data.sends.filter((item) => item && typeof item.id === 'string' && mine.has(item.binding));
    const folderOf = (item) => {
      const entry = engine.repo.get(String(item.nodeId));
      return entry && entry.path && wanted.folders.find((f) => f.on && inside(entry.path, f.rel));
    };
    const counts = new Map();
    for (const item of sends) {
      const folder = folderOf(item);
      if (folder) counts.set(folder.rel, (counts.get(folder.rel) || 0) + 1);
    }
    if (JSON.stringify([...counts]) !== JSON.stringify([...waiting])) {
      waiting = new Map(counts);
      onChange();
    }
    let settled = false;
    for (const item of sends) {
      if (stopped) return;
      if (!(await deliverOne(session, item))) continue;
      const folder = folderOf(item);
      if (folder && counts.get(folder.rel) > 0) {
        counts.set(folder.rel, counts.get(folder.rel) - 1);
        settled = true;
      }
    }
    if (settled) {
      waiting = new Map([...counts].filter(([, n]) => n > 0));
      onChange();
    }
  }

  function run() {
    if (stopped) return Promise.resolve();
    if (running) {
      again = true;
      return running;
    }
    running = (async () => {
      do {
        again = false;
        try {
          await pass();
        } catch (error) {
          console.error('[htmlclay-service] remote send pass failed:', error && error.message);
        }
      } while (again && !stopped);
    })().finally(() => {
      running = null;
    });
    return running;
  }

  function wake({ force = false } = {}) {
    if (force) refresh = true;
    if (stopped || wakeTimer) return;
    wakeTimer = setTimeout(() => {
      wakeTimer = null;
      run();
    }, wakeMs);
    wakeTimer.unref?.();
  }

  const agent = {
    // wake runs a pass soon: after Go's configure, and on a file synced.
    wake() {
      wake();
    },
    // live is a session's sync-ready: the folders and links are sent again,
    // then the waiting Sends are listed.
    live() {
      wake({ force: true });
    },
    signal(engine) {
      const session = current();
      if (!session || session.engine === engine) wake();
    },
    run,
    // report is the sync report's agent part, or null with nothing switched.
    report() {
      if (!wanted || !folders.size) return null;
      return {
        sessionId: wanted.sessionId,
        folders: [...folders.values()].map((folder) => ({ ...folder, waiting: waiting.get(folder.rel) || 0 })),
      };
    },
    stop() {
      stopped = true;
      live.delete(agent);
      if (wakeTimer) clearTimeout(wakeTimer);
      if (pollTimer) clearInterval(pollTimer);
      wakeTimer = null;
      pollTimer = null;
    },
  };
  pollTimer = setInterval(() => run(), pollMs);
  pollTimer.unref?.();
  live.add(agent);
  return agent;
}

module.exports = { createAgentRemote, SIGNAL };
