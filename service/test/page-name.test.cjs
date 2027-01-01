'use strict';

// Which files are pages. Catches: a page with one of the endings that sync takes for an attachment, an attachment
// that a pass takes for a deleted page, and the next ending missed in a place that spells the endings out itself.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const LOCAL = path.join(__dirname, '..', 'local');
const { ENDINGS, endingOf, isPageName, withoutEnding, isHtml, kindOf, otherNames } = require('../local/src/page-name.js');
const { SyncEngine } = require('../local/src/sync-engine/index.js');
const { getLocalFiles, getLocalUploads } = require('../local/src/sync-engine/file-operations.js');
const { validateFullPath } = require('../local/src/sync-engine/validation.js');

function folder(t, files) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-endings-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  for (const [rel, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(dir, rel)), { recursive: true });
    fs.writeFileSync(path.join(dir, rel), text);
  }
  return dir;
}

test('the example names every repo tests', () => {
  const names = JSON.parse(fs.readFileSync(path.join(__dirname, '..', '..', 'internal', 'pagename', 'testdata', 'names.json'), 'utf8'));
  assert.ok(Object.keys(names.pages).length && names.notPages.length);
  for (const [name, stem] of Object.entries(names.pages)) {
    assert.equal(isPageName(name), true, name);
    assert.equal(withoutEnding(name), stem, name);
    assert.equal(stem + endingOf(name), name);
  }
  for (const name of names.notPages) {
    assert.equal(isPageName(name), false, name);
    assert.equal(withoutEnding(name), name);
  }
  assert.deepEqual(ENDINGS, names.lookupOrder);
  assert.deepEqual(otherNames('a/x.HTML'), ['a/x.htmlclay', 'a/x.hyperclay']);
  assert.deepEqual(otherNames('a/x.css'), []);
  assert.deepEqual(['a/x.HYPERCLAY', 'a/x.htm', 'a/.htm', 'a/x.css'].map(isHtml), [true, true, false, false]);
  assert.deepEqual(['a/X.hyperclay', 'a/x.HTML', 'a/x.css', '.hyperclay'].map(kindOf), ['site', 'upload', 'upload', 'upload']);
});

test('the endings are spelled out in one file', () => {
  const list = /html\??\|htmlclay|html\??\((\?:)?clay\)|['"}]\.htmlclay['"`]/;
  let read = 0;
  const walk = (dir) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const file = path.join(dir, entry.name);
      if (entry.isDirectory()) { if (!['offline-runtime', 'document-templates'].includes(entry.name)) walk(file); continue; }
      if (!/\.c?js$/.test(entry.name) || entry.name === 'page-name.js') continue;
      read += 1;
      const line = fs.readFileSync(file, 'utf8').split('\n').findIndex((text) => list.test(text));
      assert.equal(line, -1, `${path.relative(LOCAL, file)}:${line + 1} spells the endings out`);
    }
  };
  walk(LOCAL);
  assert.ok(read > 60, `read ${read} files`);
});

test('sync takes every ending for a page, and keeps the kind of a file it knows', async (t) => {
  const dir = folder(t, { 'notes.hyperclay': 'n', 'sub/old.htmlclay': 'o', 'index.html': 'i', 'photo.png': 'p',
    'sent.hyperclay': 's', '.hyperclay/versions/notes/a.html': 'v' });
  const engine = Object.create(SyncEngine.prototype);
  Object.assign(engine, {
    repo: new Map([['9', { path: 'sent.hyperclay', type: 'upload' }]]),
    serverNodesCache: [{ id: 4, type: 'site', name: 'index.html', path: '' }],
  });
  const pages = [...(await getLocalFiles(dir, null, engine.pageTest())).keys()].sort();
  const attachments = [...(await getLocalUploads(dir, null, engine.pageTest())).keys()].sort();
  assert.deepEqual(pages, ['index.html', 'notes.hyperclay', 'sub/old.htmlclay']);
  assert.deepEqual(attachments, ['photo.png', 'sent.hyperclay']);

  engine.repo = new Map();
  engine.serverNodesCache = [{ id: 9, type: 'upload', name: 'sent.hyperclay', path: '' }];
  assert.equal(engine.pageTest()('sent.hyperclay'), false, 'the server says it is an attachment');
  assert.equal(validateFullPath('sub/new.hyperclay').valid, true);
});
