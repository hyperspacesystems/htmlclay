'use strict';

// A page open in two tabs: the older tab saves after the newer one, and both edits have to be in
// the file. Catches a merge that throws, because then the older tab's page replaces the newer one.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { JSDOM } = require('jsdom');
const rooms = require('@panphora/clayjs/server/rooms');
const { rebaseStaleSave } = require('../local/src/main/page-rebase.js');
const { writePageState } = require('../local/src/main/page-state-store.js');

const article = (first, second) => `<!doctype html>\n<html>\n<body>\n<article data-blockeditor data-rev="r0">\n<p data-id="a">${first}</p>\n<p data-id="b">${second}</p>\n</article>\n</body>\n</html>\n`;

for (const name of ['page.html', 'page.hyperclay']) {
  test(`a save from an older tab keeps what the newer tab saved (${name})`, async (t) => {
    const { seedPageFromArticle } = await import('@panphora/clayjs/src/page/ybind/migrate.js');
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-rebase-'));
    t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
    const versions = path.join(dir, '.hyperclay', 'versions', 'page');
    fs.mkdirSync(versions, { recursive: true });

    const withRev = (html) => { const doc = new JSDOM(html); const rev = rooms.pageRev(html); return { html, rev, doc }; };
    const base = withRev(article('First', 'Second'));
    const stored = withRev(article('First', 'Second, from the newer tab').replace('r0', 'r1'));
    const older = article('First, from the older tab', 'Second');
    fs.writeFileSync(path.join(versions, 'base.html'), base.html);
    fs.writeFileSync(path.join(dir, name), stored.html);
    const value = seedPageFromArticle(stored.doc.window.document.querySelector('article'));
    await writePageState(dir, name, { v: 1, rev: stored.rev, tag: `<script type="application/json" merge="blockeditor" clay="live">${JSON.stringify(value)}</script>` });

    const merged = await rebaseStaleSave(dir, name, older, async (versionsDir) => fs.readdirSync(versionsDir));
    assert.ok(merged, 'the save was merged');
    const text = typeof merged === 'string' ? merged : merged.html ?? JSON.stringify(merged);
    assert.match(text, /First, from the older tab/);
    assert.match(text, /Second, from the newer tab/);
  });
}
