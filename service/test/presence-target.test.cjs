'use strict';

// The service's presence-target.js is a CommonJS copy of ClayJS's reference: a Sheet
// cursor the client publishes and the relay refuses would vanish between tabs, so the
// two must accept and refuse the same values for the same reasons.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const ours = require('../local/src/main/presence-target.js');

const CLAYJS_TARGET = path.join(__dirname, '..', '..', '..', 'clayjs', 'src', 'sync', 'presence-target.js');
const GRID = { kind: 'grid', v: 1, tab: 's1', anchor: ['r4', 'c2'], head: ['r9', 'c5'] };

test('a grid cursor is accepted with its ids and its edit mark', () => {
  assert.deepEqual(ours.validateTarget(GRID), { ok: true, target: GRID });
  assert.deepEqual(ours.validateTarget({ ...GRID, edit: true }), { ok: true, target: { ...GRID, edit: true } });
});

test('a grid cursor with a bad id, version or extra key is refused', () => {
  const reason = (value) => ours.validateTarget(value).reason;
  assert.equal(reason({ ...GRID, v: 2 }), 'version');
  assert.equal(reason({ ...GRID, tab: '' }), 'tab');
  assert.equal(reason({ ...GRID, anchor: ['r4'] }), 'cell');
  assert.equal(reason({ ...GRID, edit: false }), 'edit');
  assert.equal(reason({ ...GRID, text: 'typed' }), 'key');
});

test('the copy agrees with the ClayJS reference', async (t) => {
  if (!fs.existsSync(CLAYJS_TARGET)) {
    t.skip(`no ClayJS checkout at ${CLAYJS_TARGET}`);
    return;
  }
  const theirs = await import(pathToFileURL(CLAYJS_TARGET).href);
  const values = [
    null, '1.2', '', 'a', 5, {}, { kind: 'nope' }, { kind: 'record', id: 'a', field: 'title' },
    GRID, { ...GRID, edit: true }, { ...GRID, v: 2 }, { ...GRID, tab: 7 }, { ...GRID, anchor: ['r1'] },
    { ...GRID, head: ['r1', 'x'.repeat(300)] }, { ...GRID, edit: false }, { ...GRID, text: 'typed' },
  ];
  for (const value of values) {
    assert.deepEqual({ value, result: ours.validateTarget(value) }, { value, result: theirs.validateTarget(value) });
  }
});
