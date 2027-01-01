'use strict';

// The one place in the service that knows which endings the file of a page can have. The app
// has the same list in internal/pagename. An ending needs a letter before its dot: ".hyperclay"
// alone is the hidden folder where a synced or served folder keeps its versions.

// In the order a name without an ending is looked up.
const ENDINGS = ['.html', '.htmlclay', '.hyperclay'];

// The same endings after the dot, for a longer pattern that asks for the letter itself.
const PATTERN = '(?:html|htmlclay|hyperclay)';

const PAGE = new RegExp(`(?<=[^/\\\\])\\.${PATTERN}$`, 'i');

// The ending as it is written in name, or '' when name is no page.
const endingOf = (name) => PAGE.exec(name)?.[0] ?? '';
const isPageName = (name) => PAGE.test(name);
const withoutEnding = (name) => name.replace(PAGE, '');

// A page, or a .htm file, which the app opens too.
const isHtml = (name) => isPageName(name) || /[^/\\]\.htm$/i.test(name);

// What a new file is for sync. hyperclay.com writes the ending of a page in small letters, so a
// file with capitals there is an attachment.
const kindOf = (name) => (name.endsWith(endingOf(name).toLowerCase()) && isPageName(name) ? 'site' : 'upload');

// The names of the pages that differ from name by their ending only.
const otherNames = (name) => ENDINGS
  .filter((ending) => isPageName(name) && ending !== endingOf(name).toLowerCase())
  .map((ending) => withoutEnding(name) + ending);

module.exports = { ENDINGS, PATTERN, endingOf, isPageName, withoutEnding, isHtml, kindOf, otherNames };
