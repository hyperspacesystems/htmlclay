'use strict';

// Somebody starts Hyperclay Desktop while a build removes a page, or while a program keeps one locked. Catches: the session's
// first comparison fails on that page, and nothing in the folder is synced until the app starts again; or the locked page
// is forgotten and keeps its old text.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { SyncEngine } = require('../local/src/sync-engine/index.js');

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

test('a page that cannot be read is left for later', async (t) => {
  const syncFolder = fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-unread-'));
  t.after(() => fs.rmSync(syncFolder, { recursive: true, force: true }));
  let compared = 0;
  const engine = Object.create(SyncEngine.prototype);
  Object.assign(engine, {
    syncFolder,
    repo: { get: () => null, getBaseline: () => ({ localChecksum: 'x', remoteEtag: 'e' }) },
    serverNodesComplete: true,
    requestReconcile: () => { compared += 1; },
  });
  engine._structureState().unreadWait = 20;
  const decide = async (rel) => (await engine.decideNode({ nodeId: 7, rel, entry: { path: rel, type: 'site' }, remote: { etag: 'e', type: 'site' }, localPresent: true })).decision.action;

  assert.equal(await decide('removed.html'), 'defer');
  await wait(60);
  assert.equal(compared, 0, 'a page that is gone is compared again and again');

  // A folder cannot be read as a file, on every system.
  fs.mkdirSync(path.join(syncFolder, 'locked.html'));
  assert.equal(await decide('locked.html'), 'defer');
  assert.equal(await decide('locked.html'), 'defer');
  await wait(60);
  assert.equal(compared, 1, 'a locked page is not compared later, or more than once');

  await decide('locked.html');
  engine.clearStructureState();
  await wait(100);
  assert.equal(compared, 1, 'a paused session compares');
});
