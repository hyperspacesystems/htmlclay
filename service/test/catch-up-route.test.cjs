'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { JSDOM } = require('jsdom');
const { startService, call } = require('./harness.cjs');

const ARTICLE = '<article data-blockeditor="1" data-rev="r1">\n<h1 data-id="h">Title</h1>\n<p data-id="a">Hello world</p>\n</article>';
const page = (article) => `<!doctype html>\n<html><head><title>t</title></head><body>\n${article}\n</body></html>\n`;

async function storedTag(html) {
  const { seedPageFromArticle } = await import('@panphora/clayjs/src/page/ybind/migrate.js');
  const value = seedPageFromArticle(new JSDOM(html).window.document.querySelector('article'));
  return `<script type="application/json" merge="blockeditor" clay="live">${JSON.stringify(value)}</script>`;
}

const catchUp = (s, body) => call(s, 'POST', '/v1/blockeditor/catch-up', { body });

test('Go asks for a catch-up without a peer epoch and gets the new tag and the file a save of it writes', async (t) => {
  const s = await startService(t);
  const tag = await storedTag(page(ARTICLE));
  const html = page(ARTICLE.replace('</article>', '<p>Agent line</p>\n</article>'));
  const res = await catchUp(s, { tag, html, generation: 'a'.repeat(32), writer: 'file:1' });
  assert.equal(res.status, 200);
  assert.equal(res.body.kind, 'edited');
  const added = [...new JSDOM(res.body.html).window.document.querySelectorAll('article p')].find((p) => p.textContent === 'Agent line');
  assert.ok(added?.getAttribute('data-id'), 'the saved file names the new paragraph by the id the page gave it');
  const { blocksFromYValue } = await import('@panphora/clayjs/src/page/ybind/decode.js');
  const value = JSON.parse(res.body.tag.slice(res.body.tag.indexOf('>') + 1, res.body.tag.lastIndexOf('</script>')));
  assert.equal(blocksFromYValue(value)[added.getAttribute('data-id')]?.c, 'Agent line');
  const again = await catchUp(s, { tag: res.body.tag, html: res.body.html, generation: 'a'.repeat(32), writer: 'file:1' });
  assert.deepEqual(again.body, { kind: 'unchanged' });
});

test('the same outside edit from the same writer gives the same bytes', async (t) => {
  const s = await startService(t);
  const tag = await storedTag(page(ARTICLE));
  const body = { tag, html: page(ARTICLE.replace('Hello world', 'Hello outside world')), generation: 'b'.repeat(32), writer: 'file:7' };
  const [one, two] = [await catchUp(s, body), await catchUp(s, body)];
  assert.equal(one.body.kind, 'edited');
  assert.equal(one.body.tag, two.body.tag);
  const other = await catchUp(s, { ...body, writer: 'file:8' });
  assert.notEqual(other.body.tag, one.body.tag);
});

test('a request with no stored tag waits instead of starting a history', async (t) => {
  const s = await startService(t);
  const res = await catchUp(s, { html: page(ARTICLE), generation: 'c'.repeat(32), writer: 'file:1' });
  assert.deepEqual(res.body, { kind: 'pending', code: 'bad-request' });
});

test('a page answer larger than 1 MiB comes back whole', async (t) => {
  const s = await startService(t);
  const blocks = Array.from({ length: 1500 }, (_, i) => `<p data-id="p${i}">${'word '.repeat(150)}${i}</p>`).join('\n');
  const big = `<article data-blockeditor="1" data-rev="r1">\n${blocks}\n</article>`;
  const tag = await storedTag(page(big));
  const res = await catchUp(s, { tag, html: page(big.replace('</article>', '<p>Agent line</p>\n</article>')), generation: 'd'.repeat(32), writer: 'file:1' });
  assert.equal(res.body.kind, 'edited');
  assert.ok(Buffer.byteLength(JSON.stringify(res.body)) > 1 << 20);
});
