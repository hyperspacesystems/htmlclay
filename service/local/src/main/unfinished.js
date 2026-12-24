// A program that writes a page in pieces loses the rest when the file is replaced under it. A page without its end is
// written only after it has been quiet this long.
const QUIET_MS = 10000;
const FINISHED = /<\/html\s*>\s*$/i;

/** How many milliseconds a page that another program wrote still has to be left alone. */
function unfinishedMs(html, mtimeNs) {
  const quietMs = Date.now() - Number(BigInt(mtimeNs) / 1000000n);
  return !FINISHED.test(html) && quietMs >= 0 && quietMs < QUIET_MS ? QUIET_MS - quietMs : 0;
}

module.exports = { unfinishedMs };
