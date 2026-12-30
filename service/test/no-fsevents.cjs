'use strict';

// Loaded before the service to run it from source as the app ships it: build.mjs leaves the fsevents
// add-on out, and with it chokidar would watch another way than on anybody's Mac.

const Module = require('node:module');

const load = Module._load;
Module._load = function (request, ...rest) {
  if (request === 'fsevents') throw Object.assign(new Error("Cannot find module 'fsevents'"), { code: 'MODULE_NOT_FOUND' });
  return load.call(this, request, ...rest);
};
