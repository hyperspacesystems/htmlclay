// What Hyperclay Desktop costs while nothing changes: the real app serves a large folder, and the processor time of the app and of
// its service together is read before the dashboard is open, while it is, and after it is closed.
//   node scripts/watcher-cpu.mjs --bin <htmlclay> [--files 100000] [--folders 4000] [--seconds 200] [--limit 0.5]
// --bin needs the service in it (service/build.mjs, then go build -tags service_bundle). --no-dashboard measures a build
// without it, and only the first part.
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { startProduct } from './served-product.mjs';

const arg = (name, fallback) => {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 ? process.argv[i + 1] : fallback;
};
const bin = arg('bin');
if (!bin) { console.error('usage: watcher-cpu.mjs --bin <htmlclay> [--files N] [--folders N] [--seconds N] [--limit PERCENT] [--no-dashboard]'); process.exit(3); }
const files = Number(arg('files', 100000));
const folders = Number(arg('folders', 4000));
const seconds = Number(arg('seconds', 200));
const limit = Number(arg('limit', 0.5));
const settle = Number(arg('settle', 20));
const withDashboard = !process.argv.includes('--no-dashboard');

const wait = (s) => new Promise((resolve) => setTimeout(resolve, s * 1000));

// Every process as { pid, parent, name, seconds }. ps counts whole seconds on Linux, where a tick of /proc is 10 ms.
const processes = {
  linux: () => readdirSync('/proc').filter((name) => /^\d+$/.test(name)).flatMap((name) => {
    try {
      const stat = readFileSync(`/proc/${name}/stat`, 'utf8');
      const field = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
      return [{ pid: Number(name), parent: Number(field[1]), name: stat.slice(stat.indexOf('(') + 1, stat.lastIndexOf(')')), seconds: (Number(field[11]) + Number(field[12])) / 100 }];
    } catch {
      return [];
    }
  }),
  darwin: () => execFileSync('ps', ['-A', '-o', 'pid=,ppid=,time=,comm='], { encoding: 'utf8' }).trim().split('\n').map((line) => {
    const [pid, parent, clock, ...command] = line.trim().split(/\s+/);
    return { pid: Number(pid), parent: Number(parent), name: path.basename(command.join(' ')), seconds: clock.split(/[:-]/).reduce((sum, part) => sum * 60 + Number(part), 0) };
  }),
  win32: () => JSON.parse(execFileSync('powershell', ['-NoProfile', '-Command',
    'Get-CimInstance Win32_Process | Select-Object ProcessId,ParentProcessId,Name,KernelModeTime,UserModeTime | ConvertTo-Json -Compress'],
  { encoding: 'utf8', maxBuffer: 64 << 20 })).map((p) => ({ pid: p.ProcessId, parent: p.ParentProcessId, name: p.Name, seconds: (Number(p.KernelModeTime) + Number(p.UserModeTime)) / 1e7 })),
}[process.platform];

function appProcesses(pid) {
  const all = processes();
  const app = all.filter((p) => p.pid === pid);
  for (const parent of app) app.push(...all.filter((p) => p.parent === parent.pid && !app.includes(p)));
  return app;
}

// After its start the app reads every HTML file once, for the offline copies: 90 seconds for 10,000 of them on Windows, with
// breaks. So it is over when a whole minute was quiet.
async function startWork(product) {
  const start = performance.now();
  for (let quiet = 0; ;) {
    const before = appProcesses(product.pid);
    const at = performance.now();
    await wait(20);
    const spent = appProcesses(product.pid).reduce((sum, p) => sum + p.seconds - (before.find((b) => b.pid === p.pid)?.seconds ?? 0), 0);
    const passed = (performance.now() - start) / 1000;
    quiet = spent / (performance.now() - at) * 1e5 < limit * 2 ? quiet + 1 : 0;
    if (quiet === 3) return console.log(`the work after the start was over within ${passed.toFixed(0)}s`);
    if (passed > 600) return console.log('the app is still busy 10 minutes after its start');
  }
}

const verdicts = [];
async function measure(product, name) {
  const before = appProcesses(product.pid);
  const start = performance.now();
  await wait(seconds);
  const waited = (performance.now() - start) / 1000;
  const after = appProcesses(product.pid);
  const elapsed = (performance.now() - start) / 1000;
  const same = before.map((p) => p.pid).sort().join() === after.map((p) => p.pid).sort().join();
  const sum = (list) => list.reduce((total, p) => total + p.seconds, 0);
  const percent = (sum(after) - sum(before)) / elapsed * 100;
  const each = after.map((p) => `${p.name} ${(p.seconds - (before.find((b) => b.pid === p.pid)?.seconds ?? 0)).toFixed(2)} s`).join(', ');
  // A virtual machine on a busy computer stands still for minutes, and what it does then costs more than it says.
  if (waited > seconds * 1.2) throw new Error(`${seconds} seconds took ${waited.toFixed(0)}: this computer is too busy to measure on`);
  const pass = percent < limit && same && after.length > (withDashboard ? 1 : 0);
  verdicts.push(pass);
  console.log(`watcher-cpu ${process.platform} files=${files} folders=${folders} ${name}: ${percent.toFixed(3)}% of one core over ${elapsed.toFixed(0)}s (${each})${same ? '' : ', a process started or ended'} ${pass ? 'PASS' : 'FAIL'}`);
}

