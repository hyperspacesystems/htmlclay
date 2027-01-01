/**
 * The data people add to a page that was opened by itself, in no folder Hyperclay Desktop serves. Go has the file, the streams of the
 * tabs and the last known data. Here is only the room that puts the changes of the tabs in order, and nothing writes a file.
 */

const { createLocalLiveData } = require('./local-live-data');
const { withLines, asksClaude, keptNames, keptTags, joinKept, takesOut } = require('./kept-data');

// Go judged where the request came from before it asked.
const OWN_PAGE = { origin: 'http://page', host: 'page' };

function createFileRooms() {
  let registry = null;
  const rooms = () => (registry ??= require('@panphora/clayjs/server/rooms').createRooms());

  // A page as it is shown. `kept`: people can add data to it.
  function lines({ html }) {
    if (!asksClaude(html)) return { kind: 'none' };
    const shown = withLines(html);
    return { kind: keptNames(shown).size ? 'kept' : 'shown', html: shown, tag: keptTags(html) };
  }

  // One request of a tab, answered by the same routes as in a served folder. `events` is what the open tabs hear.
  async function tab({ file, html, method, query, body, tabs }) {
    const events = [];
    const answer = { status: 200, retryAfter: 0, body: null };
    const newest = (client, conn) => tabs.findLast((each) => each.client === client && (conn === undefined || each.conn === conn)) ?? null;
    const routes = createLocalLiveData({
      authority: {
        rooms: rooms(),
        roomFor: async () => rooms().open(file, withLines(html)),
        isCurrentTarget: () => true,
        currentEditor: (_target, client, conn) => newest(client, conn),
        newestEditor: (_target, client) => newest(client),
        connectedIds: () => tabs.map((each) => each.client),
        rateLimit: () => true,
        notePageFormat() {},
        pageFormatFloorOf: () => 0,
        markParticipating() {},
        publish: (_file, name, data) => events.push({ name, data }),
      },
      resolveTarget: async () => ({ canonicalPath: file }),
    });
    const res = {
      setHeader(name, value) { if (name === 'Retry-After') answer.retryAfter = Number(value); },
      status(code) { answer.status = code; return res; },
      json(value) { answer.body = value; },
    };
    await (method === 'POST' ? routes.post : routes.state)({ get: (name) => OWN_PAGE[name], protocol: 'http', query, body }, res);
    return { ...answer, events };
  }

  // The page with the data of its room. `html` is the file on disk now, and what another program added there goes into the room.
  function save({ file, html, tabs }) {
    const room = rooms().get(file);
    if (!room) return { kind: 'unchanged' };
    const { captureCheckpoint, renderCheckpoint } = require('@panphora/clayjs/server/checkpoint');
    const page = withLines(html);
    const events = rooms().fileWritten(file, page)?.valueChanged
      ? tabs.map(({ client }) => ({ client, name: 'data-state', data: rooms().state(room, client) })) : [];
    const written = renderCheckpoint(page, captureCheckpoint(room, { nodeId: room.nodeId, roomKey: file }), {});
    if (written.kind !== 'ok') return { kind: 'refused', code: written.reason, events };
    return { kind: 'edited', html: written.html, tag: keptTags(written.html), takesOut: takesOut(page, written.html), events };
  }

  function leave({ file, client, tabs }) {
    const room = rooms().get(file);
    if (!room) return { events: [] };
    const { writerChanged, writer } = rooms().leave(room, client, tabs.map((each) => each.client));
    if (!tabs.length) rooms().drop(file);
    return { events: writerChanged && tabs.length ? [{ name: 'data-writer', data: { epoch: room.epoch, writer } }] : [] };
  }

  const answers = { lines, tab, save, leave };
  return { answer: async (body) => answers[body.op](body) };
}

// A new version of a page from another program, for the route that also catches up pages of the block editor.
function keptCatchUp({ tag, html }) {
  const known = typeof tag === 'string' ? keptTags(tag) : '';
  if (!known) return null;
  const joined = joinKept(html, known);
  const own = keptTags(joined);
  return own ? { kind: 'edited', tag: own, html: joined } : { kind: 'unchanged' };
}

module.exports = { createFileRooms, keptCatchUp };
