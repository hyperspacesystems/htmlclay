const cheerio = require('cheerio');
const { normCanonical } = require('../local-authority');

let pageModules;
let checkpointModule;

function hasPageStore(html) {
  const $ = cheerio.load(html);
  return $('script[merge][clay~="live"]').toArray().some((node) => /^blockeditor(?:\.[0-9]+)?$/.test($(node).attr('merge')));
}

function loadPageModules() {
  pageModules ??= Promise.all([
    import('hyper-html-api/page'),
    import('@panphora/clayjs/page/yjs'),
  ]).then(([page, codec]) => ({ ...page, codec }));
  return pageModules;
}

function loadCheckpoint() {
  checkpointModule ??= import('@panphora/clayjs/server/checkpoint');
  return checkpointModule;
}

// Whether a write body is a page body, by hyper-html-api's isPageBody rule against the
// document's own rules tag. A tag that cannot be read counts as no rules.
async function isPageBodyFor(body, html) {
  if (!body || typeof body !== 'object' || !Object.prototype.hasOwnProperty.call(body, 'page')) return false;
  const [{ isPageBody }, { findRulesIn }, { default: cheerioAdapter }] = await Promise.all([
    import('hyper-html-api/page'), import('hyper-html-api/engine'), import('hyper-html-api/cheerio'),
  ]);
  let rules = null;
  try {
    const found = findRulesIn(cheerioAdapter, cheerio.load(html).root(), 'api');
    rules = found ? found.rules : null;
  } catch {}
  return isPageBody(body, rules);
}

// The reply to a page API write: the page's blocks and revision for a page body, the
// document's data otherwise.
function pageWriteReply(asPage, fresh) {
  return asPage ? { page: { blocks: fresh.blocks, revision: fresh.revision } } : fresh.data;
}

const NOT_BLOCKEDITOR = { status: 404, json: { code: 'not-blockeditor', error: 'This document has no Block editor page' } };

async function authoritativePageHtml(authority, target, html) {
  const roomKey = normCanonical(target.canonicalPath);
  const room = authority.rooms.get(roomKey);
  if (!room || String(room.nodeId) !== String(target.identity) || !authority.roomIsDirty(room)) return html;
  const { captureCheckpoint, renderCheckpoint } = await loadCheckpoint();
  const { JSDOM } = require('jsdom');
  const capture = captureCheckpoint(room, { nodeId: target.identity, roomKey });
  const rendered = renderCheckpoint(html, capture, {
    createDocument: () => new JSDOM('<!doctype html><html><body></body></html>', {
      runScripts: undefined, resources: undefined,
    }).window.document,
  });
  if (rendered.kind !== 'ok') {
    const error = new Error(`The live page cannot be rendered: ${rendered.reason}`);
    error.code = rendered.reason;
    throw error;
  }
  return rendered.html;
}

module.exports = { hasPageStore, loadPageModules, loadCheckpoint, authoritativePageHtml, isPageBodyFor, pageWriteReply, NOT_BLOCKEDITOR };
