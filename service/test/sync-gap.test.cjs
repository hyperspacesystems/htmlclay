'use strict';

// The host lost some folder changes while a session was comparing the folder with the server.
// The session may have read the folder before those changes, so it compares once more before it
// is live. Catches: the lost changes never reach hyperclay.com.

const test = require('node:test');
const assert = require('node:assert/strict');
const { SessionRunner } = require('../local/src/sync-engine/reconcile/session-runner.js');
const engineWatcher = require('../local/src/sync-engine/engine-watcher.js');

test('changes lost during a reconcile are reconciled again', async () => {
  let reconciles = 0;
  const engine = {
    sessionId: 's-1',
    protocol: 1,
    rootRefusal: () => null,
    refreshNode: async () => {},
    dropPendingWork() {},
    _onHostGap: engineWatcher._onHostGap,
    async reconcileAll() {
      reconciles += 1;
      if (reconciles > 5) throw new Error('it compares again and again');
      if (reconciles === 1) this._onHostGap();
    },
  };
  const runner = new SessionRunner({
    engine,
    api: { listNodes: async () => ({ complete: true, nodes: [] }) },
    stream: { open: ({ onFrame }) => onFrame({ data: { type: 'sync-ready', sync: { enabled: true } } }), close() {} },
    manager: { persistPaused() {} },
  });
  engine.runner = runner;

  await runner.start();
  assert.equal(runner.state, 'live');
  assert.equal(reconciles, 2);

  await runner.start();
  assert.equal(reconciles, 3, 'a start with nothing lost reconciles once');
});
