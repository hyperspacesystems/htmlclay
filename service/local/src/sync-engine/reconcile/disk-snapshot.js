const fs = require('fs/promises');
const path = require('path');
const { identityOf } = require('../node-map');
const { isNestedSyncRoot } = require('../file-operations');

// The number the system gave a disk, which it gives again to the next one, and the identity of the disk's top folder.
const diskOf = (stat) => `${stat.dev}/${identityOf(stat)}`;
const identityOfDisk = (disk) => disk.slice(disk.indexOf('/') + 1);

const byName = (a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);

async function snapshotDisk(root, { ignore = () => false } = {}) {
  const entries = new Map();
  const unreadable = new Set();
  // The folders a disk or a server is mounted on, each with that disk (diskOf).
  const mounts = new Map();

  async function walk(rel, disk) {
    let dirents;
    try {
      dirents = await fs.readdir(path.join(root, rel), { withFileTypes: true });
    } catch (err) {
      if (err.code !== 'ENOENT' && err.code !== 'ENOTDIR') unreadable.add(rel);
      return;
    }
    dirents.sort(byName);
    for (const dirent of dirents) {
      const childRel = rel ? `${rel}/${dirent.name}` : dirent.name;
      if (dirent.isSymbolicLink() || ignore(childRel, dirent)) continue;
      let stat;
      try {
        stat = await fs.lstat(path.join(root, childRel), { bigint: true });
      } catch (err) {
        if (err.code !== 'ENOENT') unreadable.add(childRel);
        continue;
      }
      if (stat.isDirectory()) {
        if (isNestedSyncRoot(path.join(root, childRel))) continue;
        entries.set(childRel, { type: 'folder', inode: identityOf(stat) });
        if (stat.dev !== disk) mounts.set(childRel, diskOf(stat));
        await walk(childRel, stat.dev);
      } else if (stat.isFile()) {
        entries.set(childRel, {
          type: 'file',
          inode: identityOf(stat),
          size: Number(stat.size),
          mtimeMs: Number(stat.mtimeMs)
        });
      }
    }
  }

  let top;
  try {
    top = await fs.stat(root, { bigint: true });
  } catch (err) {
    if (err.code !== 'ENOENT') unreadable.add('');
    return { entries, unreadable, mounts };
  }
  await walk('', top.dev);
  return { entries, unreadable, mounts };
}

module.exports = { snapshotDisk, diskOf, identityOfDisk };
