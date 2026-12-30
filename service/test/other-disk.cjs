'use strict';

// Loaded before the service: a folder that holds a file named .other-disk is on another disk, with all that is in it.

const fs = require('node:fs');
const path = require('node:path');

const elsewhere = (target) => {
  for (let dir = path.resolve(target); dir !== path.dirname(dir); dir = path.dirname(dir)) {
    if (fs.existsSync(path.join(dir, '.other-disk'))) return true;
  }
  return false;
};

for (const name of ['lstat', 'stat']) {
  const real = fs.promises[name];
  fs.promises[name] = async (target, options) => {
    const stat = await real.call(fs.promises, target, options);
    if (elsewhere(target)) stat.dev += typeof stat.dev === 'bigint' ? 1n : 1;
    return stat;
  };
}
