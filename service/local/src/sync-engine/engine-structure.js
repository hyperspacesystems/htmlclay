/**
 * The structure job: marks become one snapshot, one diff against the ledger,
 * and one ordered batch of server operations, all inside the lane.
 * Methods are installed onto SyncEngine.prototype.
 */

const crypto = require('crypto');
const path = require('upath');
const fs = require('fs').promises;
const fsSync = require('fs');
const { snapshotDisk, diskOf, identityOfDisk } = require('./reconcile/disk-snapshot');
const { calculateFileChecksum } = require('./utils');
const { diffTree, strongIdentity } = require('./reconcile/tree-diff');
const { isIgnoredRel } = require('./ignored-paths');
const { restoreNode } = require('./api-client');
const { classifyError, SESSION_KINDS } = require('./reconcile/classify-error');
const { validateFileName, validateFolderName, validateFullPath } = require('./validation');
const { ERROR_PRIORITY } = require('./constants');
const nodeMap = require('./node-map');
const { LOCKED_FOLDER } = require('./locked-folder');

const QUIET_MS = 500;
const CAP_MS = 5000;
const UNREAD_WAIT_MS = 60 * 1000;
const UNREAD_WAIT_MAX_MS = 60 * 60 * 1000;
const RECENT_DELETE_MS = 7 * 24 * 60 * 60 * 1000;
const dirOf = (rel) => (rel.includes('/') ? rel.slice(0, rel.lastIndexOf('/')) : '');
const baseOf = (rel) => rel.slice(rel.lastIndexOf('/') + 1);
const relPathOf = (node) => (node.path ? `${node.path}/${node.name}` : node.name);
const underOrAt = (rel, folder) => rel === folder || rel.startsWith(`${folder}/`);
// Whether a set of paths holds rel or a folder it is in.
const covers = (paths, rel) => {
  for (let p = rel; p; p = dirOf(p)) if (paths.has(p)) return true;
  return false;
};
// The key names exactly these pages, so an answer never reaches another removal than the one the person saw. It names
// them by id, which stays the same when a folder above is renamed before the answer.
const heldRemoval = (reason, folder, nodes, replaced = false) => {
  const ids = nodes.map((n) => String(n.id)).sort();
  return {
    key: crypto.createHash('sha256').update([reason, folder, ...ids].join('\0')).digest('hex').slice(0, 12),
    reason,
    folder,
    ids: new Set(ids),
    paths: new Set(nodes.map((n) => n.path)),
    files: nodes.filter((n) => n.type !== 'folder').length,
    replaced
  };
};
const underLocked = (rel) => rel.startsWith(`${LOCKED_FOLDER}/`);

