// What people add to a page that Claude wrote sits in the page itself, in the tags marked "live kept". Another program that
// writes the file again does not know them. This module joins them into the new version. The last known tags are also kept
// as a file beside the versions of the page, so that they are still known after a rewrite while the app was closed.
const fs = require('fs').promises;
const path = require('path');
const { isDeepStrictEqual } = require('util');
const { VERSIONS_DIR } = require('./utils/artifact-paths');

const HTML_NAME = /\.(html|htmlclay)$/i;
const KEPT = /\sclay\s*=\s*(?:"[^"]*\bkept\b|'[^']*\bkept\b|kept\b)/i;
const artifact = () => require('@panphora/clayjs/server/artifact');
const checkpoint = () => require('@panphora/clayjs/server/checkpoint');
const rooms = () => require('@panphora/clayjs/server/rooms');

const callsIn = (html) => artifact().artifactIn(html)?.calls ?? [];
const asksClaude = (html) => callsIn(html).length > 0;

// The page as it is shown: with the tag for its data and the script that answers its calls to Claude.
function withLines(html) {
  const calls = callsIn(html);
  return calls.length ? artifact().addArtifactLines(html, { calls }).html : html;
}

// The kept tags of a page as they stand in it, one after another. Joined into an empty page, only they are left.
const tagsOf = (html) => (KEPT.test(html) ? checkpoint().keepStores({ html: '', stored: html }).html : '');

const keptNames = (html) => new Set(rooms().liveTags(tagsOf(html)).map((tag) => tag.name));

// The data in the tags by name, or null when one of them cannot be read.
function dataOf(tags) {
  try {
    return rooms().liveTags(tags).map((tag) => [tag.name, JSON.parse(tag.text)]);
  } catch {
    return null;
  }
}

// The kept tags of a page, or '' when it has none or their text is damaged: damaged data is never put into a page.
function keptTags(html) {
  const tags = tagsOf(html);
  return dataOf(tags)?.length ? tags : '';
}

function sameData(tags, others) {
  const data = dataOf(tags);
  return data !== null && isDeepStrictEqual(data, dataOf(others));
}

// Tags this app wrote later than the known ones: a save counts up in its stamp, and the stamp names the text it was made for.
function isLater(tags, known) {
  const { liveTags, serializeLive, textHash } = rooms();
  const before = new Map(liveTags(known).map((tag) => [tag.name, tag.at]));
  const after = liveTags(tags);
  try {
    return after.length > 0 && after.length === before.size && after.every(({ name, at, text }) => {
      const old = before.get(name);
      return at && old && at.epoch === old.epoch && at.seq > old.seq && at.hash === textHash(serializeLive(JSON.parse(text)));
    });
  } catch {
    return false;
  }
}

// Tags as some Hyperclay Desktop wrote them, here or on another computer that shares the folder. Each names the text it was made for.
function savedByAnApp(tags) {
  const { liveTags, serializeLive, textHash } = rooms();
  try {
    return tags !== '' && liveTags(tags).every(({ at, text }) => at && at.hash === textHash(serializeLive(JSON.parse(text))));
  } catch {
    return false;
  }
}

// A new version of a page with the data in `known`, the last known tags. A page that never asks for data stays as it is:
// it is another page under the same name. `tracked`: the version was made out of the page that holds `known`, so what is
// missing in it was taken out. `restored`: an older version of the page, whose own data is not used.
function joinKept(html, known, { tracked = false, restored = false } = {}) {
  if (!known) return html;
  const own = tagsOf(html);
  if (!own && !artifact().artifactIn(html)) return html;
  if (!restored && (own === known || isLater(own, known))) return html;
  let joined = checkpoint().keepStores({ html: restored ? checkpoint().pageOnly(html) : html, stored: known, base: known, tracked }).html;
  if (!restored && !tracked && savedByAnApp(own)) joined = checkpoint().keepStores({ html: joined, stored: own }).html;
  return !restored && sameData(tagsOf(joined), own) ? html : withLines(joined);
}

// Whether a save takes out something people added. The file it replaces is then the last one that holds it.
const takesOut = (stored, html) => Object.values(checkpoint().keepStores({ html, stored, base: stored, tracked: true }).stores).some(({ removed }) => removed > 0);

const pageOnly = (html) => checkpoint().pageOnly(html);

// Two versions of a page out of one: the page of one side and the data of both. `last` holds the tags both had before.
// What one side added, changed or took out since then stays that way. Where both changed one entry, `stored` wins.
function joinData({ page, ours, stored, last }) {
  const { keepStores } = checkpoint();
  const withOurs = keepStores({ html: pageOnly(page), stored: ours }).html;
  return withLines(keepStores({ html: withOurs, stored, base: last, tracked: true }).html);
}

const recordName = (name) => `.kept-data${path.extname(name).toLowerCase()}`;

const versionsOf = (name) => path.join(VERSIONS_DIR, name.replace(HTML_NAME, ''));

// The last known tags of a page, or ''. A page that got the other ending (.html, .htmlclay) while the app was closed still
// finds its own, when no page with that ending is left.
async function readKept(rootPath, name) {
  const folder = path.join(rootPath, versionsOf(name));
  const other = name.replace(HTML_NAME, (ending) => (ending.toLowerCase() === '.html' ? '.htmlclay' : '.html'));
  for (const each of [name, other]) {
    if (each === other && await fs.access(path.join(rootPath, other)).then(() => true, () => false)) return '';
    const text = await fs.readFile(path.join(folder, recordName(each)), 'utf8').catch(() => null);
    if (text !== null) return keptTags(text);
  }
  return '';
}

// The pages below a folder whose data is known, by name.
async function pagesWithKept(rootPath) {
  const found = [];
  const walk = async (folder) => {
    const entries = await fs.readdir(path.join(rootPath, VERSIONS_DIR, folder), { withFileTypes: true }).catch(() => []);
    for (const entry of entries) {
      if (entry.isDirectory()) await walk(path.posix.join(folder, entry.name));
      else if (folder && entry.name.startsWith('.kept-data.')) found.push(`${folder}${path.extname(entry.name)}`);
    }
  };
  await walk('');
  return found;
}

module.exports = { withLines, asksClaude, keptTags, keptNames, joinKept, joinData, takesOut, pageOnly, readKept, pagesWithKept };
