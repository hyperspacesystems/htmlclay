import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import test, { after } from 'node:test';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const repo = path.resolve(here, '..', '..');
const shScript = path.join(repo, 'website', 'install.sh');
const psScript = path.join(repo, 'website', 'install.ps1');

const LATEST = '9.9.9';
const NAMES = [
  'Hyperclay-Desktop-linux-amd64.tar.gz',
  'Hyperclay-Desktop-linux-arm64.tar.gz',
  'Hyperclay-Desktop-windows-amd64.zip',
  'Hyperclay-Desktop-windows-arm64.zip',
  `Hyperclay-Desktop-${LATEST}-universal.dmg`,
];

const serverTimeout = 30000;
const servers = new Set();
const tempDirs = new Set();

const hasPwsh = (() => {
  const probe = spawnSync('pwsh', ['-NoProfile', '-NonInteractive', '-Command', 'exit 0']);
  return probe.status === 0;
})();

const hasPython3 = (() => {
  const probe = spawnSync('python3', ['--version']);
  return probe.status === 0;
})();

const hasOsascript = process.platform === 'darwin' && fs.existsSync('/usr/bin/osascript');

const withoutJq = hasPython3 || hasOsascript ? false : 'neither python3 nor osascript is here to read the release info';

function checksum(buffer) {
  return crypto.createHash('sha256').update(buffer).digest('hex');
}

function closeServer(server) {
  servers.delete(server);
  return new Promise((resolve) => {
    if (!server.listening) {
      resolve();
      return;
    }
    server.close(() => resolve());
  });
}

function makeTempDir() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'htmlclay-install-test-'));
  tempDirs.add(dir);
  return dir;
}

function fixture({ tamper = false, disagree = false, missing = false, nullSha256 = false, html = false } = {}) {
  const payloads = new Map(NAMES.map((name) => [name, Buffer.from(`payload for ${name}`)]));
  const hashes = new Map(NAMES.map((name) => [name, checksum(payloads.get(name))]));
  const otherHash = checksum('a different checksum list');
  const sha256 = {};
  if (!missing) {
    for (const name of NAMES) sha256[name] = hashes.get(name);
  }
  const releaseInfo = JSON.stringify({ schema: 2, latest: LATEST, files: NAMES, sha256: nullSha256 ? null : sha256 });
  const sums = `${NAMES.map((name) => `${disagree ? otherHash : hashes.get(name)}  ${name}`).join('\n')}\n`;
  const requests = [];
  const server = http.createServer((request, response) => {
    const pathname = new URL(request.url, 'http://127.0.0.1').pathname;
    requests.push(pathname);
    if (pathname === '/htmlclay-release-info.json') {
      if (html) {
        response.writeHead(200, { 'content-type': 'text/html' });
        response.end('<html>Sign in</html>');
        return;
      }
      response.writeHead(200, { 'content-type': 'application/json' });
      response.end(releaseInfo);
      return;
    }
    if (pathname === '/SHA256SUMS') {
      response.writeHead(200, { 'content-type': 'text/plain' });
      response.end(sums);
      return;
    }
    const name = pathname.slice(1);
    if (payloads.has(name)) {
      const body = tamper ? Buffer.concat([payloads.get(name), Buffer.from(' tampered')]) : payloads.get(name);
      response.writeHead(200, { 'content-type': 'application/octet-stream', 'content-length': body.length });
      response.end(body);
      return;
    }
    response.writeHead(404, { 'content-type': 'text/plain' });
    response.end('not found');
  });
  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      servers.add(server);
      const { port } = server.address();
      resolve({
        base: `http://127.0.0.1:${port}`,
        requests,
        payloadRequests: (name) => requests.filter((request) => request === `/${name}`).length,
      });
    });
  });
}

function run(command, args, env, input = '') {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { cwd: repo, env, stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';
    child.stdout.setEncoding('utf8');
    child.stderr.setEncoding('utf8');
    child.stdout.on('data', (chunk) => {
      stdout += chunk;
    });
    child.stderr.on('data', (chunk) => {
      stderr += chunk;
    });
    child.on('error', reject);
    child.on('close', (status) => resolve({ status, stdout, stderr }));
    child.stdin.on('error', () => {});
    child.stdin.end(input);
  });
}

function bashEnv(base, tmpdir) {
  return { ...process.env, HTMLCLAY_RELEASE_BASE: base, TMPDIR: tmpdir };
}

