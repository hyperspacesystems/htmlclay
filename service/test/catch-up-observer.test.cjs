'use strict';

// A served folder's outside edits are caught up onto the page's one history
// (root-observer.js _judgeHtml): a checkout of a file the page saved stays as git
// wrote it, an agent's edit comes back as the file a save writes, and the page
// keeps its generation through both.

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { JSDOM } = require('jsdom');
const { RootObserver } = require('../local/src/main/root-observer.js');
const { storePageState, readPageRecord, writePageState } = require('../local/src/main/page-state-store.js');
const { catchUpAnswer } = require('../local/src/main/page-catch-up.js');
const rooms = require('@panphora/clayjs/server/rooms');

const NAME = 'page.html';
const GEN = '0123456789abcdef0123456789abcdef';
const file = (article) => `<!doctype html>
<html>
<body>
<article data-blockeditor data-rev="r0">
${article}
</article>
</body>
</html>
`;

async function seedTag(html) {
  const { seedPageFromArticle } = await import('@panphora/clayjs/src/page/ybind/migrate.js');
  const doc = new JSDOM(html).window.document;
  const value = seedPageFromArticle(doc.querySelector('article'));
  return `<script type="application/json" merge="blockeditor" clay="live">${JSON.stringify(value)}</script>`;
}

async function textOf(tag, id) {
  const { blocksFromYValue } = await import('@panphora/clayjs/src/page/ybind/decode.js');
  const value = JSON.parse(tag.replace(/^<script[^>]*>/, '').replace(/<\/script>$/, ''));
  return blocksFromYValue(value)[id]?.c;
}

// A page the way Hyperclay Desktop leaves it after saves: each file the one a save of its
// state writes, the sidecar holding the newest records of one generation.
async function servedPage() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'catch-up-observer-'));
  const raw = file('<p data-id="a">First</p>\n<p data-id="b">Second</p>');
  const seed = await seedTag(raw);
  assert.equal(catchUpAnswer({ tag: seed, html: raw, generation: GEN, writer: 'file:seed' }).kind, 'unchanged');
  const saves = [];
  let tag = seed;
  let html = raw;
  for (const text of ['Second, saved', 'Second, saved again', 'Second, saved last']) {
    const next = catchUpAnswer({ tag, html: html.replace(/>Second[^<]*</, `>${text}<`), generation: GEN, writer: 'file:tab' });
    assert.equal(next.kind, 'edited');
    tag = next.tag;
    html = next.html;
    await writePageState(dir, NAME, { v: 1, rev: rooms.pageRev(html), tag, generation: GEN });
    fs.writeFileSync(path.join(dir, NAME), html);
    saves.push({ html, tag });
  }
  const observer = Object.create(RootObserver.prototype);
  observer.root = { path: dir };
  observer.catchUpWriters = new Map();
  const confirmed = rooms.composePage(html, { v: 1, rev: rooms.pageRev(html), tag });
  observer.localAuthority = { confirmedStamp: () => null, confirmedDocument: () => confirmed };
  return { dir, observer, saves };
}

async function judge(observer, dir, bytes) {
  fs.writeFileSync(path.join(dir, NAME), bytes);
  return observer._judgeHtml(path.join(dir, NAME), NAME, {}, Buffer.from(bytes), {});
}

test('a checkout of a file the page saved stays exactly as git wrote it', async () => {
  const { dir, observer, saves } = await servedPage();
  const checkout = saves[0].html;
  assert.equal(rooms.splitPage(checkout).state, null);
  const judged = await judge(observer, dir, checkout);
  assert.equal(judged.kind, 'rebase');
  assert.equal(judged.generation, GEN);
  const stored = await storePageState(dir, NAME, judged.observed.toString('utf8'), undefined, judged.generation);
  assert.equal(stored, checkout);
  const record = await readPageRecord(dir, NAME, rooms.pageRev(checkout));
  assert.equal(record.generation, GEN);
  assert.equal(await textOf(record.tag, 'b'), 'Second, saved');
  assert.notEqual(record.tag, saves[0].tag);
});

test('without its generation the rebase lane would start the rolled back page a new history', async () => {
  const { dir, observer, saves } = await servedPage();
  const judged = await judge(observer, dir, saves[0].html);
  await storePageState(dir, NAME, judged.observed.toString('utf8'));
  const record = await readPageRecord(dir, NAME, rooms.pageRev(saves[0].html));
  assert.notEqual(record.generation, GEN);
});

test("an agent's edit comes back as the file a save writes, and that file is not caught up again", async () => {
  const { dir, observer, saves } = await servedPage();
  const edited = saves[2].html.replace('</article>', '<p>Agent line</p>\n</article>');
  const judged = await judge(observer, dir, edited);
  assert.equal(judged.kind, 'rebase');
  const logical = judged.observed.toString('utf8');
  const { file: saved, state } = rooms.splitPage(logical);
  const added = [...new JSDOM(saved).window.document.querySelectorAll('article p')].find((p) => p.textContent === 'Agent line');
  assert.ok(added && added.getAttribute('data-id'), 'the new paragraph has a block id');
  assert.equal(await textOf(state.tag, added.getAttribute('data-id')), 'Agent line');
  observer.localAuthority.confirmedDocument = () => logical;
  await storePageState(dir, NAME, logical, undefined, judged.generation);
  assert.equal(await observer._catchUp(NAME, Buffer.from(saved), logical), null);
});

test('a page with no history is observed as before', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'catch-up-observer-'));
  const observer = Object.create(RootObserver.prototype);
  observer.root = { path: dir };
  observer.catchUpWriters = new Map();
  observer.localAuthority = { confirmedStamp: () => null, confirmedDocument: () => null };
  const judged = await judge(observer, dir, file('<p>Plain</p>'));
  assert.equal(judged.kind, 'external');
});
