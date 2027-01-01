'use strict';

// Hyperclay Desktop's live-room service: Hyperclay Local's room code (service/local, htmlclay's own
// source since SP18a) as a child of the Go host. Go starts it, so the protocol is
// the trial's (local/trial/protocol/v1.md, "Transport and bootstrap"): stdin's
// first line is {"v":1,"secret":"<64 hex>"}, answered with READY {"url","epoch","pid"};
// a later {"host":{"url","secret","epoch","roots"}} line is answered with ATTACHED; end
// of stdin shuts the service down. A secret is never an argument or an env var.
// After ATTACHED, a {"sync":...} line hands over or clears the sync key (sync.cjs);
// a line that is not JSON is answered SYNC KEY REFUSED and never echoed.
//
// Usage: main.cjs --data-dir <absolute dir>, or main.cjs --self-check (self-check.cjs)
// The data dir is the only place the service may keep files of its own: sync's
// metadata (<data dir>/sync-meta) and logs (<data dir>/logs). Every write in a
// served folder goes through Go.
//
// Exit codes: 0 after end of stdin, 2 for bad arguments, 3 for a bad bootstrap line
// or a failure while running.

const fs = require('fs');
const path = require('path');
const readline = require('readline');

function parseArgs(argv) {
  let dataDir = null;
  for (let i = 0; i < argv.length; i += 1) {
    if (argv[i] === '--data-dir' && i + 1 < argv.length) {
      dataDir = argv[i + 1];
      i += 1;
    } else {
      return { error: `unknown argument ${JSON.stringify(argv[i])}` };
    }
  }
  if (!dataDir) return { error: '--data-dir <absolute dir> is required' };
  if (!path.isAbsolute(dataDir)) return { error: '--data-dir must be an absolute path' };
  return { dataDir };
}

class BootstrapError extends Error {}

async function run(dataDir) {
  fs.mkdirSync(dataDir, { recursive: true, mode: 0o700 });
  // Page compaction needs its worker file beside the service; it stays off, as in
  // the trial, until M4 tests it.
  process.env.HYPERCLAY_PAGE_COMPACTION = '0';
  const { createTrialService } = require('./local/trial/service.cjs');
  const { mountShell } = require('./shell.cjs');
  const { keepUnsavedEdits } = require('./recover.cjs');
  const { installGate } = require('./sync-net.cjs');
  const { createSync, mountSync } = require('./sync.cjs');

  const lines = readline.createInterface({ input: process.stdin, crlfDelay: Infinity })[Symbol.asyncIterator]();
  const first = await lines.next();
  if (first.done) throw new BootstrapError('no bootstrap line on stdin');
  let boot;
  try {
    boot = JSON.parse(first.value);
  } catch {
    throw new BootstrapError('the bootstrap line is not JSON');
  }
  if (!boot || boot.v !== 1 || typeof boot.secret !== 'string' || !/^[0-9a-f]{64}$/.test(boot.secret)) {
    throw new BootstrapError('the bootstrap line needs v 1 and a 64-hex secret');
  }
  const service = createTrialService({ secret: boot.secret });
  const sync = createSync({ gate: installGate(), service, dataDir });
  keepUnsavedEdits(service);
  // The bundle's bootstrap type carries appVersion but nothing reads it.
  const shell = mountShell(service, { appVersion: '' });
  mountSync(service, sync);
  const url = await service.listen();
  process.stdout.write(`READY ${JSON.stringify({ url, epoch: service.epoch, pid: process.pid })}\n`);
  for (;;) {
    const next = await lines.next();
    if (next.done) break;
    if (!next.value.trim()) continue;
    let message;
    try {
      message = JSON.parse(next.value);
    } catch {
      process.stdout.write('SYNC KEY REFUSED\n');
      continue;
    }
    if (message && message.host) {
      await service.attachGo(message.host);
      process.stdout.write('ATTACHED\n');
    } else if (message && 'sync' in message) {
      process.stdout.write(`${await sync.handle(message.sync)}\n`);
    }
  }
  await sync.stopAll();
  sync.close();
  await shell.close();
  await service.close();
}

// A promise nothing awaits must not end the service: every folder's live streams and rooms live in
// this process. It is logged, as the headless runner (svc.cjs) logs one.
process.on('unhandledRejection', (error) => {
  console.error('[htmlclay-service] unhandled rejection:', (error && error.stack) || error);
});

if (process.argv[2] === '--self-check') {
  require('./self-check.cjs')();
  return;
}

const args = parseArgs(process.argv.slice(2));
if (args.error) {
  console.error(`[htmlclay-service] ${args.error}`);
  process.exit(2);
}
run(args.dataDir).then(() => process.exit(0), (error) => {
  console.error('[htmlclay-service]', error instanceof BootstrapError ? error.message : (error && error.stack) || error);
  process.exit(3);
});