function psEnv(base, tmpdir) {
  return {
    ...process.env,
    HTMLCLAY_RELEASE_BASE: base,
    PROCESSOR_ARCHITECTURE: 'AMD64',
    LOCALAPPDATA: tmpdir,
    TMPDIR: tmpdir,
    TEMP: tmpdir,
    TMP: tmpdir,
  };
}

function restrictedEnv(base, tmpdir) {
  const bin = path.join(tmpdir, 'bin');
  fs.mkdirSync(bin, { recursive: true });
  const names = ['bash', 'curl', 'mktemp', 'awk', 'grep', 'head', 'sha256sum', 'shasum', 'uname', 'rm', 'mkdir', 'printf', 'cat', 'python3'];
  if (process.platform === 'darwin') names.push('osascript');
  const dirs = (process.env.PATH || '').split(path.delimiter).filter(Boolean);
  for (const name of names) {
    for (const dir of dirs) {
      const tool = path.join(dir, name);
      if (fs.existsSync(tool)) {
        fs.symlinkSync(tool, path.join(bin, name));
        break;
      }
    }
  }
  return { ...process.env, HTMLCLAY_RELEASE_BASE: base, TMPDIR: tmpdir, PATH: bin };
}

function platformFile() {
  if (process.platform === 'darwin') return `Hyperclay-Desktop-${LATEST}-universal.dmg`;
  if (process.platform === 'linux') return `htmlclay-linux-${process.arch === 'arm64' ? 'arm64' : 'amd64'}.tar.gz`;
  return '';
}

function runBash(base, tmpdir) {
  return run('bash', ['website/install.sh', '--dry-run'], bashEnv(base, tmpdir));
}

function runPwsh(base, tmpdir) {
  return run(
    'pwsh',
    ['-NoProfile', '-NonInteractive', '-File', 'website/install.ps1', '-DryRun'],
    psEnv(base, tmpdir),
  );
}

after(async () => {
  for (const server of [...servers]) await closeServer(server);
  for (const dir of tempDirs) fs.rmSync(dir, { recursive: true, force: true });
});

test('neither install script pins a version or a checksum, which would go stale at the next release', { timeout: serverTimeout }, () => {
  for (const file of [shScript, psScript]) {
    const text = fs.readFileSync(file, 'utf8');
    assert.doesNotMatch(text, /\b\d+\.\d+\.\d+\b/, `${path.basename(file)} names a version`);
    assert.doesNotMatch(text, /\b[0-9a-f]{64}\b/i, `${path.basename(file)} names a checksum`);
  }
});

test('a dry run reports a matching checksum and would install the latest version, and leaves no download behind', { timeout: serverTimeout }, async () => {
  const release = await fixture();
  const tmpdir = makeTempDir();
  const result = await runBash(release.base, tmpdir);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /Checksum matches\./);
  assert.match(result.stdout, /Dry run: would install Hyperclay Desktop 9\.9\.9/);
  assert.deepEqual(fs.readdirSync(tmpdir), []);
});

test('a download whose bytes do not match the checksum fails and installs nothing', { timeout: serverTimeout }, async () => {
  const release = await fixture({ tamper: true });
  const tmpdir = makeTempDir();
  const result = await runBash(release.base, tmpdir);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /The checksum does not match\. Nothing was installed\./);
  assert.doesNotMatch(result.stdout, /Dry run/);
});

test('two checksum lists that disagree fail before the file is downloaded', { timeout: serverTimeout }, async () => {
  const release = await fixture({ disagree: true });
  const tmpdir = makeTempDir();
  const result = await runBash(release.base, tmpdir);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /The two checksum lists disagree\./);
  assert.equal(release.payloadRequests(platformFile()), 0);
});

test('a release that lists no checksum for the file fails instead of installing it', { timeout: serverTimeout }, async () => {
  const release = await fixture({ missing: true });
  const tmpdir = makeTempDir();
  const result = await runBash(release.base, tmpdir);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /does not list a checksum/);
});

test('a script download cut short runs nothing, and the whole script through stdin does run', { timeout: serverTimeout }, async () => {
  const script = fs.readFileSync(shScript);
  const half = script.subarray(0, Math.floor(script.length / 2));
  const cut = await fixture();
  const cutTmp = makeTempDir();
  await run('bash', ['-s', '--', '--dry-run'], bashEnv(cut.base, cutTmp), half);
  assert.deepEqual(cut.requests, []);

  const whole = await fixture();
  const wholeTmp = makeTempDir();
  const result = await run('bash', ['-s', '--', '--dry-run'], bashEnv(whole.base, wholeTmp), script);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /Dry run: would install Hyperclay Desktop 9\.9\.9/);
});

