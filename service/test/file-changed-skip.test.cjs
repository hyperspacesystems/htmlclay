'use strict';

// A changed script or stylesheet reaches a served folder's open documents through the service, at
// the address Go names, and never reaches the documents Go says to skip: apps installed from
// somewhere else, which may load only their own uploads.

const test = require('node:test');
const assert = require('node:assert/strict');
const { liveSync } = require('livesync-hyperclay');
const { createRootLive } = require('../local/src/main/utils/root-live.js');

test("Go's file-changed notice skips the documents it names, in any letter case", (t) => {
  const sent = [];
  const { notify, subscribe, unsubscribe } = liveSync;
  liveSync.notify = (channel, payload, opts) => sent.push({ channel, payload, opts });
  liveSync.subscribe = () => {};
  liveSync.unsubscribe = () => {};
  const live = createRootLive({ id: 'apart', kind: 'served' });
  const page = {};
  const app = {};
  live.subscribe('index.html', page, { lane: 'live' });
  live.subscribe('tools/calc.html', app, { lane: 'live' });
  t.after(() => {
    live.unsubscribe('index.html', page);
    live.unsubscribe('tools/calc.html', app);
    Object.assign(liveSync, { notify, subscribe, unsubscribe });
  });

  // The event line exactly as Go writes it (internal/served/live_root.go, fileChangedNotice).
  const frame = JSON.parse('{"type":"notice","root":"apart","rel":"secret.js","payload":{"msgType":"info","msg":"A file changed.","data":{"kind":"file-changed","path":"/secret.js","change":"change","stamp":"1"},"skip":["tools/Calc.html"]}}');
  live.fromGo(frame.rel, frame.payload);

  assert.deepEqual(sent.map((s) => s.channel), ['apart:index.html']);
  assert.deepEqual(sent[0].payload.data, { kind: 'file-changed', path: '/secret.js', change: 'change', stamp: '1' });
  assert.deepEqual(sent[0].opts, { lane: 'all' });
});
