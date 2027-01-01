/**
 * Pages that keep the data people add (main/kept-data.js), changed on this computer and on the server since the last sync.
 * Data never needs a decision by a person. Only a page that was itself changed on both sides does.
 *
 * What both sides had after the last sync is written down for each node, in the session's own folder.
 */

const fs = require('fs').promises;
const path = require('upath');
const { keptTags, joinData, joinKept, asksClaude, pageOnly, readKept } = require('../../main/kept-data');
const { calculateChecksum } = require('../utils');
const { isPageName } = require('../../page-name');

const noteOf = (engine, nodeId) => path.join(engine.metaDir, 'kept-pages', `${nodeId}.json`);

const keepsData = async (engine, rel) => isPageName(rel) && Boolean(await readKept(engine.syncFolder, rel));

/** Whether the data in these bytes is the last this computer knows. Then an entry that is missing in them was taken out. */
const isKnownData = async (engine, rel, html) => {
  const tags = isPageName(rel) ? keptTags(html) : '';
  return tags !== '' && tags === await readKept(engine.syncFolder, rel);
};

/** What people added goes into the file before the file is compared: a rewritten page lacks it, and a room may hold more. */
async function settleKept(engine, rel) {
  if (!engine.settlePage || !(await keepsData(engine, rel))) return;
  await engine.settlePage(rel).catch((error) => console.error(`[SYNC] The data of ${rel} did not reach its file:`, error.message));
}

/** A version somebody sent without the data: an older Hyperclay Desktop, or a server that does not join. */
const cameWithoutData = async (engine, rel, html) => isPageName(rel) && !keptTags(html) && asksClaude(html) && Boolean(await readKept(engine.syncFolder, rel));

async function noteSynced(engine, nodeId, rel, html) {
  if (!isPageName(rel) || !engine.metaDir) return;
  const tags = keptTags(String(html));
  const target = noteOf(engine, nodeId);
  if (!tags) return void await fs.rm(target, { force: true });
  await fs.mkdir(path.dirname(target), { recursive: true });
  await fs.writeFile(`${target}.tmp`, JSON.stringify({ page: await calculateChecksum(pageOnly(String(html))), tags }));
  await fs.rename(`${target}.tmp`, target);
}

const lastSynced = (engine, nodeId) => fs.readFile(noteOf(engine, nodeId), 'utf8').then(JSON.parse).catch(() => null);

/** This computer's and the server's version as one page, or null when the page itself was changed on both sides. */
async function joinVersions(engine, nodeId, { ours, theirs, page = null }) {
  const last = await lastSynced(engine, nodeId);
  if (page === null) {
    const [here, there] = await Promise.all([ours, theirs].map((html) => calculateChecksum(pageOnly(html))));
    if (here === there || here === last?.page) page = theirs;
    else if (there === last?.page) page = ours;
    else return null;
  }
  if (!keptTags(theirs)) return joinKept(page, keptTags(ours));
  return joinData({ page, ours, stored: theirs, last: last?.tags ?? null });
}

module.exports = { cameWithoutData, keepsData, isKnownData, settleKept, noteSynced, joinVersions };