test('a script download cut anywhere inside the last line runs nothing, and the whole script does run', { timeout: serverTimeout }, async () => {
  const script = fs.readFileSync(shScript);
  const text = script.toString('utf8');
  const lastLineStart = text.lastIndexOf('\n', text.length - 2) + 1;
  const lastLine = text.slice(lastLineStart).replace(/\n$/, '');
  const cut = await fixture();
  const cutTmp = makeTempDir();
  for (let kept = 0; kept < lastLine.length; kept += 1) {
    const prefix = Buffer.concat([script.subarray(0, lastLineStart), Buffer.from(lastLine.slice(0, kept))]);
    const result = await run('bash', ['-s', '--', '--dry-run'], bashEnv(cut.base, cutTmp), prefix);
    assert.doesNotMatch(result.stdout, /Reading the latest/, `a cut ${kept} bytes into the last line ran main`);
  }
  assert.deepEqual(cut.requests, []);

  const whole = await fixture();
  const wholeTmp = makeTempDir();
  const result = await run('bash', ['-s', '--', '--dry-run'], bashEnv(whole.base, wholeTmp), script);
  assert.equal(result.status, 0, result.stderr);
  assert.ok(whole.requests.includes('/htmlclay-release-info.json'));
});

test('a release info that arrives as a Wi-Fi sign-in page fails plainly, with no traceback', { timeout: serverTimeout }, async (t) => {
  await t.test('with jq on PATH', async () => {
    const release = await fixture({ html: true });
    const tmpdir = makeTempDir();
    const result = await runBash(release.base, tmpdir);
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /Nothing was installed\./);
    assert.doesNotMatch(result.stdout + result.stderr, /Traceback|SyntaxError/);
  });

  await t.test('with jq hidden and only the release reader the system ships', { skip: withoutJq }, async () => {
    const release = await fixture({ html: true });
    const result = await run('bash', ['website/install.sh', '--dry-run'], restrictedEnv(release.base, makeTempDir()));
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /Nothing was installed\./);
    assert.doesNotMatch(result.stdout + result.stderr, /Traceback|SyntaxError/);
  });
});

test('release info whose sha256 is null fails instead of reading it as a checksum', { timeout: serverTimeout, skip: withoutJq }, async () => {
  const release = await fixture({ nullSha256: true });
  const result = await run('bash', ['website/install.sh', '--dry-run'], restrictedEnv(release.base, makeTempDir()));
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /does not list a checksum/);
  assert.doesNotMatch(result.stdout, /Dry run/);
});

test('the PowerShell installer matches the same checksum rules', { timeout: serverTimeout, skip: !hasPwsh }, async (t) => {
  await t.test('dry run', async () => {
    const release = await fixture();
    const tmpdir = makeTempDir();
    const result = await runPwsh(release.base, tmpdir);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout + result.stderr, /Checksum matches\./);
    assert.match(result.stdout + result.stderr, /Dry run: would install Hyperclay Desktop 9\.9\.9/);
    assert.deepEqual(fs.readdirSync(tmpdir), []);
  });

  await t.test('tampered download', async () => {
    const release = await fixture({ tamper: true });
    const tmpdir = makeTempDir();
    const result = await runPwsh(release.base, tmpdir);
    assert.notEqual(result.status, 0);
    assert.match(result.stdout + result.stderr, /The checksum does not match\. Nothing was installed\./);
    assert.doesNotMatch(result.stdout + result.stderr, /Dry run/);
  });

  await t.test('checksum lists that disagree', async () => {
    const release = await fixture({ disagree: true });
    const tmpdir = makeTempDir();
    const result = await runPwsh(release.base, tmpdir);
    assert.notEqual(result.status, 0);
    assert.match(result.stdout + result.stderr, /The two checksum lists disagree\./);
    assert.equal(release.payloadRequests('Hyperclay-Desktop-windows-amd64.zip'), 0);
  });

  await t.test('no checksum for the file', async () => {
    const release = await fixture({ missing: true });
    const tmpdir = makeTempDir();
    const result = await runPwsh(release.base, tmpdir);
    assert.notEqual(result.status, 0);
    assert.match(result.stdout + result.stderr, /does not list a checksum/);
  });
});
