// One outside edit of a page file caught up onto its stored history: the answer Go's
// direct files and the served observer act on. clientID is the outside writer's Yjs
// client for this history and writer, so the same inputs always give the same bytes.
const rooms = () => require('@panphora/clayjs/server/rooms');
const { createDocument } = require('./page-rebase.js');

const text = (value) => typeof value === 'string' && value.length > 0;

function catchUpAnswer({ tag, html, generation, writer } = {}) {
  if (!text(tag) || typeof html !== 'string' || !text(generation) || !text(writer)) return { kind: 'pending', code: 'bad-request' };
  const { catchUpFile, outsideClient } = rooms();
  const out = catchUpFile({ tag, html, createDocument, clientID: outsideClient(generation, writer) });
  if (out.kind === 'edited') return { kind: 'edited', tag: out.tag, html: out.html, rung: out.rung };
  if (out.kind === 'pending' || out.kind === 'fresh') return { kind: out.kind, code: out.code };
  return { kind: out.kind };
}

// The stored history of a page no tab has open, folded into one update of the same
// page in a new generation, or left as it is with the reason.
function foldAnswer({ tag } = {}) {
  if (!text(tag)) return { kind: 'unchanged', code: 'bad-request' };
  const out = rooms().foldFile({ tag });
  return out.kind === 'folded' ? { kind: 'folded', tag: out.tag } : { kind: 'unchanged', code: out.code };
}

module.exports = { catchUpAnswer, foldAnswer };
