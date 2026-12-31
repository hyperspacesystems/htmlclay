import assert from 'node:assert/strict';
import test from 'node:test';
import { readParts } from '../../website/js/mhtml-to-html.js';

const text = part => new TextDecoder(part.charset || 'utf-8').decode(part.bytes);

test('reads the page and its files out of an MHTML file', () => {
  const parts = readParts([
    'From: <Saved by Blink>',
    'Content-Type: multipart/related;',
    '\ttype="text/html";',
    '\tboundary="--Outer--"',
    '',
    '',
    '----Outer--',
    'Content-Type: text/html; charset=utf-8',
    'Content-Transfer-Encoding: quoted-printable',
    'Content-Location: https://a.test/page',
    '',
    '<p title=3D"x">Caf=C3=A9 and a very long =',
    'line</p>',
    '----Outer--',
    'Content-Type: image/png',
    'Content-Transfer-Encoding: base64',
    'Content-ID: <pic@a>',
    '',
    'iVBO',
    'Rw==',
    '----Outer----',
    'after the end',
  ].join('\r\n'));
  assert.equal(parts.length, 2);
  assert.equal(text(parts[0]), '<p title="x">Café and a very long line</p>');
  assert.equal(parts[0].location, 'https://a.test/page');
  assert.deepEqual([parts[1].type, parts[1].id, [...parts[1].bytes]], ['image/png', 'pic@a', [0x89, 0x50, 0x4e, 0x47]]);
});

test('finds the page inside a bundle within a bundle, and puts the named start first', () => {
  const parts = readParts([
    'Content-Type: multipart/mixed; boundary=out', '',
    '--out', 'Content-Type: multipart/related; boundary="in"; start="<main>"', '',
    '--in', 'Content-Type: text/css', 'Content-Location: a.css', '', 'p { color: red }',
    '--in', 'Content-Type: text/html; charset="iso-8859-1"', 'Content-ID: <main>', '', 'Caf\xe9',
    '--in--', '--out--', '',
  ].join('\n'));
  assert.deepEqual(parts.map(part => part.type), ['text/html', 'text/css']);
  assert.equal(text(parts[0]), 'Café');
});

test('gives nothing back for a file with no parts', () => {
  assert.deepEqual(readParts('hello'), []);
});
