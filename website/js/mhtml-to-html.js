// The converter on /mhtml-file/: turns a .mht or .mhtml file into one .html file in the visitor's own
// browser. An MHTML file is built like an email, with the page and each picture and style sheet as
// parts. Every part the page uses is written into the page, so the result needs no other file.

const latin1 = bytes => {
  let text = '';
  for (let at = 0; at < bytes.length; at += 0x8000) text += String.fromCharCode(...bytes.subarray(at, at + 0x8000));
  return text;
};
const toBytes = text => Uint8Array.from(text, char => char.charCodeAt(0) & 255);

function parseHeaders(text) {
  const headers = {};
  for (const line of text.replace(/\r?\n[ \t]+/g, ' ').split(/\r?\n/)) {
    const colon = line.indexOf(':');
    if (colon > 0) headers[line.slice(0, colon).trim().toLowerCase()] = line.slice(colon + 1).trim();
  }
  return headers;
}

const param = (header, name) => {
  const found = header.match(new RegExp(`;\\s*${name}\\s*=\\s*(?:"([^"]*)"|([^;\\s]+))`, 'i'));
  return found ? found[1] ?? found[2] : '';
};

const DECODE = {
  base64: body => atob(body.replace(/[^A-Za-z0-9+/]/g, '')),
  'quoted-printable': body => body
    .replace(/[ \t]+(?=\r?\n|$)/g, '')
    .replace(/=\r?\n/g, '')
    .replace(/=([0-9A-F]{2})/gi, (_, hex) => String.fromCharCode(parseInt(hex, 16))),
};

// Every part that is not itself a bundle of parts, in the order the file holds them.
export function readParts(raw) {
  const text = raw.replace(/^(?:\xEF\xBB\xBF)?\s*/, '');
  const gap = text.match(/\r?\n\r?\n/);
  if (!gap) return [];
  const headers = parseHeaders(text.slice(0, gap.index));
  const body = text.slice(gap.index + gap[0].length);
  const contentType = headers['content-type'] || 'text/plain';
  const boundary = /^multipart\//i.test(contentType) && param(contentType, 'boundary');
  if (boundary) {
    const pieces = `\n${body}`.split(`\n--${boundary}`).slice(1);
    const parts = [];
    for (const piece of pieces) {
      if (piece.startsWith('--')) break;
      parts.push(...readParts(piece.replace(/^[^\n]*\n/, '').replace(/\r$/, '')));
    }
    const start = param(contentType, 'start');
    const root = start && parts.find(part => part.id === start.replace(/^<|>$/g, ''));
    return root ? [root, ...parts.filter(part => part !== root)] : parts;
  }
  const decode = DECODE[(headers['content-transfer-encoding'] || '').toLowerCase()];
  return [{
    type: contentType.split(';')[0].trim().toLowerCase(),
    charset: param(contentType, 'charset'),
    id: (headers['content-id'] || '').replace(/^<|>$/g, ''),
    location: headers['content-location'] || '',
    bytes: toBytes(decode ? decode(body) : body),
  }];
}

