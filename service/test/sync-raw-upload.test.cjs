'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('node:http');
const { createHash, randomBytes } = require('node:crypto');
const { createNode, putNodeContent } = require('../local/src/sync-engine/api-client.js');

const MiB = 1024 * 1024;

// A server that answers the sync wire for uploads: the raw lane (begin, parts)
// plus the create and write that name the upload or carry base64. Every request
// is kept whole, and the parts of an upload are reassembled per upload id.
function fakeSync(t, { rawLane = true, partSize = 8 * MiB, parts = 2 } = {}) {
  const seen = [];
  const uploads = new Map();
  let next = 0;
  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on('data', (chunk) => chunks.push(chunk));
    req.on('end', () => {
      const body = Buffer.concat(chunks);
      seen.push({ method: req.method, path: req.url, headers: req.headers, body });
      const send = (status, payload) => {
        res.writeHead(status, { 'content-type': 'application/json' });
        res.end(JSON.stringify(payload));
      };
      if (req.method === 'POST' && req.url === '/_/sync/uploads') {
        if (!rawLane) return send(404, { msg: 'no raw upload lane' });
        next += 1;
        const uploadId = `upload-${next}`;
        uploads.set(uploadId, { parts: [] });
        return send(200, { success: true, uploadId, partSize, parts });
      }
      const part = /^\/_\/sync\/uploads\/([^/]+)\/(\d+)$/.exec(req.url);
      if (req.method === 'PUT' && part) {
        const upload = uploads.get(decodeURIComponent(part[1]));
        if (!upload) return send(404, { msg: 'no such upload' });
        upload.parts[Number(part[2]) - 1] = body;
        return send(200, { success: true });
      }
      if (req.method === 'POST' && req.url === '/_/sync/nodes') {
        return send(200, {
          success: true,
          node: { id: 42, type: 'upload', name: 'big.bin', parentId: 0, path: 'big.bin' },
          etag: 'etag-1',
          checksum: 'checksum-1',
          structureVersion: 'v1'
        });
      }
      if (req.method === 'PUT' && /^\/_\/sync\/nodes\/\d+\/content$/.test(req.url)) {
        return send(200, { success: true, nodeId: 42, checksum: 'checksum-1', size: body.length });
      }
      return send(404, { msg: `unexpected ${req.method} ${req.url}` });
    });
  });
  t.after(() => server.closeAllConnections() || server.close());
  const url = new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(`http://127.0.0.1:${server.address().port}`)));
  return url.then((base) => ({
    url: base,
    seen,
    uploads,
    reassembled: (uploadId) => Buffer.concat(uploads.get(uploadId).parts),
    uploadRequests: () => seen.filter((r) => r.path.startsWith('/_/sync/uploads')).map((r) => `${r.method} ${r.path}`),
    find: (method, path) => seen.find((r) => r.method === method && r.path === path),
    json: (request) => JSON.parse(request.body.toString('utf8')),
  }));
}

const connFor = (server, overrides = {}) => ({
  serverUrl: server.url,
  syncBase: '/_/sync',
  apiKey: `hcsk_${'a'.repeat(64)}`,
  accountId: 7,
  protocol: 2,
  rawUpload: true,
  ...overrides,
});

test('a 9 MiB attachment goes through begin, two raw parts and a create that names the upload', async (t) => {
  const server = await fakeSync(t, { partSize: 8 * MiB, parts: 2 });
  const buffer = randomBytes(9 * MiB);

  await createNode(connFor(server), { type: 'upload', name: 'big.bin', parentId: 0, content: buffer });

  const begin = server.find('POST', '/_/sync/uploads');
  assert.ok(begin, 'the begin call was made');
  const declaration = server.json(begin);
  assert.equal(declaration.size, buffer.length);
  assert.equal(declaration.sha256, createHash('sha256').update(buffer).digest('hex'));

  const uploadId = [...server.uploads.keys()][0];
  const parts = server.seen.filter((r) => r.method === 'PUT' && r.path.startsWith('/_/sync/uploads/'));
  assert.deepEqual(parts.map((r) => r.path), [
    `/_/sync/uploads/${uploadId}/1`,
    `/_/sync/uploads/${uploadId}/2`
  ]);
  assert.ok(server.reassembled(uploadId).equals(buffer), 'the parts reassemble to the bytes');

  const create = server.json(server.find('POST', '/_/sync/nodes'));
  assert.equal(create.uploadId, uploadId);
  assert.equal('content' in create, false, 'the create carries no content');
});

test('a raw write keeps its If-Match precondition', async (t) => {
  const server = await fakeSync(t, { partSize: 8 * MiB, parts: 2 });
  const buffer = randomBytes(9 * MiB);

  await putNodeContent(connFor(server), 42, buffer, { ifMatch: 'abc' });

  const write = server.find('PUT', '/_/sync/nodes/42/content');
  assert.ok(write, 'the content write was made');
  assert.equal(write.headers['if-match'], '"abc"');
  const body = server.json(write);
  assert.equal(body.uploadId, [...server.uploads.keys()][0]);
  assert.equal('content' in body, false, 'the write carries no content');
});

test('a small attachment still goes as base64', async (t) => {
  const server = await fakeSync(t);
  const buffer = randomBytes(1024);

  await createNode(connFor(server), { type: 'upload', name: 'small.bin', parentId: 0, content: buffer });

  assert.deepEqual(server.uploadRequests(), []);
  const create = server.json(server.find('POST', '/_/sync/nodes'));
  assert.equal(create.content, buffer.toString('base64'));
});

test("without the server's rawUpload feature a large attachment goes as base64", async (t) => {
  const server = await fakeSync(t);
  const buffer = randomBytes(9 * MiB);

  await createNode(connFor(server, { rawUpload: false }), { type: 'upload', name: 'big.bin', parentId: 0, content: buffer });

  assert.deepEqual(server.uploadRequests(), []);
  const create = server.json(server.find('POST', '/_/sync/nodes'));
  assert.equal(create.content, buffer.toString('base64'));
});

test('a server without the raw lane gets the same bytes as base64', async (t) => {
  const server = await fakeSync(t, { rawLane: false });
  const buffer = randomBytes(9 * MiB);

  await createNode(connFor(server), { type: 'upload', name: 'big.bin', parentId: 0, content: buffer });

  assert.ok(server.find('POST', '/_/sync/uploads'), 'the begin call was tried');
  const create = server.json(server.find('POST', '/_/sync/nodes'));
  assert.equal('uploadId' in create, false, 'the create names no upload');
  assert.ok(Buffer.from(create.content, 'base64').equals(buffer), 'the base64 decodes to the bytes');
});

test('a page never takes the raw lane', async (t) => {
  const server = await fakeSync(t);
  const page = 'x'.repeat(9 * MiB);

  await createNode(connFor(server), { type: 'site', name: 'page.html', parentId: 0, content: page });

  assert.deepEqual(server.uploadRequests(), []);
  const create = server.json(server.find('POST', '/_/sync/nodes'));
  assert.equal(create.content, page);
});