function request(product, address, headers) {
  const url = new URL(address);
  return new Promise((resolve, reject) => {
    http.get({ host: '127.0.0.1', port: product.port, path: url.pathname + url.search, headers: { Host: url.host, ...headers } }, (response) => {
      resolve(response.setEncoding('utf8'));
    }).on('error', reject);
  });
}

async function textOf(response) {
  let text = '';
  for await (const chunk of response) text += chunk;
  return text;
}

// Opens the served folder's own address as a person does, which leads to the dashboard, and answers how its page calls it.
async function enterDashboard(product) {
  const typed = { 'Sec-Fetch-Site': 'none', 'Sec-Fetch-Mode': 'navigate', 'Sec-Fetch-Dest': 'document', Accept: 'text/html' };
  let address = `${product.url}/`;
  let cookie = '';
  for (let hop = 0; hop < 6; hop++) {
    const response = await request(product, address, { ...typed, ...(cookie && { Cookie: cookie }) });
    const text = await textOf(response);
    cookie = response.headers['set-cookie']?.[0].split(';')[0] ?? cookie;
    if (response.headers.location) {
      address = new URL(response.headers.location, address).href;
      continue;
    }
    const token = /<meta name="workspace-token" content="([^"]+)">/.exec(text)?.[1];
    if (!token) break;
    const origin = new URL(address).origin;
    return async (pathname) => {
      const answer = await request(product, origin + pathname, { 'X-Workspace-Token': token, 'Sec-Fetch-Site': 'same-origin', Cookie: cookie });
      if (answer.statusCode !== 200) throw new Error(`the dashboard answered ${answer.statusCode} for ${pathname}`);
      return answer;
    };
  }
  throw new Error(`${address} is not the dashboard; is the service in this build?`);
}

// The list and the stream of changes, as the dashboard in a browser holds them.
async function openDashboard(product) {
  const call = await enterDashboard(product);
  const streams = [await call('/api/events'), await call('/api/app/events')];
  let heard = '';
  for (const stream of streams) stream.on('data', (chunk) => { heard += chunk; }).on('error', () => {});
  const [served] = JSON.parse(await textOf(await call('/api/roots')));
  const { entries } = JSON.parse(await textOf(await call(`/api/roots/${encodeURIComponent(served.id)}/tree`)));
  if (entries.length < files) throw new Error(`the dashboard lists ${entries.length} names, want at least ${files}`);
  return { hears: (name) => heard.includes(name), close: () => streams.forEach((stream) => stream.destroy()) };
}

const root = mkdtempSync(path.join(os.homedir(), 'watcher-cpu-'));
let product;
let dashboard;

// An idle app that watches nothing costs nothing either, so the dashboard has to hear of a new file.
async function hearsAnEdit(name) {
  writeFileSync(path.join(root, 'd0001', name), 'new\n');
  const start = performance.now();
  while (!dashboard.hears(name)) {
    if (performance.now() - start > 10000) throw new Error(`the dashboard did not hear of ${name} in 10 seconds`);
    await wait(0.05);
  }
  console.log(`the dashboard heard of a new file after ${((performance.now() - start) / 1000).toFixed(1)}s`);
}

try {
  for (let i = 0; i < files; i++) {
    const dir = path.join(root, `d${String(i % folders).padStart(4, '0')}`);
    if (i < folders) mkdirSync(dir);
    if (i % 10) writeFileSync(path.join(dir, `f${i}.txt`), `file ${i}\n`);
    else writeFileSync(path.join(dir, `f${i}.html`), `<!DOCTYPE html><html><body><p>${i}</p></body></html>\n`);
  }
  product = await startProduct({ bin, root, name: 'cpu', log: path.join(os.tmpdir(), `watcher-cpu-${process.pid}.log`) });
  await wait(settle);
  await startWork(product);
  await measure(product, 'before the dashboard');
  if (withDashboard) {
    dashboard = await openDashboard(product);
    await hearsAnEdit('first.txt');
    await wait(settle);
    await measure(product, 'dashboard open');
    await hearsAnEdit('second.txt');
    dashboard.close();
    await wait(settle);
    await measure(product, 'dashboard closed');
  }
  process.exitCode = verdicts.every(Boolean) ? 0 : 1;
} finally {
  dashboard?.close();
  if (product) await product.stop();
  rmSync(root, { recursive: true, force: true });
}