const META_CHARSET = /<meta[^>]*\bcharset\s*=\s*["']?\s*([\w-]+)/i;

function partText(part) {
  const named = part.charset || latin1(part.bytes.subarray(0, 2048)).match(META_CHARSET)?.[1];
  try { return new TextDecoder(named || 'utf-8').decode(part.bytes); } catch { return new TextDecoder().decode(part.bytes); }
}

const resolve = (address, base) => {
  try { return new URL(address, base || undefined).href; } catch { return address; }
};
const withoutHash = address => address.split('#')[0];

const CSS_URL = /(@import\s+)?(?:url\(\s*(?:"([^"]*)"|'([^']*)'|([^"')\s]+))\s*\)|(?<=@import\s+)(?:"([^"]*)"|'([^']*)'))/gi;
const ONE_ADDRESS = 'img[src], source[src], video[src], audio[src], track[src], embed[src], input[src]';

export function convertMhtml(bytes, Parser) {
  const parts = readParts(latin1(bytes));
  const root = parts.find(part => part.type === 'text/html' || part.type === 'application/xhtml+xml');
  if (!root) return null;

  const byAddress = new Map();
  for (const part of parts) {
    if (part.id) byAddress.set(`cid:${part.id}`, part);
    if (part.location) byAddress.set(withoutHash(resolve(part.location, root.location)), part);
  }
  const used = new Set();
  const missing = new Set();
  const open = [];
  const find = (address, base) => {
    const full = resolve(address.trim(), base);
    return { full, part: byAddress.get(withoutHash(full)) };
  };

  const dataUrl = part => {
    used.add(part);
    if (part.type === 'text/css') return `data:text/css;base64,${btoa(latin1(new TextEncoder().encode(css(partText(part), part.location))))}`;
    return part.url ||= `data:${part.type};base64,${btoa(latin1(part.bytes))}`;
  };
  // An address with no part of its own keeps pointing at the web, spelled out in full.
  const inline = (address, base) => {
    if (!address.trim() || /^(data:|#|about:|blob:)/i.test(address.trim())) return address;
    const { full, part } = find(address, base);
    if (part && !open.includes(part)) return dataUrl(part);
    if (!part) missing.add(full);
    return full;
  };
  function css(text, base) {
    return text.replace(CSS_URL, (whole, isImport, ...rest) => {
      const address = rest.slice(0, 5).find(value => value !== undefined);
      return address === undefined ? whole : `${isImport || ''}url("${inline(address, base).replaceAll('"', '%22')}")`;
    });
  }
  const sheet = (part, action) => {
    if (open.includes(part)) return '';
    open.push(part);
    try { return action(); } finally { open.pop(); }
  };

  function page(part) {
    used.add(part);
    return sheet(part, () => {
      const doc = new Parser().parseFromString(partText(part), 'text/html');
      const base = resolve(doc.querySelector('base[href]')?.getAttribute('href') || '', part.location) || part.location;
      for (const old of doc.querySelectorAll('base, meta[charset], meta[http-equiv="content-type" i], meta[http-equiv="content-security-policy" i], meta[http-equiv="refresh" i]')) old.remove();
      const charset = doc.createElement('meta');
      charset.setAttribute('charset', 'utf-8');
      doc.head.prepend(charset);
      rewrite(doc, base, doc);
      return `<!doctype html>\n${doc.documentElement.outerHTML}\n`;
    });
  }

  function rewrite(scope, base, doc) {
    for (const script of scope.querySelectorAll('script, link[rel~="preload" i], link[rel~="modulepreload" i], link[rel~="prefetch" i]')) script.remove();
    for (const link of scope.querySelectorAll('link[rel~="stylesheet" i][href]')) {
      const { full, part } = find(link.getAttribute('href'), base);
      if (!part) {
        missing.add(full);
        link.setAttribute('href', full);
        continue;
      }
      used.add(part);
      const style = doc.createElement('style');
      if (link.media) style.setAttribute('media', link.media);
      style.textContent = sheet(part, () => css(partText(part), part.location || base)).replace(/<\/(?=style)/gi, '<\\/');
      link.replaceWith(style);
      style.dataset.done = '';
    }
    for (const style of scope.querySelectorAll('style')) {
      if (style.dataset.done === undefined) style.textContent = css(style.textContent, base);
      delete style.dataset.done;
    }
    for (const element of scope.querySelectorAll('[style]')) element.setAttribute('style', css(element.getAttribute('style'), base));
    const swap = (selector, name) => {
      for (const element of scope.querySelectorAll(selector)) element.setAttribute(name, inline(element.getAttribute(name), base));
    };
    swap(ONE_ADDRESS, 'src');
    swap('video[poster]', 'poster');
    swap('[background]', 'background');
    swap('object[data]', 'data');
    swap('link[rel~="icon" i][href], image[href]', 'href');
    swap('image[*|href]:not([href])', 'xlink:href');
    for (const element of scope.querySelectorAll('[srcset]')) {
      const choices = element.getAttribute('srcset').match(/[^\s,]\S*[^\s,](?:\s+[\d.]+[wx])?/g) || [];
      // Only the pictures the file holds are worth offering: one saved size beats ten missing ones.
      const held = choices.map(choice => choice.split(/\s+/)).filter(([address]) => find(address, base).part);
      if (held.length) element.setAttribute('srcset', held.map(([address, size]) => [inline(address, base), size].filter(Boolean).join(' ')).join(', '));
      else element.removeAttribute('srcset');
    }
    for (const frame of scope.querySelectorAll('iframe[src], frame[src]')) {
      const { full, part } = find(frame.getAttribute('src'), base);
      if (!part || !part.type.includes('html')) {
        frame.setAttribute('src', full);
        continue;
      }
      const inner = page(part);
      if (frame.localName === 'iframe') {
        frame.removeAttribute('src');
        frame.setAttribute('srcdoc', inner);
      } else frame.setAttribute('src', `data:text/html;charset=utf-8,${encodeURIComponent(inner)}`);
    }
    const own = withoutHash(resolve(root.location, undefined));
    for (const link of scope.querySelectorAll('a[href], area[href], form[action]')) {
      const name = link.hasAttribute('href') ? 'href' : 'action';
      const value = link.getAttribute(name).trim();
      const full = resolve(value, base);
      if (/^javascript:/i.test(value.replace(/[\s\x00-\x1f]/g, ''))) link.removeAttribute(name);
      else if (!value.startsWith('#')) link.setAttribute(name, full.startsWith(`${own}#`) ? full.slice(own.length) : full);
    }
    for (const element of scope.querySelectorAll('*')) {
      for (const { name } of [...element.attributes]) if (/^on/i.test(name)) element.removeAttribute(name);
    }
    for (const template of scope.querySelectorAll('template')) {
      const mode = template.getAttribute('shadowmode');
      if (mode) template.setAttribute('shadowrootmode', mode);
      rewrite(template.content, base, doc);
    }
  }

  const html = page(root);
  const count = pattern => [...used].filter(part => pattern.test(part.type)).length;
  return { html, pictures: count(/^image\//), styles: count(/^text\/css$/), missing: missing.size };
}

const many = (count, one, more = `${one}s`) => `${count} ${count === 1 ? one : more}`;

export function installConverter(doc, win) {
  const root = doc.querySelector('[data-converter]');
  if (!root) return;
  const part = name => root.querySelector(`[data-part="${name}"]`);
  const [open, picker, download, notice, stage] = ['open', 'file', 'download', 'notice', 'stage'].map(part);
  let result = null;

  const show = async file => {
    if (!file) return;
    result = null;
    download.disabled = true;
    stage.hidden = true;
    stage.replaceChildren();
    if (!/\.(mht|mhtml|eml)$/i.test(file.name)) {
      notice.textContent = 'Open a file ending in .mht or .mhtml.';
      return;
    }
    notice.textContent = 'Converting…';
    let page = null;
    try { page = convertMhtml(new Uint8Array(await file.arrayBuffer()), win.DOMParser); } catch (error) { win.console.error(error); }
    if (!page) {
      notice.textContent = `There is no web page inside ${file.name}. It may be damaged, or a different kind of file with this name.`;
      return;
    }
    result = { name: `${file.name.replace(/\.[^.]*$/, '')}.html`, html: page.html };
    download.disabled = false;
    const left = page.missing ? ` ${many(page.missing, 'item was', 'items were')} never saved in it and still load from the web.` : '';
    notice.textContent = `${file.name} is converted, with ${many(page.pictures, 'picture')} and ${many(page.styles, 'style sheet')} inside.${left}`;
    // No scripts and no access to this site: the preview only shows how the page looks.
    const frame = doc.createElement('iframe');
    frame.title = 'The converted page';
    frame.setAttribute('sandbox', '');
    frame.setAttribute('srcdoc', page.html);
    stage.append(frame);
    stage.hidden = false;
  };

  open.addEventListener('click', () => picker.click());
  picker.addEventListener('change', async () => {
    await show(picker.files[0]);
    picker.value = '';
  });
  download.addEventListener('click', () => {
    const link = doc.createElement('a');
    link.href = win.URL.createObjectURL(new win.Blob([result.html], { type: 'text/html' }));
    link.download = result.name;
    link.click();
    win.setTimeout(() => win.URL.revokeObjectURL(link.href), 60_000);
  });
  const hasFile = event => [...(event.dataTransfer?.types || [])].includes('Files');
  win.addEventListener('dragover', event => {
    if (!hasFile(event)) return;
    event.preventDefault();
    root.classList.add('is-dragging');
  });
  win.addEventListener('dragleave', event => { if (!event.relatedTarget) root.classList.remove('is-dragging'); });
  win.addEventListener('drop', event => {
    if (!hasFile(event)) return;
    event.preventDefault();
    root.classList.remove('is-dragging');
    show(event.dataTransfer.files[0]);
  });
}

if (typeof document !== 'undefined') installConverter(document, window);