module.exports = {
  _structureState() {
    if (!this._structure) {
      this._structure = {
        dirty: new Set(),
        held: new Map(),
        timer: null,
        firstMarkAt: null,
        wakeTimer: null,
        unreadTimer: null,
        unreadWait: UNREAD_WAIT_MS,
        massDelete: null,
        recentDeletes: new Map(),
        mounts: new Map(),
        away: new Map(),
        lost: new Map(),
        wanted: new Set(),
        strangers: new Map(),
        yielded: new Set(),
        occupiedNotice: null,
        refused: new Set(),
        refreshDeferred: false
      };
    }
    return this._structure;
  },

  markDirty(rel) {
    const state = this._structureState();
    const now = Date.now();
    state.dirty.add(rel);
    if (state.firstMarkAt === null) state.firstMarkAt = now;
    const delay = Math.max(0, Math.min(QUIET_MS, state.firstMarkAt + CAP_MS - now));
    if (state.timer) clearTimeout(state.timer);
    state.timer = setTimeout(() => this._fireStructureJob(), delay);
  },

  holdsPath(rel) {
    const state = this._structureState();
    const owns = (p) => p === '' || p === rel || rel.startsWith(`${p}/`);
    if (this.isAway(rel)) return true;
    if (this.comesBack(rel)) return false;
    for (const p of state.dirty) if (owns(p)) return true;
    for (const key of state.held.keys()) {
      if (key.startsWith('missing:') && owns(key.slice('missing:'.length))) return true;
    }
    if (state.massDelete && state.massDelete.paths.some(owns)) return true;
    return [...state.lost.values()].some((held) => covers(held.paths, rel));
  },

  _fireStructureJob() {
    const state = this._structureState();
    state.timer = null;
    state.firstMarkAt = null;
    return this.serial(() => this.runStructureJobInLane()).catch((err) => {
      console.error('[SYNC] Structure job failed:', err.message);
      this.requestReconcile();
    });
  },

  /** A page that could not be read, because a program locks it for example, is compared later, and less often each time. */
  compareUnreadLater() {
    const state = this._structureState();
    if (state.unreadTimer) return;
    state.unreadTimer = setTimeout(() => {
      state.unreadTimer = null;
      this.requestReconcile();
    }, state.unreadWait);
    state.unreadTimer.unref?.();
    state.unreadWait = Math.min(state.unreadWait * 2, UNREAD_WAIT_MAX_MS);
  },

  _scheduleStructureWake(wakeAt) {
    const state = this._structureState();
    if (state.wakeTimer) clearTimeout(state.wakeTimer);
    state.wakeTimer = null;
    if (wakeAt === null) return;
    state.wakeTimer = setTimeout(() => {
      state.wakeTimer = null;
      this._fireStructureJob();
    }, Math.max(0, wakeAt - Date.now()));
  },

  clearStructureState({ forgetDeletes = false } = {}) {
    const state = this._structureState();
    if (state.timer) clearTimeout(state.timer);
    if (state.wakeTimer) clearTimeout(state.wakeTimer);
    if (state.unreadTimer) clearTimeout(state.unreadTimer);
    state.timer = null;
    state.wakeTimer = null;
    state.unreadTimer = null;
    state.firstMarkAt = null;
    state.dirty.clear();
    state.held.clear();
    state.mounts = new Map();
    state.lost.clear();
    state.strangers.clear();
    state.massDelete = null;
    state.yielded.clear();
    state.occupiedNotice = null;
    state.refused.clear();
    state.refreshDeferred = false;
    if (forgetDeletes) state.recentDeletes.clear();
  },

  /**
   * A folder that a disk or a server is mounted on, such as a client's server through sshfs, looks empty when that
   * goes away, and holds another client's pages when another one takes its place. Nobody deleted or edited anything
   * then. So only what goes missing while the same disk stays counts as deleted. The entry remembers which disk it was
   * (mount), also over a restart. While that one is not there, or nothing that is known is on it, everything in the
   * folder is left alone (isAway), unless the folder holds a copy of it. What a disk that is back lacks may have been
   * deleted on purpose or not, so the person is asked (lost). What a copy lacks is fetched again (comesBack).
   */
  async _noteMounts({ entries, unreadable, mounts }) {
    const state = this._structureState();
    const { mounts: before, away: was, lost: asked } = state;
    const seen = () => this.heldRemovals().map((h) => `${h.key} ${h.replaced}`).join();
    const seenBefore = seen();
    state.mounts = mounts;
    await this._rememberMounts();
    const known = [...this.repo.entries()].filter(([, e]) => e.path && !isIgnoredRel(e.path)).map(([id, e]) => ({ id, path: e.path, type: e.type, entry: e }));
    const hidden = (p) => [...unreadable].some((u) => underOrAt(p, u));
    const gonePlaces = new Map();
    const lacking = new Map();
    const lost = new Map();
    const missing = [];
    const adopted = [];
    for (const { id, entry: e } of known) {
      if (!e.mount) continue;
      const disk = mounts.get(e.path);
      const same = disk !== undefined && identityOfDisk(disk) === e.mount;
      if (same && disk === before.get(e.path) && !was.has(e.path)) {
        const held = asked.get(e.path);
        if (held) lacking.set(e.path, { nodes: known.filter((other) => held.ids.has(String(other.id)) && !entries.has(other.path)), same });
        continue;
      }
      const inside = known.filter((other) => other.path.startsWith(`${e.path}/`));
      const inodes = new Set(same ? [...entries].filter(([p, there]) => p.startsWith(`${e.path}/`) && strongIdentity(there.inode)).map(([, there]) => there.inode) : []);
      // What was renamed on the same disk is there under its new name.
      const gone = inside.filter((other) => !entries.has(other.path) && !inodes.has(other.entry.inode));
      // Where the system gives no time of creation, every server has the same identity.
      const proven = same && strongIdentity(e.mount);
      const isAway = gone.length === inside.length
        ? !proven || Boolean(this.recheckPass)
        : !proven && !(await this._holdsACopy(e.path, inside.map((other) => other.entry), entries));
      if (inside.length > 0 && isAway) {
        const replaced = (disk !== undefined && !same) || [...entries.keys()].some((p) => p.startsWith(`${e.path}/`));
        gonePlaces.set(e.path, { nodes: inside, replaced });
        continue;
      }
      lacking.set(e.path, { nodes: gone.filter((other) => !hidden(other.path)), same: same && !this.recheckPass });
      if (!same) adopted.push([id, e]);
    }
    // What is on another disk inside this one belongs to that one.
    const own = (folder, nodes) => nodes.filter((n) => ![...gonePlaces.keys()].some((p) => p.startsWith(`${folder}/`) && underOrAt(n.path, p)));
    const away = new Map([...gonePlaces].map(([folder, { nodes, replaced }]) => [folder, heldRemoval('away', folder, own(folder, nodes), replaced)]));
    for (const [folder, { nodes, same }] of lacking) {
      const ask = heldRemoval('disk', folder, same ? own(folder, nodes).filter((n) => !state.wanted.has(String(n.id))) : []);
      if (ask.files > 0) lost.set(folder, ask);
      missing.push(...nodes.map((n) => n.path).filter((p) => ask.files === 0 || !ask.paths.has(p)));
    }
    state.away = away;
    state.lost = lost;
    const wantedBefore = state.wanted.size;
    for (const id of state.wanted) {
      const wanted = this.repo.get(id);
      if (!wanted || entries.has(wanted.path)) state.wanted.delete(id);
    }
    if (state.wanted.size !== wantedBefore) await this._saveSyncState();
    for (const p of missing) if (!this.isAway(p)) state.yielded.add(p);
    for (const p of away.keys()) {
      if (!was.has(p)) console.warn(`[SYNC] What is known of ${p} is not there: its disk or server is away or another one is there, and nothing in it is synced until it is back`);
    }
    // What changed online meanwhile was left alone too.
    if (missing.length > 0 || [...was.keys()].some((p) => !away.has(p))) state.refreshDeferred = true;
    await this._setMount(adopted);
    if (seen() !== seenBefore) this.emit('sync-stats', this.stats);
  },

  /** wanted holds the ids of what a person asked for back, until it is here. A pause or a start does not ask again. */
  _saveSyncState() {
    const { wanted } = this._structureState();
    return this.repo.saveState({ lastSyncedAt: this.lastSyncedAt, ...(wanted.size > 0 && { wanted: [...wanted] }) });
  },

  /**
   * What is missing here and stays online until the person answers: many attachments removed at once (attachments),
   * what a disk that is back lacks (disk), and what is on a disk that is away (away).
   */
  heldRemovals() {
    const { massDelete, lost, away } = this._structureState();
    return [...(massDelete ? [massDelete] : []), ...lost.values(), ...away.values()];
  },

  /** Whether at least half of the known files of a folder are there as sync last saw them. */
  async _holdsACopy(folder, inside, entries) {
    const { strangers } = this._structureState();
    const files = inside.filter((e) => e.type !== 'folder');
    const seen = files.map(({ path: p }) => (entries.has(p) ? `${entries.get(p).size} ${entries.get(p).mtimeMs}` : '')).join();
    // The files of a disk that was found to be another one are not read at every look.
    if (strangers.get(folder) === seen) return false;
    let unchanged = 0;
    for (const e of files) {
      if (!entries.has(e.path)) continue;
      const { localChecksum } = nodeMap.readBaseline(e);
      const there = await calculateFileChecksum(path.join(this.syncFolder, e.path)).catch(() => null);
      if (localChecksum && there === localChecksum) unchanged += 1;
    }
    if (files.length > 0 && unchanged * 2 >= files.length) {
      strangers.delete(folder);
      return true;
    }
    strangers.set(folder, seen);
    return false;
  },

  /** A path in a folder whose disk or server is away. */
  isAway(rel) {
    return [...this._structureState().away.keys()].some((p) => underOrAt(rel, p));
  },

  /** A path that is missing here and is fetched again instead of being deleted online. */
  comesBack(rel) {
    return [...this._structureState().yielded].some((p) => underOrAt(rel, p));
  },

  /** Whether a disk that is away belongs in the folder rel. Nobody deleted what is on it by deleting the folder here. */
  holdsAway(rel) {
    return [...this._structureState().away.keys()].some((p) => p.startsWith(`${rel}/`));
  },

  /** Whether the disk that rel was on, or one in it, has gone since the last look at the whole folder. */
  async diskLeft(rel) {
    for (const [folder, disk] of this._structureState().mounts) {
      if (!underOrAt(rel, folder) && !underOrAt(folder, rel)) continue;
      const now = await fs.stat(path.join(this.syncFolder, folder), { bigint: true }).then(diskOf, () => null);
      if (now !== disk) return true;
    }
    return false;
  },

  _rememberMounts() {
    const { mounts } = this._structureState();
    return this._setMount([...this.repo.entries()].filter(([, e]) => e.type === 'folder' && !e.mount && mounts.has(e.path)));
  },

  async _setMount(folders) {
    if (folders.length === 0) return;
    const { mounts } = this._structureState();
    await this.repo.apply(async (map) => {
      for (const [id, e] of folders) map.set(id, { ...e, mount: mounts.has(e.path) && identityOfDisk(mounts.get(e.path)) });
    });
  },

  async runStructureJobInLane() {
    const state = this._structureState();
    const gen = this.generation;
    const marked = new Set(state.dirty);
    state.dirty.clear();
    if (!fsSync.existsSync(this.syncFolder)) return;

    const snapshot = await snapshotDisk(this.syncFolder, { ignore: isIgnoredRel });
    if (gen !== this.generation) return;
    if (snapshot.unreadable.has('')) return;
    await this._noteMounts(snapshot);
    for (const p of [...state.yielded]) {
      if (snapshot.entries.has(p)) state.yielded.delete(p);
    }

    const { ops, held, wakeAt } = diffTree({
      ledger: new Map([...this.repo.entries()].filter(([, e]) => !e.path || !isIgnoredRel(e.path))),
      disk: snapshot.entries,
      unreadable: new Set([...snapshot.unreadable, ...state.away.keys(), ...[...state.lost.values()].flatMap((held) => [...held.paths]), ...state.yielded]),
      mode: 'live',
      held: state.held,
      now: Date.now()
    });
    state.held = held;
    const pending = state.massDelete;
    const owned = (p) => pending && pending.paths.some((m) => underOrAt(p, m));
    const batch = ops.filter((o) => {
      if (o.op === 'new') return !this.isAway(o.path);
      return !((o.op === 'missing' || o.op === 'massDelete') && owned(o.path || (o.paths && o.paths[0]) || ''));
    });
    this._scheduleStructureWake(wakeAt);

    this._structureLive = true;
    try {
      for (const op of batch) {
        if (gen !== this.generation) return;
        const refusal = this._structureNameError(op);
        if (refusal) {
          this._reportStructureRefusal(op, refusal);
          continue;
        }
        let stop;
        try {
          stop = await this._applyStructureOp(op, { marked, snapshot });
        } catch (err) {
          const status = err.statusCode;
          if (SESSION_KINDS.has(classifyError(err).kind) || !(status >= 400 && status < 500)) throw err;
          this._reportStructureRefusal(op, err.message);
          continue;
        }
        if (stop) return;
      }
    } catch (err) {
      console.error('[SYNC] Structure job stopped:', err.message);
      this.requestReconcile();
    } finally {
      this._structureLive = false;
    }

    if (gen !== this.generation) return;
    await this._rememberMounts();
    for (const p of marked) {
      if (this.isAway(p)) continue;
      const tracked = this.repo.getByPath(p);
      const disk = snapshot.entries.get(p);
      if (!tracked || !disk || disk.type !== 'file' || tracked.entry.type === 'folder') continue;
      if (tracked.entry.type === 'upload') await this._handleUploadChange(p);
      else await this._handleSiteChange(p);
    }

    if (state.refreshDeferred && state.held.size === 0 && state.dirty.size === 0 && !state.massDelete) {
      state.refreshDeferred = false;
      this.requestReconcile();
    }
  },

  /** What is on the disk now, null when the synced folder cannot be read. */
  async lookForMounts() {
    const snapshot = await snapshotDisk(this.syncFolder, { ignore: isIgnoredRel });
    if (snapshot.unreadable.has('')) return null;
    await this._noteMounts(snapshot);
    return snapshot;
  },

  async runStructureCatchupInLane(inventory) {
    const gen = this.generation;
    let relocated = 0;
    if (!fsSync.existsSync(this.syncFolder)) return relocated;
    const snapshot = await this.lookForMounts();
    if (!snapshot) return relocated;
    const serverPathById = new Map();
    for (const node of inventory || []) serverPathById.set(String(node.id), relPathOf(node));

    const { ops } = diffTree({
      ledger: new Map([...this.repo.entries()].filter(([, e]) => !e.path || !isIgnoredRel(e.path))),
      disk: snapshot.entries,
      unreadable: new Set([...snapshot.unreadable, ...this._structureState().away.keys()]),
      mode: 'catchup',
      now: Date.now()
    });

    for (const op of ops) {
      if (gen !== this.generation) return relocated;
      if (op.op === 'restoreLocked' && op.from !== null) {
        await this.restoreLockedFolder(op.from);
        continue;
      }
      if (op.op !== 'relocate') continue;
      const entry = this.repo.get(op.id);
      if (!entry || serverPathById.get(String(op.id)) !== entry.path) continue;
      // The live job already holds one half of this move: it pairs both, so this pass leaves the other half to it too.
      if (this.holdsPath(entry.path) || this.holdsPath(op.to)) {
        this.markDirty(entry.path);
        this.markDirty(op.to);
        continue;
      }
      // Nothing under the root's uploads folder is paired by a catch-up pass: it is restored.
      if (underLocked(entry.path)) continue;
      const from = entry.path;
      try {
        await this._applyRelocate(op);
        relocated += 1;
        for (const [id, p] of serverPathById) {
          if (p === from || p.startsWith(`${from}/`)) serverPathById.set(id, op.to + p.slice(from.length));
        }
      } catch (err) {
        if (SESSION_KINDS.has(classifyError(err).kind)) throw err;
        console.error(`[SYNC] Catch-up relocate ${entry.path} → ${op.to} failed:`, err.message);
        if (this.pathUnresolved) {
          this.pathUnresolved.add(String(op.id));
          for (const { nodeId } of this.repo.walkDescendants(entry.path)) this.pathUnresolved.add(String(nodeId));
        }
      }
    }
    return relocated;
  },

  _structureNameError(op) {
    const target = op.op === 'relocate' ? op.to : op.op === 'new' ? op.path : null;
    if (!target) return null;
    if (op.kind === 'folder') {
      const parts = target.split('/');
      if (parts.length > 5) return 'Folder depth cannot exceed 5 levels. Please reorganize your files into a shallower structure.';
      for (const part of parts) {
        const result = validateFolderName(part);
        if (!result.valid) return `Invalid folder "${part}": ${result.error}`;
      }
      return null;
    }
    const result = target.includes('/') ? validateFullPath(target) : validateFileName(target, false);
    return result.valid ? null : result.error;
  },

  _reportStructureRefusal(op, message) {
    const state = this._structureState();
    const target = op.op === 'relocate' ? op.to : op.path;
    console.error(`[SYNC] Cannot sync ${target}: ${message}`);
    const key = `${op.op}:${target}:${message}`;
    if (state.refused.has(key)) return;
    state.refused.add(key);
    this.emit('sync-error', {
      file: target,
      error: message,
      type: 'validation',
      priority: ERROR_PRIORITY.HIGH,
      action: op.op,
      canRetry: false
    });
  },

  async _applyStructureOp(op, { marked, snapshot }) {
    switch (op.op) {
      case 'restoreLocked':
        if (op.from === null) {
          this.requestReconcile();
          return true;
        }
        if ((await this.restoreLockedFolder(op.from)) === 'occupied') {
          const state = this._structureState();
          if (state.occupiedNotice !== op.from) {
            state.occupiedNotice = op.from;
            this.emit('sync-error', {
              type: 'uploads-occupied',
              priority: 1,
              file: op.from,
              userMessage: `${op.from} holds your attachments, but a different uploads folder is now in its place. Move one of them aside so attachments keep syncing.`
            });
          }
          return false;
        }
        this._structureState().occupiedNotice = null;
        this.markDirty('');
        return true;
      case 'relocate':
        await this._applyRelocate(op);
        return false;
      case 'new':
        await this._applyNew(op, { marked, snapshot });
        return false;
      case 'missing':
        await this._applyMissing(op);
        return false;
      case 'massDelete':
        this._holdMassDelete(op);
        return false;
      default:
        return false;
    }
  },

  async _applyRelocate(op) {
    const entry = this.repo.get(op.id);
    if (!entry) return;
    const from = entry.path;
    // A move into a folder made in the same batch needs that folder on the server first.
    await this.createMissingParentFolders(op.to);
    const parentId = this.resolveParentIdByPath(dirOf(op.to));
    let sent;
    if (op.shape === 'rename') sent = await this._apiRenameNode(op.id, baseOf(op.to));
    else if (op.shape === 'move') sent = await this._apiMoveNode(op.id, parentId);
    else sent = await this._apiMoveNode(op.id, parentId, baseOf(op.to));
    if (sent === false) return;

    const moved = [];
    for (const [id, e] of this.repo.entries()) {
      if (underOrAt(e.path, from)) moved.push([id, e]);
    }
    await this.repo.addTombstones(moved.map(([, e]) => e.path));
    await this.repo.apply(async (map) => {
      for (const [id, e] of moved) {
        const next = { ...e, path: op.to + e.path.slice(from.length) };
        if (String(id) === String(op.id)) next.parentId = parentId;
        map.set(id, next);
      }
    });
  },

  async _applyNew(op, { marked, snapshot }) {
    const state = this._structureState();
    if (this.repo.getByPath(op.path)) return;
    const recent = state.recentDeletes.get(op.path);
    if (recent && underLocked(op.path) && Date.now() - recent.at < RECENT_DELETE_MS && (op.kind === 'folder' || marked.has(op.path))) {
      state.recentDeletes.delete(op.path);
      try {
        await restoreNode(this.writeConn, parseInt(recent.id));
        this._mutationSeq = (this._mutationSeq || 0) + 1;
        const back = recent.subtree || [[recent.id, recent.entry]];
        await this.repo.apply(async (map) => {
          for (const [id, e] of back) {
            const disk = snapshot.entries.get(e.path);
            map.set(id, { ...e, inode: disk ? disk.inode : null });
            if (e.path !== op.path) state.recentDeletes.delete(e.path);
          }
        });
        if (op.kind === 'folder') {
          this.requestReconcile();
        } else {
          this.queueSync('change', op.path);
        }
        return;
      } catch (err) {
        console.warn(`[SYNC] Restore of node ${recent.id} failed (${err.code || err.message}); creating it as new`);
      }
    }
    if (op.kind === 'folder') {
      await this.createFolderOnServer(op.path);
      return;
    }
    if (marked.has(op.path)) this.queueSync('add', op.path);
  },

  _remoteChangedSince(id, entry, kind, nodes) {
    if (!nodes) return true;
    const node = nodes.find((n) => String(n.id) === String(id));
    if (!node) return null;
    if (relPathOf(node) !== entry.path) return true;
    if (kind === 'folder') return this.folderSubtreeChangedRemotely(entry.path, nodes);
    const baseline = this.repo.getBaseline(id);
    const etag = node.etag ?? node.checksum ?? null;
    return !baseline || !baseline.remoteEtag || baseline.remoteEtag !== etag;
  },

  async _applyMissing(op, listed = null) {
    const state = this._structureState();
    if (fsSync.existsSync(path.join(this.syncFolder, op.path))) return;
    const entry = this.repo.get(op.id);
    if (!entry || this.holdsAway(entry.path)) return;
    const nodes = listed || await this.fetchAndCacheServerNodes(0);
    const changed = this._remoteChangedSince(op.id, entry, op.kind, nodes);
    if (changed === true) {
      // A teammate changed it after this device last synced: it comes back instead of being deleted.
      state.yielded.add(entry.path);
      this.requestReconcile();
      return;
    }
    if (await this.diskLeft(op.path)) {
      this.markDirty('');
      return;
    }
    if (changed === false) {
      // The version that was judged: the server refuses the delete when a teammate adds a page to the folder after it.
      const judged = op.kind === 'folder' ? nodes.find((n) => String(n.id) === String(op.id)).structureVersion : undefined;
      const sent = await this._apiDeleteNode(op.id, { cascade: op.kind === 'folder', expectedVersion: judged });
      if (sent === false) return;
    }
    const removed = [];
    await this.repo.apply(async (map) => {
      for (const [id, e] of [...map]) {
        if (underOrAt(e.path, entry.path)) {
          removed.push([id, e]);
          map.delete(id);
        }
      }
    });
    if (changed === false) this._rememberDeletes(entry.path, removed);
  },

  _rememberDeletes(rootPath, removed) {
    if (!underLocked(rootPath)) return;
    const state = this._structureState();
    const at = Date.now();
    const subtree = removed.map(([id, e]) => [String(id), e]);
    for (const [id, e] of subtree) {
      state.recentDeletes.set(e.path, { id, entry: e, at, subtree: e.path === rootPath ? subtree : null });
    }
  },

  _holdMassDelete(op) {
    const state = this._structureState();
    const held = heldRemoval('attachments', '', op.paths.map((p, i) => ({ id: op.ids[i], path: p })));
    if (state.massDelete && state.massDelete.key === held.key) return;
    state.massDelete = { ...held, ids: op.ids, paths: op.paths, files: op.files };
    this.emit('sync-error', {
      type: 'mass-delete',
      priority: 1,
      dismissable: false,
      files: op.files,
      paths: op.paths,
      userMessage: `${op.files} attachments were removed from uploads at once. They are kept on the server until you choose to delete them there or restore them here.`
    });
  },

  /** The person's answer to one held removal. False when it is not held any more. */
  resolveRemoval(key, choice) {
    const state = this._structureState();
    const held = this.heldRemovals().find((h) => h.key === key);
    if (!held) return Promise.resolve(false);
    if (held.reason === 'attachments') return this._resolveMassDelete(choice);
    return this.serial(() => (choice === 'delete' ? this._deleteHeldInLane(key) : this._restoreHeldInLane(key)));
  },

  async _restoreHeldInLane(key) {
    const state = this._structureState();
    const held = [...state.lost.values()].find((h) => h.key === key);
    if (!held) return false;
    state.lost.delete(held.folder);
    for (const id of held.ids) {
      const p = this.repo.get(id)?.path;
      if (!p) continue;
      state.yielded.add(p);
      state.wanted.add(id);
    }
    await this._saveSyncState();
    this.requestReconcile();
    return true;
  },

  /** Deletes online what a disk lacks. The disk is looked at again first: it may have come back since the question. */
  async _deleteHeldInLane(key) {
    const state = this._structureState();
    const gen = this.generation;
    const snapshot = await this.lookForMounts();
    const held = this.heldRemovals().find((h) => h.key === key);
    if (!snapshot || !held || held.replaced || gen !== this.generation) return false;
    const listed = await this.fetchAndCacheServerNodes(0);
    if (!listed || gen !== this.generation) return false;
    const whole = (p) => this.repo.walkDescendants(p).every(({ entry }) => held.paths.has(entry.path));
    let changedOnline = false;
    let done = false;
    // A teammate changed it after this device last synced: it comes back instead of being deleted.
    const comesBack = (id, entry, kind) => {
      changedOnline = true;
      // A folder comes back with the pages that do, and not with the others.
      if (kind === 'folder') return;
      state.yielded.add(entry.path);
      state.wanted.add(String(id));
    };
    this._structureLive = true;
    try {
      const pathOf = (id) => this.repo.get(id)?.path ?? '';
      for (const id of [...held.ids].sort((a, b) => pathOf(a).length - pathOf(b).length)) {
        const entry = this.repo.get(id);
        if (!entry) continue;
        const kind = entry.type === 'folder' ? 'folder' : 'file';
        // A folder goes with all that is in it, so one that holds something that stays is left.
        if (kind === 'folder' && !whole(entry.path)) continue;
        if (this._remoteChangedSince(id, entry, kind, listed) === true) {
          comesBack(id, entry, kind);
          continue;
        }
        try {
          await this._applyMissing({ id, path: entry.path, kind }, listed);
        } catch (error) {
          if (error.statusCode !== 409) throw error;
          comesBack(id, entry, kind);
        }
        if (gen !== this.generation) return true;
      }
      done = true;
    } finally {
      this._structureLive = false;
      // What is left after an error is a new question.
      if (!done) this.markDirty('');
    }
    state.lost.delete(held.folder);
    if (held.reason === 'away') {
      state.away.delete(held.folder);
      const mounted = this.repo.getByPath(held.folder);
      if (mounted) await this._setMount([[mounted.nodeId, mounted.entry]]);
    }
    if (changedOnline) await this._saveSyncState();
    // What a teammate added while the disk was away was left alone, and is not known here yet.
    if (changedOnline || held.reason === 'away') this.requestReconcile();
    else this.markDirty('');
    return true;
  },

  _resolveMassDelete(choice) {
    const state = this._structureState();
    const pending = state.massDelete;
    if (!pending) return Promise.resolve(false);
    state.massDelete = null;
    if (choice === 'restore') {
      for (const p of pending.paths) state.yielded.add(p);
      this.requestReconcile();
      return Promise.resolve(true);
    }
    const gen = this.generation;
    return this.serial(async () => {
      this._structureLive = true;
      try {
        for (const id of pending.ids) {
          if (gen !== this.generation) break;
          const entry = this.repo.get(id);
          if (!entry || fsSync.existsSync(path.join(this.syncFolder, entry.path))) continue;
          const sent = await this._apiDeleteNode(id, { cascade: entry.type === 'folder' });
          if (sent === false) break;
          const removed = [];
          await this.repo.apply(async (map) => {
            for (const [nid, e] of [...map]) {
              if (underOrAt(e.path, entry.path)) {
                removed.push([nid, e]);
                map.delete(nid);
              }
            }
          });
          this._rememberDeletes(entry.path, removed);
        }
      } finally {
        this._structureLive = false;
      }
      return true;
    });
  }
};
