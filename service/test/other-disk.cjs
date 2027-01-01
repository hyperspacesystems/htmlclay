'use strict';

// Loaded before the service: a folder that holds a file named .other-disk is on another disk, with all that is in it.
// One inside another is on a third. With "no birth time" in the file it is as with sshfs, where the system gives no time of
// creation and the top folder has the same number on every server.

const fs = require('node:fs');
const path = require('node:path');

const real = {};
for (const name of ['lstat', 'stat']) {
  real[name] = fs.promises[name];
  fs.promises[name] = async (target, options) => {
    const stat = await real[name].call(fs.promises, target, options);
    for (let dir = path.resolve(target); dir !== path.dirname(dir); dir = path.dirname(dir)) {
      const marker = path.join(dir, '.other-disk');
      if (!fs.existsSync(marker)) continue;
      const big = typeof stat.dev === 'bigint';
      stat.dev += big ? 1n : 1;
      if (fs.readFileSync(marker, 'utf8') !== 'no birth time') continue;
      stat.birthtimeMs = big ? 0n : 0;
      if (big) stat.birthtimeNs = 0n;
      if (dir === path.resolve(target)) stat.ino = big ? 1n : 1;
    }
    return stat;
  };
}
