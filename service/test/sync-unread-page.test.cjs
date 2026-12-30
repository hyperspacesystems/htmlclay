'use strict';

// Somebody starts HTML Clay while a build removes a page, or while a program keeps one locked. Catches: the session's
// first comparison fails on that page, and nothing in the folder is synced until the app starts again.

const test = require('node:test');
const assert = require('node:assert/strict');
const os = require('node:os');
const path = require('node:path');
const { SyncEngine } = require('../local/src/sync-engine/index.js');

test('a page that cannot be read is left for later', async () => {
  const engine = Object.create(SyncEngine.prototype);
  Object.assign(engine, { syncFolder: path.join(os.tmpdir(), 'nothing-is-here'), repo: { get: () => null, getBaseline: () => ({ localChecksum: 'x', remoteEtag: 'e' }) }, serverNodesComplete: true });
  const { decision } = await engine.decideNode({ nodeId: 7, rel: 'old.html', entry: { path: 'old.html', type: 'site' }, remote: { etag: 'e', type: 'site' }, localPresent: true });
  assert.equal(decision.action, 'defer');
});
