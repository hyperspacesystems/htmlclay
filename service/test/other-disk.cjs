'use strict';

// Loaded before the service: a folder that holds a file named .other-disk is on another disk, with all that is in it.
// One inside another is on a third.

const fs = require('node:fs');
const path = require('node:path');

const disksAbove = (target) => {
  let disks = 0;
  for (let dir = path.resolve(target); dir !== path.dirname(dir); dir = path.dirname(dir)) {
    if (fs.existsSync(path.join(dir, '.other-disk'))) disks += 1;
  }
  return disks;
};

for (const name of ['lstat', 'stat']) {
  const real = fs.promises[name];
  fs.promises[name] = async (target, options) => {
    const stat = await real.call(fs.promises, target, options);
    const disks = disksAbove(target);
    stat.dev += typeof stat.dev === 'bigint' ? BigInt(disks) : disks;
    return stat;
  };
}
