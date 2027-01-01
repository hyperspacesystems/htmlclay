const fs = require('fs').promises;
const path = require('upath');
const { isPageName } = require('../../page-name');

const PAGE_LIMIT = 50;
const HIDDEN = new Set(['node_modules', 'sites-versions', 'tailwindcss', '.trash', '.hyperclay']);
const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true });

const RELOAD_RETRY_MS = 1000;

const parentOf = rel => rel.slice(0, Math.max(rel.lastIndexOf('/'), 0));
const byPath = (a, b) => collator.compare(a.path, b.path);

function visible(rel) {
  // The dashboard refuses a whole list with a backslash in it, which a name can have on a Mac and on Linux.
  return !rel.includes('\\') && rel.split('/').every(part => part && !part.startsWith('.') && !HIDDEN.has(part));
}

function entryOf(rel, isFolder, size, mtimeMs) {
  const name = rel.slice(rel.lastIndexOf('/') + 1);
  return {
    path: rel, kind: isFolder ? 'folder' : isPageName(name) ? 'document' : 'upload', name,
    updatedAt: new Date(Math.floor(mtimeMs)).toISOString(),
    size: isFolder ? null : size, etag: null, replication: 'local-only', nodeId: null,
  };
}

function sameEntry(a, b) {
  return a?.kind === b?.kind && a?.size === b?.size && a?.updatedAt === b?.updatedAt;
}

async function entryFor(root, rel) {
  if (!visible(rel)) return null;
  const stat = await fs.lstat(path.join(root.path, rel)).catch(error => {
    if (error.code === 'ENOENT') return null;
    throw error;
  });
  if (!stat || (!stat.isDirectory() && !stat.isFile())) return null;
  return entryOf(rel, stat.isDirectory(), stat.size, stat.mtimeMs);
}

// One folder's list. The host that watches the folder answers it whole and then streams what
// changes (`source`: load, follow and look); the dashboard's own commands show at once, and the
// stream says the same of them a second later.
class RootTree {
  constructor(root, source, changed) {
    this.root = root;
    this.source = source;
    this.changed = changed;
    this.entries = new Map();
    this.generation = 0;
    this.answerMs = 0;
    this.viewed = false;
    this.closed = false;
    this.ready = null;
  }

  start() {
    this.ready ??= this.load().catch(error => {
      this.ready = null;
      throw error;
    });
    return this.ready;
  }

  async load() {
    const { cursor, entries } = await this.source.load();
    if (this.closed) return;
    const rows = entries.filter(([rel]) => visible(rel)).map(([rel, kind, size, mtime]) => entryOf(rel, kind === 'd', size, mtime));
    // Kept in the order of the list: what is nearly sorted is sorted again ten times faster.
    this.entries = new Map(rows.sort(byPath).map(entry => [entry.path, entry]));
    this.touched();
    this.cursor = cursor;
    this.follow();
  }

  async reload() {
    const before = this.entries;
    this.ready = null;
    await this.start();
    const paths = [...before.keys()].filter(rel => !this.entries.has(rel));
    for (const [rel, entry] of this.entries) if (!sameEntry(entry, before.get(rel))) paths.push(rel);
    this.changed(this.root.id, paths);
  }

  follow() {
    this.unfollow?.();
    this.unfollow = this.source.follow(this.cursor, this.viewed, frame => this.take(frame));
  }

  // Somebody has the dashboard open, or nobody has.
  view(viewed) {
    if (this.viewed === viewed) return;
    this.viewed = viewed;
    if (this.unfollow) this.follow();
  }

  look(folder) {
    this.source.look(folder).catch(() => {});
  }

  take(frame) {
    if (frame.type !== 'change') return this.catchUp();
    const { event, rel, size, mtime, link } = frame;
    this.cursor = frame.cursor;
    if (!visible(rel)) return;
    if (event === 'unlink' || event === 'unlinkDir' || link) {
      if (!this.entries.delete(rel)) return;
    } else if (mtime !== undefined) {
      const entry = entryOf(rel, event === 'addDir', size, mtime);
      if (event !== 'change' && sameEntry(entry, this.entries.get(rel))) return;
      this.entries.set(rel, entry);
      // A folder the dashboard removed and something made again at once is still the same folder to the host.
      for (let dir = parentOf(rel); dir && !this.entries.has(dir); dir = parentOf(dir)) this.entries.set(dir, entryOf(dir, true, 0, mtime));
    }
    this.touched();
    this.changed(this.root.id, rel);
  }

  catchUp() {
    this.reload().catch(error => {
      console.error(`[workspace] listing ${this.root.id}: ${error.message}`);
      if (!this.closed) setTimeout(() => this.catchUp(), RELOAD_RETRY_MS).unref();
    });
  }

  touched() {
    this.generation++;
    this.sorted = null;
    this.answer = null;
  }

  async walk(parent) {
    const dir = path.join(this.root.path, parent);
    const names = await fs.readdir(dir).catch(error => {
      if (error.code === 'ENOENT') return [];
      throw error;
    });
    for (const name of names) await this.scan(`${parent}/${name}`);
  }

  async scan(rel) {
    const entry = await entryFor(this.root, rel);
    if (!entry) return;
    this.entries.set(rel, entry);
    if (entry.kind === 'folder') await this.walk(rel);
    this.touched();
  }

  moved(from, to) {
    const moved = [...this.entries].filter(([key]) => key === from || key.startsWith(`${from}/`));
    for (const [key] of moved) this.entries.delete(key);
    for (const [key, entry] of moved) {
      const newPath = to + key.slice(from.length);
      if (visible(newPath)) this.entries.set(newPath, { ...entry, path: newPath, name: path.basename(newPath) });
    }
    this.touched();
  }

  all() {
    this.sorted ??= [...this.entries.values()].sort(byPath);
    return this.sorted;
  }

  // The whole list as the dashboard gets it, kept until something changes.
  body() {
    if (!this.answer) {
      const from = performance.now();
      this.answer = Buffer.from(JSON.stringify({ entries: this.all() }));
      this.answerMs = performance.now() - from;
    }
    return this.answer;
  }

  page(items, cursor, key) {
    let offset = 0;
    if (cursor) {
      let decoded;
      try { decoded = JSON.parse(Buffer.from(cursor, 'base64url').toString('utf8')); } catch {}
      if (!decoded || decoded.g !== this.generation || decoded.k !== key || !Number.isInteger(decoded.o) || decoded.o < 0) {
        const error = new Error('Listing changed. Refresh and try again.');
        error.status = 409;
        error.reason = 'conflict';
        throw error;
      }
      offset = decoded.o;
    }
    const end = offset + PAGE_LIMIT;
    return { items: items.slice(offset, end), nextCursor: end < items.length
      ? Buffer.from(JSON.stringify({ g: this.generation, k: key, o: end })).toString('base64url') : null };
  }

  close() { this.closed = true; this.unfollow?.(); }
}

module.exports = { RootTree, entryFor, collator };
