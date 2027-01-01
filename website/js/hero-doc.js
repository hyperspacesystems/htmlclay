(() => {
  const stage = document.getElementById('hero-stage');
  if (!stage) return;

  const cfg = {
    title: stage.dataset.heroTitle || 'Reading List',
    list: stage.dataset.heroList || 'books',
    item: stage.dataset.heroItem || 'book',
    newTitle: stage.dataset.heroNewTitle || 'New book',
    newNote: stage.dataset.heroNewNote || 'Notes and highlights live right inside the HTML file.',
    emptyPreview: stage.dataset.heroEmptyPreview || 'Add your notes here.',
  };
  const Item = cfg.item.charAt(0).toUpperCase() + cfg.item.slice(1);

  // Self-heal if an un-reloaded tab autosaved legacy #hero-stage markup before reload
  if (!stage.querySelector('#hero-records') || !stage.querySelector('#hero-app-bar')) {
    stage.setAttribute('clay', 'freeze');
    stage.innerHTML = `
      <div class="hs-hero-app" id="hero-app">
        <div class="hs-app-bar" id="hero-app-bar" clay="no-undo">
          <span class="hs-app-title">Reading List</span>
          <button type="button" class="bevel-button bevel-button--small hs-doc-add" id="hero-add-btn" data-action="add"><span class="bevel-button__label">+ Add</span></button>
        </div>
      <div class="hs-hero-pane hs-hero-pane--sidebar">
        <div class="hs-sidebar-body" id="hero-doc-root">
          <ul class="hs-book-list" id="items" role="list" aria-label="Books" clay="no-undo"></ul>
          <template id="hero-item-tpl">
            <li class="hs-book-row">
              <label class="bevel-checkbox hs-doc-check">
                <input class="bevel-sr-only" type="checkbox">
                <span class="bevel-checkbox__box" aria-hidden="true"></span>
              </label>
              <button type="button" class="hs-book-select" data-action="select" aria-pressed="false">
                <span class="title hs-book-row-title">New book</span>
                <span class="hs-book-row-preview">Add your notes here.</span>
              </button>
              <div class="hs-row-menu"><button type="button" class="bevel-icon-button bevel-icon-button--flat hs-doc-remove hs-doc-more" data-action="menu" aria-label="More actions" aria-haspopup="menu" aria-expanded="false"><svg aria-hidden="true" width="14" height="14" viewBox="0 0 14 14" fill="currentColor"><circle cx="7" cy="2.5" r="1.35"></circle><circle cx="7" cy="7" r="1.35"></circle><circle cx="7" cy="11.5" r="1.35"></circle></svg></button><div class="bevel-menu hs-row-menu__list" role="menu" hidden><button type="button" role="menuitem" data-action="remove">Remove</button></div></div>
            </li>
          </template>
        </div>
      </div>
      <div class="hs-hero-pane hs-hero-pane--note" id="hero-note-pane">
        <div class="hs-rich-toolbar" id="hero-rich-toolbar" role="toolbar" aria-label="Format note text" clay="no-undo">
          <button type="button" class="hs-fmt-btn" data-fmt="bold" aria-pressed="false" title="Bold (Cmd+B)" aria-label="Bold"><strong>B</strong></button>
          <button type="button" class="hs-fmt-btn" data-fmt="italic" aria-pressed="false" title="Italic (Cmd+I)" aria-label="Italic"><em>I</em></button>
          <button type="button" class="hs-fmt-btn hs-fmt-btn--mono" data-fmt="code" aria-pressed="false" title="Inline code" aria-label="Inline code">&lt;/&gt;</button>
          <button type="button" class="hs-fmt-btn" data-fmt="mark" aria-pressed="false" title="Highlight" aria-label="Highlight"><span class="hs-fmt-mark">Mark</span></button>
        </div>
        <div class="hs-note-canvas" id="hero-note-canvas">
          <div id="hero-records">
            <article class="hs-book-detail" data-key="r-hms" data-read="" data-active="true">
              <h3 class="hs-note-title" contenteditable="plaintext-only" spellcheck="false" aria-label="Book title">Hypermedia Systems</h3>
              <div class="hs-note-editor" contenteditable="true" role="textbox" aria-multiline="true" aria-label="Book notes" spellcheck="false"><p>Build full web apps with hypermedia.</p></div>
            </article>
            <article class="hs-book-detail" data-key="r-hypercard" data-read="">
              <h3 class="hs-note-title" contenteditable="plaintext-only" spellcheck="false" aria-label="Book title">The Complete HyperCard Handbook</h3>
              <div class="hs-note-editor" contenteditable="true" role="textbox" aria-multiline="true" aria-label="Book notes" spellcheck="false"><p>Stacks, cards, and software anyone can inspect and reshape.</p></div>
            </article>
            <article class="hs-book-detail" data-key="r-dream">
              <h3 class="hs-note-title" contenteditable="plaintext-only" spellcheck="false" aria-label="Book title">The Dream Machine</h3>
              <div class="hs-note-editor" contenteditable="true" role="textbox" aria-multiline="true" aria-label="Book notes" spellcheck="false"><p>Personal computing, a medium for human thought.</p></div>
            </article>
          </div>
          <template id="hero-record-tpl">
            <article class="hs-book-detail">
              <h3 class="hs-note-title" contenteditable="plaintext-only" spellcheck="false" aria-label="Book title">New book</h3>
              <div class="hs-note-editor" contenteditable="true" role="textbox" aria-multiline="true" aria-label="Book notes" spellcheck="false"><p>Notes and highlights live right inside the HTML file.</p></div>
            </article>
          </template>
        </div>
      </div>
      </div>
      <div class="hs-hero-pane hs-hero-pane--source">
        <div class="hs-pane-bar">
          <span class="hs-pane-file">Live HTML source</span>
        </div>
        <pre class="hs-source-pre" id="hero-source-scroller" tabindex="0" role="region" aria-label="Live HTML source" clay="no-undo"><code id="hero-source-code"></code></pre>
      </div>
    `;
  }

  const docRoot = document.getElementById('hero-doc-root');
  const listEl = docRoot ? docRoot.querySelector('#items') : null;
  const toolbarEl = document.getElementById('hero-rich-toolbar');
  const recordsEl = document.getElementById('hero-records');
  const recordTpl = document.getElementById('hero-record-tpl');
  const rowTpl = document.getElementById('hero-item-tpl');
  const scrollerEl = document.getElementById('hero-source-scroller');
  const codeEl = document.getElementById('hero-source-code');

  if (!docRoot || !listEl || !recordsEl || !codeEl) return;

  const ALLOWED_INLINE = new Set(['B', 'I', 'CODE', 'MARK']);
  const FMT_TO_TAG = {
    bold: 'b',
    italic: 'i',
    code: 'code',
    mark: 'mark',
  };

  const escapeHtml = (str) =>
    String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;');

  const escapeAttr = (str) => escapeHtml(str).replace(/"/g, '&quot;');

  const cleanSingleLine = (str) =>
    String(str || '')
      .replace(/\u00a0/g, ' ')
      .replace(/[\r\n]+/g, ' ');

  function sanitizeInlineNodes(srcNode, doc) {
    const frag = doc.createDocumentFragment();
    for (const child of srcNode.childNodes) {
      if (child.nodeType === Node.TEXT_NODE) {
        const txt = (child.nodeValue || '').replace(/\u00a0/g, ' ');
        if (txt) frag.append(doc.createTextNode(txt));
      } else if (child.nodeType === Node.ELEMENT_NODE) {
        let tag = child.tagName.toUpperCase();
        if (tag === 'STRONG') tag = 'B';
        if (tag === 'EM') tag = 'I';
        if (tag === 'BR') {
          frag.append(doc.createTextNode(' '));
          continue;
        }
        const inner = sanitizeInlineNodes(child, doc);
        if (!inner.textContent) continue;
        if (ALLOWED_INLINE.has(tag)) {
          const el = doc.createElement(tag.toLowerCase());
          el.append(inner);
          frag.append(el);
        } else {
          frag.append(inner);
        }
      }
    }
    return frag;
  }

  function sanitizeNoteHtml(rawHtml) {
    const tpl = document.createElement('template');
    tpl.innerHTML = String(rawHtml || '');
    const out = document.createElement('div');
    const blocks = [];
    let inlineBucket = document.createElement('div');

    const flushInlineBucket = () => {
      const cleaned = sanitizeInlineNodes(inlineBucket, document);
      if (cleaned.textContent.trim()) {
        const p = document.createElement('p');
        p.append(cleaned);
        blocks.push(p);
      }
      inlineBucket = document.createElement('div');
    };

    for (const node of [...tpl.content.childNodes]) {
      if (node.nodeType === Node.ELEMENT_NODE && ['P', 'DIV', 'BLOCKQUOTE', 'LI'].includes(node.tagName)) {
        flushInlineBucket();
        const cleaned = sanitizeInlineNodes(node, document);
        if (cleaned.textContent.trim()) {
          const p = document.createElement('p');
          p.append(cleaned);
          blocks.push(p);
        }
      } else {
        inlineBucket.append(node.cloneNode(true));
      }
    }
    flushInlineBucket();

    if (!blocks.length) {
      blocks.push(document.createElement('p'));
    }

    for (const p of blocks) {
      p.normalize();
      out.append(p);
    }
    return out.innerHTML;
  }

  function plainPreviewFromHtml(html) {
    const tpl = document.createElement('template');
    tpl.innerHTML = html;
    const text = cleanSingleLine(tpl.content.textContent || '').replace(/\s+/g, ' ').trim();
    return text || cfg.emptyPreview;
  }

  // =========================================================
  // RECORD HELPERS (canonical DOM in #hero-records)
  // =========================================================
  let addedSeq = 0;
  function newRecordKey() {
    addedSeq += 1;
    const suffix = (Date.now().toString(36).slice(-3) + addedSeq.toString(36)).slice(0, 4);
    return `r-${suffix}`;
  }

  function getRecords() {
    return [...recordsEl.children].filter((el) => el.matches('article.hs-book-detail'));
  }

  function getActiveRecord() {
    return (
      recordsEl.querySelector(':scope > article.hs-book-detail[data-active="true"]') ||
      getRecords()[0] ||
      null
    );
  }

  function setActiveRecord(target) {
    const records = getRecords();
    const chosen = target && records.includes(target) ? target : records[0] || null;
    for (const rec of records) {
      if (rec === chosen) {
        if (rec.getAttribute('data-active') !== 'true') rec.setAttribute('data-active', 'true');
      } else if (rec.hasAttribute('data-active')) {
        rec.removeAttribute('data-active');
      }
    }
    return chosen;
  }

  function readRecordData(rec) {
    const key = rec.getAttribute('data-key') || '';
    const read = rec.hasAttribute('data-read');
    const titleEl = rec.querySelector('.hs-note-title');
    const noteEl = rec.querySelector('.hs-note-editor');
    const title = cleanSingleLine(titleEl ? titleEl.textContent : '');
    const noteHtml = sanitizeNoteHtml(noteEl ? noteEl.innerHTML : '');
    return { key, read, title, noteHtml, titleEl, noteEl };
  }

  function makeRecordNode({
    key = newRecordKey(),
    title = cfg.newTitle,
    noteHtml = '<p>' + escapeHtml(cfg.newNote) + '</p>',
    read = false,
  } = {}) {
    const rec = recordTpl
      ? recordTpl.content.firstElementChild.cloneNode(true)
      : document.createElement('article');
    rec.className = 'hs-book-detail';
    rec.setAttribute('data-key', key);
    if (read) rec.setAttribute('data-read', '');
    else rec.removeAttribute('data-read');
    rec.removeAttribute('data-active');

    let titleEl = rec.querySelector('.hs-note-title');
    if (!titleEl) {
      titleEl = document.createElement('h3');
      titleEl.className = 'hs-note-title';
      titleEl.setAttribute('contenteditable', 'plaintext-only');
      titleEl.setAttribute('spellcheck', 'false');
      titleEl.setAttribute('aria-label', Item + ' title');
      rec.append(titleEl);
    }
    titleEl.textContent = title;

    let noteEl = rec.querySelector('.hs-note-editor');
    if (!noteEl) {
      noteEl = document.createElement('div');
      noteEl.className = 'hs-note-editor';
      noteEl.setAttribute('contenteditable', 'true');
      noteEl.setAttribute('role', 'textbox');
      noteEl.setAttribute('aria-multiline', 'true');
      noteEl.setAttribute('aria-label', Item + ' notes');
      noteEl.setAttribute('spellcheck', 'false');
      rec.append(noteEl);
    }
    noteEl.innerHTML = sanitizeNoteHtml(noteHtml);
    return rec;
  }

  function makeSidebarRow(data, isActive) {
    const li = rowTpl
      ? rowTpl.content.firstElementChild.cloneNode(true)
      : document.createElement('li');
    li.setAttribute('data-key', data.key);
    li.classList.toggle('is-active', isActive);
    const cb = li.querySelector('input[type="checkbox"]');
    const titleSpan = li.querySelector('.title');
    const previewSpan = li.querySelector('.hs-book-row-preview');
    const selectBtn = li.querySelector('.hs-book-select');
    const removeBtn = li.querySelector('[data-action="remove"]');
    const titleId = `hero-title-${data.key}`;

    if (titleSpan) {
      titleSpan.id = titleId;
      titleSpan.textContent = data.title;
    }
    if (cb) {
      cb.checked = data.read;
      if (data.read) cb.setAttribute('checked', '');
      else cb.removeAttribute('checked');
      cb.setAttribute('aria-labelledby', titleId);
    }
    if (previewSpan) {
      previewSpan.textContent = plainPreviewFromHtml(data.noteHtml);
    }
    if (selectBtn) {
      selectBtn.setAttribute('aria-pressed', isActive ? 'true' : 'false');
    }
    if (removeBtn) {
      removeBtn.setAttribute('aria-describedby', titleId);
    }
    return li;
  }

  // Reconcile sidebar rows (#items, clay="no-undo") + status footer from canonical #hero-records
  function syncSidebarFromRecords() {
    const records = getRecords();
    const active = setActiveRecord(getActiveRecord());

    const existingByKey = new Map();
    for (const li of [...listEl.children]) {
      const k = li.getAttribute('data-key');
      if (k) existingByKey.set(k, li);
    }

    const orderedRows = [];
    let doneCount = 0;

    for (const rec of records) {
      const data = readRecordData(rec);
      if (data.read) doneCount += 1;
      const isActive = rec === active;
      let li = existingByKey.get(data.key);
      if (!li) {
        li = makeSidebarRow(data, isActive);
      } else {
        existingByKey.delete(data.key);
        li.classList.toggle('is-active', isActive);
        const cb = li.querySelector('input[type="checkbox"]');
        if (cb) {
          if (cb.checked !== data.read) cb.checked = data.read;
          if (data.read && !cb.hasAttribute('checked')) cb.setAttribute('checked', '');
          else if (!data.read && cb.hasAttribute('checked')) cb.removeAttribute('checked');
        }
        const titleSpan = li.querySelector('.title');
        if (titleSpan && titleSpan.textContent !== data.title) {
          titleSpan.textContent = data.title;
        }
        const previewSpan = li.querySelector('.hs-book-row-preview');
        const previewText = plainPreviewFromHtml(data.noteHtml);
        if (previewSpan && previewSpan.textContent !== previewText) {
          previewSpan.textContent = previewText;
        }
        const selectBtn = li.querySelector('.hs-book-select');
        if (selectBtn) {
          selectBtn.setAttribute('aria-pressed', isActive ? 'true' : 'false');
        }
      }
      orderedRows.push(li);
    }

    for (const stale of existingByKey.values()) {
      stale.remove();
    }

    let needsReorder = orderedRows.length !== listEl.children.length;
    if (!needsReorder) {
      for (let i = 0; i < orderedRows.length; i += 1) {
        if (listEl.children[i] !== orderedRows[i]) {
          needsReorder = true;
          break;
        }
      }
    }
    if (needsReorder) {
      listEl.replaceChildren(...orderedRows);
    }

  }

  // =========================================================
  // SYNTAX-HIGHLIGHTED FULL APP HTML SOURCE (Column 3)
  // Shows the entire reading-list.html UI: sidebar, checkboxes,
  // + Add book, bottom status bar, toolbar + note editor, scripts.
  // =========================================================
  const seg = (cls, raw) => {
    const safe = escapeHtml(raw);
    return cls ? `<span class="${cls}">${safe}</span>` : safe;
  };
  const tok = (...parts) => `<span class="hs-tok">${parts.join('')}</span>`;
  const P = (s) => seg('hs-syn-punct', s);
  const T = (s) => seg('hs-syn-tag', s);
  const A = (s) => seg('hs-syn-attr', s);
  const C = (s) => seg('hs-syn-clay', s);
  const S = (v) => `${P('"')}<span class="hs-syn-str">${escapeAttr(v)}</span>${P('"')}`;
  const X = (rawText) => seg('hs-syn-text', rawText);

  function textTokens(rawText) {
    const str = String(rawText || '');
    if (!str) return [];
    const chunks = str.split(/( +)/).filter((s) => s.length > 0);
    return chunks.map((c) => (/^ +$/.test(c) ? escapeHtml(c) : tok(X(c))));
  }

  function textAndClose(rawText, closeHtml, closePlainLen = 7) {
    const str = String(rawText || '');
    if (!str) return [tok(closeHtml)];
    if (str.length + closePlainLen <= 34) {
      return [tok(X(str), closeHtml)];
    }
    const chunks = str.split(/( +)/).filter((s) => s.length > 0);
    let lastWordIdx = -1;
    for (let i = chunks.length - 1; i >= 0; i -= 1) {
      if (!/^ +$/.test(chunks[i])) {
        lastWordIdx = i;
        break;
      }
    }
    if (lastWordIdx === -1) {
      return [escapeHtml(str), tok(closeHtml)];
    }
    const out = [];
    for (let i = 0; i < chunks.length; i += 1) {
      const c = chunks[i];
      if (/^ +$/.test(c)) {
        out.push(escapeHtml(c));
      } else if (i === lastWordIdx && i === chunks.length - 1) {
        out.push(tok(X(c), closeHtml));
      } else {
        out.push(tok(X(c)));
      }
    }
    if (lastWordIdx !== chunks.length - 1) {
      out.push(tok(closeHtml));
    }
    return out;
  }

  function richDomToSyntaxParts(rootNode) {
    const parts = [];
    for (const child of rootNode.childNodes) {
      if (child.nodeType === Node.TEXT_NODE) {
        parts.push(...textTokens(child.nodeValue || ''));
      } else if (child.nodeType === Node.ELEMENT_NODE) {
        const tag = child.tagName.toLowerCase();
        parts.push(tok(P('<'), T(tag), P('>')), '<wbr>');
        parts.push(...richDomToSyntaxParts(child));
        parts.push(tok(P('</'), T(tag), P('>')));
      }
    }
    return parts;
  }

  function makeLine(key, indent, hang, parts) {
    const pad = indent > 0 ? escapeHtml(' '.repeat(indent)) : '';
    const joined = parts.join('');
    const html =
      pad && joined.startsWith('<span class="hs-tok">')
        ? `<span class="hs-tok">${pad}${joined.slice('<span class="hs-tok">'.length)}`
        : pad + joined;
    const plain = html
      .replace(/<[^>]+>/g, '')
      .replace(/&quot;/g, '"')
      .replace(/&gt;/g, '>')
      .replace(/&lt;/g, '<')
      .replace(/&amp;/g, '&');
    return { key, hang, html, plain };
  }

  function buildLinesFromDom() {
    const lines = [];
    const records = getRecords();
    const active = getActiveRecord();
    const activeIdx = Math.max(0, records.indexOf(active));

    lines.push(makeLine('main-open', 0, 2, [
      tok(P('<'), T('main')),
      ' ',
      tok(C('sap')),
      ' ',
      tok(C('state'), P('='), S(`open:transient=${activeIdx}`), P('>')),
    ]));

    lines.push(makeLine('header-open', 2, 4, [
      tok(P('<'), T('header'), P('>')),
    ]));

    lines.push(makeLine('app-title', 4, 6, [
      tok(P('<'), T('h1'), P('>')),
      '<wbr>',
      ...textAndClose(cfg.title, P('</') + T('h1') + P('>'), 9),
    ]));

    lines.push(makeLine('add-btn', 4, 6, [
      tok(P('<'), T('button')),
      ' ',
      tok(C('trigger-add'), P('='), S(cfg.list), P('>')),
      tok(X('+ Add'), P('</'), T('button'), P('>')),
    ]));

    lines.push(makeLine('header-close', 2, 2, [
      tok(P('</'), T('header'), P('>')),
    ]));

    lines.push(makeLine('aside-open', 2, 4, [
      tok(P('<'), T('aside'), P('>')),
    ]));

    lines.push(makeLine('ul-open', 4, 6, [
      tok(P('<'), T('ul')),
      ' ',
      tok(C('items'), P('='), S(cfg.list), P('>')),
    ]));

    records.forEach((rec, idx) => {
      const data = readRecordData(rec);
      const key = data.key || String(idx);

      lines.push(makeLine(`li-open:${key}`, 6, 8, [
        tok(P('<'), T('li')),
        ' ',
        tok(C('item'), P('>')),
      ]));

      const cbParts = [
        tok(P('<'), T('input')),
        ' ',
        tok(A('type'), P('='), S('checkbox')),
        ' ',
        tok(C('bind'), P('='), S('read')),
        ' ',
        tok(C('persist')),
      ];
      if (data.read) {
        cbParts.push(' ', tok(C('checked'), P('>')));
      } else {
        cbParts[cbParts.length - 1] = tok(C('persist'), P('>'));
      }
      lines.push(makeLine(`li-cb:${key}`, 8, 10, cbParts));

      lines.push(makeLine(`li-sel:${key}`, 8, 10, [
        tok(P('<'), T('button')),
        ' ',
        tok(C('set:open'), P('='), S(String(idx)), P('>')),
        '<wbr>',
        ...textAndClose(data.title, P('</') + T('button') + P('>'), 9),
      ]));

      const noteTpl = document.createElement('template');
      noteTpl.innerHTML = data.noteHtml;
      lines.push(makeLine(`li-note:${key}`, 8, 10, [
        tok(P('<'), T('div')),
        ' ',
        tok(C('bind'), P('='), S('note')),
        ' ',
        tok(A('hidden'), P('>')),
        '<wbr>',
        ...richDomToSyntaxParts(noteTpl.content),
        tok(P('</'), T('div'), P('>')),
      ]));

      lines.push(makeLine(`li-rm:${key}`, 8, 10, [
        tok(P('<'), T('button')),
        ' ',
        tok(C('trigger-remove'), P('>')),
        tok(X('Remove'), P('</'), T('button'), P('>')),
      ]));

      lines.push(makeLine(`li-close:${key}`, 6, 6, [
        tok(P('</'), T('li'), P('>')),
      ]));
    });

    lines.push(makeLine('ul-close', 4, 4, [
      tok(P('</'), T('ul'), P('>')),
    ]));

    lines.push(makeLine('aside-close', 2, 2, [
      tok(P('</'), T('aside'), P('>')),
    ]));

    lines.push(makeLine('editor-open', 2, 4, [
      tok(P('<'), T('section')),
      ' ',
      tok(C('detail'), P('='), S(cfg.list + ' by state.open')),
      ' ',
      tok(C('clay'), P('='), S('freeze'), P('>')),
    ]));

    lines.push(makeLine('editor-toolbar', 4, 6, [
      tok(P('<'), T('div')),
      ' ',
      tok(A('role'), P('='), S('toolbar'), P('>')),
      tok(P('<'), T('button'), P('>'), X('B'), P('</'), T('button'), P('>')),
      tok(P('<'), T('button'), P('>'), X('I'), P('</'), T('button'), P('>')),
      tok(P('<'), T('button'), P('>'), X('</>'), P('</'), T('button'), P('>')),
      tok(P('<'), T('button'), P('>'), X('Mark'), P('</'), T('button'), P('>')),
      tok(P('</'), T('div'), P('>')),
    ]));

    const activeData = active ? readRecordData(active) : { title: '', noteHtml: '<p></p>' };
    lines.push(makeLine('editor-h2', 4, 6, [
      tok(P('<'), T('h2')),
      ' ',
      tok(C('bind'), P('='), S('title')),
      ' ',
      tok(C('editable'), P('='), S('plain'), P('>')),
      '<wbr>',
      ...textAndClose(activeData.title, P('</') + T('h2') + P('>'), 5),
    ]));

    const activeNoteTpl = document.createElement('template');
    activeNoteTpl.innerHTML = activeData.noteHtml;
    lines.push(makeLine('editor-note', 4, 6, [
      tok(P('<'), T('div')),
      ' ',
      tok(C('bind'), P('='), S('note')),
      ' ',
      tok(C('editable'), P('>')),
      '<wbr>',
      ...richDomToSyntaxParts(activeNoteTpl.content),
      tok(P('</'), T('div'), P('>')),
    ]));

    lines.push(makeLine('editor-close', 2, 2, [
      tok(P('</'), T('section'), P('>')),
    ]));

    lines.push(makeLine('main-close', 0, 0, [
      tok(P('</'), T('main'), P('>')),
    ]));

    lines.push(makeLine('script-clay', 0, 2, [
      tok(P('<'), T('script')),
      ' ',
      tok(A('src'), P('='), S('https://clayjs.com/v1/clay.js?plugins=undo'), P('>')),
      tok(P('</'), T('script'), P('>')),
    ]));

    lines.push(makeLine('script-sap', 0, 2, [
      tok(P('<'), T('script')),
      ' ',
      tok(A('src'), P('='), S('https://clayjs.com/v1/sap.js'), P('>')),
      tok(P('</'), T('script'), P('>')),
    ]));

    return lines;
  }

  let prevLineByKey = new Map();
  let prevHtmlByKey = new Map();
  let prevOrderedKeys = [];
  let lineNodesByKey = new Map();
  const activeHighlights = new Map();
  let clearTimer = null;

  function scheduleHighlightCleanup() {
    if (clearTimer) clearTimeout(clearTimer);
    if (!activeHighlights.size) return;
    const now = performance.now();
    let nextDue = Infinity;
    for (const [key, until] of activeHighlights) {
      if (until <= now) {
        activeHighlights.delete(key);
        const lineNode = lineNodesByKey.get(key);
        if (lineNode) lineNode.classList.remove('is-changed');
      } else if (until < nextDue) {
        nextDue = until;
      }
    }
    if (activeHighlights.size && Number.isFinite(nextDue)) {
      clearTimer = setTimeout(scheduleHighlightCleanup, Math.max(60, nextDue - now + 16));
    }
  }

  let pendingSmoothTargetTop = null;
  let pendingSmoothUntil = 0;

  function revealLinesInPane(targetNodes, smooth) {
    if (!scrollerEl || !targetNodes.length) return;
    const paneH = scrollerEl.clientHeight;
    const canScrollY = paneH > 0 && scrollerEl.scrollHeight > paneH + 2;
    const now = performance.now();
    const inFlightSmooth = now < pendingSmoothUntil && pendingSmoothTargetTop !== null;

    let targetTop = null;
    if (canScrollY) {
      const first = targetNodes[0];
      const last = targetNodes[targetNodes.length - 1];
      const pad = 16;
      const groupTop = first.offsetTop;
      const groupBottom = last.offsetTop + last.offsetHeight;
      const viewTop = inFlightSmooth ? pendingSmoothTargetTop : scrollerEl.scrollTop;
      const viewBottom = viewTop + paneH;

      if (groupTop - pad < viewTop) {
        targetTop = Math.max(0, groupTop - pad);
      } else if (groupBottom + pad > viewBottom) {
        const groupH = groupBottom - groupTop;
        if (groupH + pad * 2 >= paneH) {
          targetTop = Math.max(0, groupTop - pad);
        } else {
          targetTop = Math.min(scrollerEl.scrollHeight - paneH, groupBottom - paneH + pad);
        }
      }
    }

    const needResetX = scrollerEl.scrollLeft > 0;
    if (targetTop !== null || needResetX) {
      const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      const useSmooth = smooth && !reduce;
      const nextTop =
        targetTop !== null
          ? targetTop
          : inFlightSmooth
            ? pendingSmoothTargetTop
            : scrollerEl.scrollTop;
      if (useSmooth) {
        pendingSmoothTargetTop = nextTop;
        pendingSmoothUntil = now + 420;
      } else {
        pendingSmoothTargetTop = null;
        pendingSmoothUntil = 0;
      }
      scrollerEl.scrollTo({
        top: nextTop,
        left: 0,
        behavior: useSmooth ? 'smooth' : 'auto',
      });
    }
  }

  function renderFromDom({
    highlight = true,
    reveal = true,
    smoothScroll = true,
    revealKeys = null,
  } = {}) {
    syncSidebarFromRecords();
    const lines = buildLinesFromDom();
    const now = performance.now();
    const changedKeys = [];

    if (highlight && prevLineByKey.size > 0) {
      lines.forEach((line) => {
        const prev = prevLineByKey.get(line.key);
        if (prev === undefined || prev !== line.plain) {
          changedKeys.push(line.key);
          activeHighlights.set(line.key, now + 1500);
        }
      });
    }

    const sameStructure =
      lines.length === prevOrderedKeys.length &&
      lines.every((line, idx) => line.key === prevOrderedKeys[idx]);

    const nextPlainMap = new Map();
    const nextHtmlMap = new Map();

    if (sameStructure && lineNodesByKey.size === lines.length) {
      lines.forEach((line, idx) => {
        nextPlainMap.set(line.key, line.plain);
        nextHtmlMap.set(line.key, line.html);
        const node = lineNodesByKey.get(line.key);
        if (!node) return;
        if (prevHtmlByKey.get(line.key) !== line.html) {
          node.innerHTML = line.html;
        }
        const isHi = activeHighlights.has(line.key) && activeHighlights.get(line.key) > now;
        node.classList.toggle('is-changed', isHi);
        node.setAttribute('data-line', String(idx + 1));
      });
    } else {
      const htmlChunks = lines.map((line, idx) => {
        nextPlainMap.set(line.key, line.plain);
        nextHtmlMap.set(line.key, line.html);
        const isHi = activeHighlights.has(line.key) && activeHighlights.get(line.key) > now;
        const cls = isHi ? 'hs-src-line is-changed' : 'hs-src-line';
        const styleAttr = line.hang ? ` style="--hang:${line.hang}"` : '';
        return `<span class="${cls}" data-line="${idx + 1}" data-key="${escapeAttr(line.key)}"${styleAttr}>${line.html}</span>`;
      });
      codeEl.innerHTML = htmlChunks.join('\n');
      prevOrderedKeys = lines.map((l) => l.key);
      lineNodesByKey = new Map();
      for (const el of codeEl.querySelectorAll('.hs-src-line')) {
        const k = el.getAttribute('data-key');
        if (k) lineNodesByKey.set(k, el);
      }
    }

    prevLineByKey = nextPlainMap;
    prevHtmlByKey = nextHtmlMap;

    const effectiveRevealKeys = revealKeys && revealKeys.length ? revealKeys : changedKeys;
    if (reveal && effectiveRevealKeys.length) {
      const targetNodes = effectiveRevealKeys
        .map((k) => lineNodesByKey.get(k))
        .filter(Boolean);
      revealLinesInPane(targetNodes, smoothScroll);
    }

    scheduleHighlightCleanup();
  }

  // =========================================================
  // NATIVE CLAYJS UNDO INTEGRATION + FALLBACK STACK
  // =========================================================
  const fallbackUndoStack = [];
  const fallbackRedoStack = [];

  function serializeRecordsSnapshot() {
    const active = getActiveRecord();
    const activeKey = active ? active.getAttribute('data-key') || '' : '';
    const items = getRecords().map((rec) => {
      const d = readRecordData(rec);
      return { key: d.key, title: d.title, noteHtml: d.noteHtml, read: d.read };
    });
    return JSON.stringify({ activeKey, items });
  }

  function restoreRecordsSnapshot(serialized) {
    let parsed = null;
    try {
      parsed = JSON.parse(serialized);
    } catch {}
    if (!parsed || !Array.isArray(parsed.items)) return;
    const nodes = parsed.items.map((it) => makeRecordNode(it));
    recordsEl.replaceChildren(...nodes);
    const chosen = nodes.find((n) => n.getAttribute('data-key') === parsed.activeKey) || nodes[0] || null;
    setActiveRecord(chosen);
  }

  function hasClayUndo() {
    return Boolean(window.clay?.undo && typeof window.clay.undo.commit === 'function');
  }

  function runCommand(label, fn) {
    if (hasClayUndo()) {
      window.clay.undo.commit(label, fn);
    } else {
      const before = serializeRecordsSnapshot();
      fn();
      const after = serializeRecordsSnapshot();
      if (before !== after) {
        fallbackUndoStack.push(before);
        if (fallbackUndoStack.length > 80) fallbackUndoStack.shift();
        fallbackRedoStack.length = 0;
      }
    }
  }

  function triggerUndo() {
    if (hasClayUndo()) {
      if (window.clay.undo.canUndo) {
        window.clay.undo.undo();
        return true;
      }
      return false;
    }
    if (!fallbackUndoStack.length) return false;
    const current = serializeRecordsSnapshot();
    const prev = fallbackUndoStack.pop();
    fallbackRedoStack.push(current);
    restoreRecordsSnapshot(prev);
    dismissDeleteToast();
    renderFromDom({ highlight: true, reveal: true, smoothScroll: true });
    updateToolbarPressed();
    return true;
  }

  function triggerRedo() {
    if (hasClayUndo()) {
      if (window.clay.undo.canRedo) {
        window.clay.undo.redo();
        return true;
      }
      return false;
    }
    if (!fallbackRedoStack.length) return false;
    const current = serializeRecordsSnapshot();
    const next = fallbackRedoStack.pop();
    fallbackUndoStack.push(current);
    restoreRecordsSnapshot(next);
    renderFromDom({ highlight: true, reveal: true, smoothScroll: true });
    updateToolbarPressed();
    return true;
  }

  let clayUndoWired = false;
  function wireClayUndo() {
    if (clayUndoWired || !window.clay?.undo) return;
    clayUndoWired = true;
    window.clay.undo.ignoreAttribute?.('data-active');
    window.clay.undo.ignoreAttribute?.('data-key');

    const onReplay = () => {
      dismissDeleteToast();
      // Ensure at least one book stays active if the active book was removed or restored
      const activeEl = document.activeElement?.closest?.('article.hs-book-detail');
      if (activeEl && recordsEl.contains(activeEl)) {
        setActiveRecord(activeEl);
      } else {
        setActiveRecord(getActiveRecord());
      }
      renderFromDom({ highlight: true, reveal: true, smoothScroll: true });
      updateToolbarPressed();
    };

    window.clay.undo.on?.('undo', onReplay);
    window.clay.undo.on?.('redo', onReplay);
  }

  if (window.clay?.ready?.then) {
    window.clay.ready.then(wireClayUndo, wireClayUndo);
  }
  document.addEventListener('clay:ready', wireClayUndo);
  wireClayUndo();

  // Keyboard fallback only when ClayJS undo plugin is absent (e.g. static preview)
  stage.addEventListener('keydown', (e) => {
    if (hasClayUndo()) return;
    if (!(e.metaKey || e.ctrlKey) || e.altKey) return;
    const k = (e.key || '').toLowerCase();
    if (k === 'z' && !e.shiftKey) {
      if (triggerUndo()) {
        e.preventDefault();
        e.stopPropagation();
      }
    } else if ((k === 'z' && e.shiftKey) || (k === 'y' && !e.shiftKey)) {
      if (triggerRedo()) {
        e.preventDefault();
        e.stopPropagation();
      }
    }
  });

  // =========================================================
  // PARENT-PAGE BOTTOM-CENTER BLUE TOAST (with Undo)
  // =========================================================
  let activeToastEl = null;
  let toastTimer = null;
  let toastRemaining = 6500;
  let toastStartedAt = 0;

  function clearToastTimer() {
    if (toastTimer) {
      clearTimeout(toastTimer);
      toastTimer = null;
    }
  }

  function dismissDeleteToast() {
    clearToastTimer();
    if (!activeToastEl) return;
    const el = activeToastEl;
    activeToastEl = null;
    el.remove();
  }

  function ensureToastHost() {
    let host = document.getElementById('hs-hero-toast-host');
    if (host) return host;
    host = document.createElement('div');
    host.id = 'hs-hero-toast-host';
    host.className = 'hs-hero-toast-host';
    host.setAttribute('clay', 'editor-ui');
    host.setAttribute('aria-live', 'polite');
    document.body.append(host);
    return host;
  }

  function showDeleteToast(bookTitle, fallbackSnapshot) {
    dismissDeleteToast();
    const host = ensureToastHost();
    const toast = document.createElement('div');
    toast.className = 'hs-hero-toast';
    toast.setAttribute('role', 'status');

    const icon = document.createElement('span');
    icon.className = 'hs-hero-toast__icon';
    icon.setAttribute('aria-hidden', 'true');
    icon.innerHTML =
      '<svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="square" stroke-linejoin="miter"><circle cx="8" cy="8" r="6.2"></circle><path d="M8 7.2v3.6M8 4.9h.01"></path></svg>';

    const label = document.createElement('span');
    label.className = 'hs-hero-toast__text';
    const displayTitle = bookTitle ? `\u201c${bookTitle}\u201d` : cfg.item;
    label.textContent = `Removed ${displayTitle}`;

    const undoBtn = document.createElement('button');
    undoBtn.type = 'button';
    undoBtn.className = 'bevel-button bevel-button--small hs-hero-toast__undo';
    const undoSpan = document.createElement('span');
    undoSpan.className = 'bevel-button__label';
    undoSpan.textContent = 'Undo';
    undoBtn.append(undoSpan);

    const closeBtn = document.createElement('button');
    closeBtn.type = 'button';
    closeBtn.className = 'hs-hero-toast__close';
    closeBtn.setAttribute('aria-label', 'Dismiss notification');
    closeBtn.innerHTML =
      '<svg width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="square"><path d="M2.5 2.5l7 7M9.5 2.5l-7 7"></path></svg>';

    undoBtn.addEventListener('click', () => {
      const undone = triggerUndo();
      if (!undone && fallbackSnapshot) {
        restoreRecordsSnapshot(fallbackSnapshot);
        renderFromDom({ highlight: true, reveal: true, smoothScroll: true });
        updateToolbarPressed();
      }
      dismissDeleteToast();
    });

    closeBtn.addEventListener('click', () => {
      dismissDeleteToast();
    });

    const armTimer = (ms) => {
      clearToastTimer();
      toastRemaining = ms;
      toastStartedAt = performance.now();
      toastTimer = setTimeout(dismissDeleteToast, ms);
    };

    const pauseTimer = () => {
      if (!toastTimer) return;
      const elapsed = performance.now() - toastStartedAt;
      toastRemaining = Math.max(1500, toastRemaining - elapsed);
      clearToastTimer();
    };

    toast.addEventListener('pointerenter', pauseTimer);
    toast.addEventListener('pointerleave', () => armTimer(toastRemaining));
    toast.addEventListener('focusin', pauseTimer);
    toast.addEventListener('focusout', () => armTimer(toastRemaining));

    toast.append(icon, label, undoBtn, closeBtn);
    host.append(toast);
    activeToastEl = toast;
    armTimer(6500);
  }

  // =========================================================
  // RICH CLAY FORMATTING TOOLBAR (<b>, <i>, <code>, <mark>)
  // =========================================================
  function getActiveNoteEl() {
    return getActiveRecord()?.querySelector('.hs-note-editor') || null;
  }

  function getActiveTitleEl() {
    return getActiveRecord()?.querySelector('.hs-note-title') || null;
  }

  function ancestorTagInNote(node, noteEl, tagUpper) {
    let cur = node && node.nodeType === Node.TEXT_NODE ? node.parentElement : node;
    while (cur && cur !== noteEl) {
      const t = cur.tagName?.toUpperCase();
      if (t === tagUpper || (tagUpper === 'B' && t === 'STRONG') || (tagUpper === 'I' && t === 'EM')) {
        return cur;
      }
      cur = cur.parentElement;
    }
    return null;
  }

  function updateToolbarPressed() {
    if (!toolbarEl) return;
    const noteEl = getActiveNoteEl();
    const sel = window.getSelection?.();
    const insideNote = Boolean(noteEl && sel && sel.rangeCount && noteEl.contains(sel.anchorNode));
    for (const btn of toolbarEl.querySelectorAll('[data-fmt]')) {
      const fmt = btn.getAttribute('data-fmt');
      const tagUpper = (FMT_TO_TAG[fmt] || '').toUpperCase();
      const pressed = insideNote && tagUpper ? Boolean(ancestorTagInNote(sel.anchorNode, noteEl, tagUpper)) : false;
      btn.setAttribute('aria-pressed', pressed ? 'true' : 'false');
    }
  }

  function unwrapElement(el) {
    const parent = el.parentNode;
    if (!parent) return;
    while (el.firstChild) parent.insertBefore(el.firstChild, el);
    parent.removeChild(el);
    parent.normalize();
  }

  function expandCollapsedRangeToWord(range) {
    const node = range.startContainer;
    if (!node || node.nodeType !== Node.TEXT_NODE) return false;
    const text = node.nodeValue || '';
    let start = range.startOffset;
    let end = range.endOffset;
    while (start > 0 && /\S/.test(text[start - 1])) start -= 1;
    while (end < text.length && /\S/.test(text[end])) end += 1;
    if (end > start) {
      range.setStart(node, start);
      range.setEnd(node, end);
      return true;
    }
    return false;
  }

  function selectFallbackPhraseInNote(noteEl) {
    const walker = document.createTreeWalker(noteEl, NodeFilter.SHOW_TEXT);
    let firstText = null;
    while (walker.nextNode()) {
      if ((walker.currentNode.nodeValue || '').trim().length > 0) {
        firstText = walker.currentNode;
        break;
      }
    }
    if (!firstText) return null;
    const text = firstText.nodeValue || '';
    const match = text.match(/\S+(?:\s+\S+)?/);
    if (!match) return null;
    const range = document.createRange();
    range.setStart(firstText, match.index);
    range.setEnd(firstText, match.index + match[0].length);
    return range;
  }

  function applyRichFormat(fmt) {
    const tagLower = FMT_TO_TAG[fmt];
    if (!tagLower) return;
    const tagUpper = tagLower.toUpperCase();
    const active = getActiveRecord();
    const noteEl = getActiveNoteEl();
    if (!active || !noteEl) return;

    noteEl.focus({ preventScroll: true });
    const sel = window.getSelection?.();
    if (!sel) return;

    let range = sel.rangeCount && noteEl.contains(sel.anchorNode) ? sel.getRangeAt(0) : null;
    const key = active.getAttribute('data-key') || '';

    if (range) {
      const existing = ancestorTagInNote(range.commonAncestorContainer, noteEl, tagUpper);
      if (existing) {
        runCommand(`Remove ${fmt}`, () => {
          unwrapElement(existing);
        });
        renderFromDom({
          highlight: true,
          reveal: true,
          smoothScroll: false,
          revealKeys: [`li-note:${key}`, 'editor-note'],
        });
        updateToolbarPressed();
        return;
      }
    }

    if (!range) {
      const existingAny = noteEl.querySelector(tagLower);
      if (existingAny) {
        runCommand(`Remove ${fmt}`, () => {
          unwrapElement(existingAny);
        });
        renderFromDom({
          highlight: true,
          reveal: true,
          smoothScroll: false,
          revealKeys: [`li-note:${key}`, 'editor-note'],
        });
        updateToolbarPressed();
        return;
      }
      range = selectFallbackPhraseInNote(noteEl);
    } else if (range.collapsed) {
      if (!expandCollapsedRangeToWord(range)) {
        range = selectFallbackPhraseInNote(noteEl);
      }
    }

    if (!range || range.collapsed) return;

    let createdWrapper = null;
    runCommand(`Format ${fmt}`, () => {
      const extracted = range.extractContents();
      for (const innerSame of [...(extracted.querySelectorAll?.(tagLower) || [])]) {
        unwrapElement(innerSame);
      }
      const wrapper = document.createElement(tagLower);
      wrapper.append(extracted);
      range.insertNode(wrapper);
      createdWrapper = wrapper;
    });

    if (createdWrapper) {
      const nextRange = document.createRange();
      nextRange.selectNodeContents(createdWrapper);
      sel.removeAllRanges();
      sel.addRange(nextRange);
    }

    renderFromDom({
      highlight: true,
      reveal: true,
      smoothScroll: false,
      revealKeys: [`li-note:${key}`, 'editor-note'],
    });
    updateToolbarPressed();
  }

  // =========================================================
  // BOOK ACTIONS: ADD, REMOVE, SELECT, CHECK, EDIT
  // =========================================================
  function addNewBook({ title = cfg.newTitle, focus = true } = {}) {
    const rec = makeRecordNode({
      title,
      noteHtml: '<p>' + escapeHtml(cfg.newNote) + '</p>',
      read: false,
    });
    const key = rec.getAttribute('data-key') || '';

    runCommand('Add ' + cfg.item, () => {
      recordsEl.append(rec);
    });
    setActiveRecord(rec);

    renderFromDom({
      highlight: true,
      reveal: true,
      smoothScroll: true,
      revealKeys: [`li-open:${key}`, `li-sel:${key}`, 'editor-h2'],
    });

    if (focus) {
      const titleEl = rec.querySelector('.hs-note-title');
      if (titleEl) {
        titleEl.focus();
        const sel = window.getSelection?.();
        if (sel) {
          const range = document.createRange();
          range.selectNodeContents(titleEl);
          sel.removeAllRanges();
          sel.addRange(range);
        }
      }
    }
    return rec;
  }

  function removeBookByKey(key) {
    const records = getRecords();
    const rec = records.find((r) => r.getAttribute('data-key') === key);
    if (!rec) return;

    const fallbackBefore = serializeRecordsSnapshot();
    const removedTitle = cleanSingleLine(rec.querySelector('.hs-note-title')?.textContent || '');
    const wasActive = rec === getActiveRecord();
    const neighbor = rec.nextElementSibling || rec.previousElementSibling;

    runCommand('Remove ' + cfg.item, () => {
      rec.remove();
    });

    if (wasActive) {
      setActiveRecord(neighbor || getRecords()[0] || null);
    }

    renderFromDom({
      highlight: true,
      reveal: true,
      smoothScroll: false,
      revealKeys: ['editor-h2'],
    });
    updateToolbarPressed();
    showDeleteToast(removedTitle, fallbackBefore);
  }

  function normalizePlainEditable(el) {
    if (!el) return;
    for (const br of el.querySelectorAll('br')) br.remove();
    if (el.children.length > 0) {
      el.textContent = cleanSingleLine(el.textContent);
    }
  }

  // Sidebar click & checkbox events
  docRoot.addEventListener('change', (e) => {
    const cb = e.target.closest('input[type="checkbox"]');
    if (!cb) return;
    const li = cb.closest('li[data-key]');
    if (!li) return;
    const key = li.getAttribute('data-key') || '';
    const rec = getRecords().find((r) => r.getAttribute('data-key') === key);
    if (!rec) return;
    const wantRead = Boolean(cb.checked);

    runCommand(wantRead ? 'Mark ' + cfg.item + ' read' : 'Mark ' + cfg.item + ' unread', () => {
      if (wantRead) rec.setAttribute('data-read', '');
      else rec.removeAttribute('data-read');
    });

    renderFromDom({
      highlight: true,
      reveal: true,
      smoothScroll: true,
      revealKeys: [`li-cb:${key}`],
    });
  });

  const closeRowMenus = (except) => {
    for (const list of stage.querySelectorAll('.hs-row-menu__list:not([hidden])')) {
      if (list === except) continue;
      list.hidden = true;
      list.parentElement.querySelector('[data-action="menu"]')?.setAttribute('aria-expanded', 'false');
    }
  };
  document.addEventListener('click', (e) => {
    if (!e.target.closest('.hs-row-menu')) closeRowMenus();
  });
  stage.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape') return;
    const menu = e.target.closest('.hs-row-menu');
    if (!menu) return;
    closeRowMenus();
    menu.querySelector('[data-action="menu"]')?.focus();
  });

  stage.addEventListener('click', (e) => {
    const more = e.target.closest('button[data-action="menu"]');
    if (more) {
      const list = more.parentElement.querySelector('.hs-row-menu__list');
      const opening = list.hidden;
      closeRowMenus();
      if (opening) {
        list.hidden = false;
        more.setAttribute('aria-expanded', 'true');
        list.querySelector('[role="menuitem"]')?.focus();
      }
      return;
    }
    const remove = e.target.closest('button[data-action="remove"]');
    if (remove) {
      const li = remove.closest('li[data-key]');
      if (li) removeBookByKey(li.getAttribute('data-key') || '');
      return;
    }
    const select = e.target.closest('button[data-action="select"]');
    if (select) {
      const li = select.closest('li[data-key]');
      if (!li) return;
      const key = li.getAttribute('data-key') || '';
      const rec = getRecords().find((r) => r.getAttribute('data-key') === key);
      if (rec) {
        window.clay?.undo?.flush?.();
        setActiveRecord(rec);
        renderFromDom({
          highlight: true,
          reveal: true,
          smoothScroll: true,
          revealKeys: ['main-open', 'editor-h2', 'editor-note'],
        });
        updateToolbarPressed();
      }
      return;
    }
    const add = e.target.closest('button[data-action="add"]');
    if (add) {
      addNewBook({ title: cfg.newTitle, focus: true });
    }
  });

  // Delegated title & note editing on #hero-records
  let preTypingSnapshot = null;
  let typingDebounce = null;

  recordsEl.addEventListener('focusin', () => {
    if (!hasClayUndo()) {
      preTypingSnapshot = serializeRecordsSnapshot();
    }
  });

  recordsEl.addEventListener('input', (e) => {
    const rec = e.target.closest?.('article.hs-book-detail');
    if (!rec) return;
    const key = rec.getAttribute('data-key') || '';

    if (!hasClayUndo() && preTypingSnapshot !== null) {
      clearTimeout(typingDebounce);
      const snap = preTypingSnapshot;
      typingDebounce = setTimeout(() => {
        const nowSnap = serializeRecordsSnapshot();
        if (nowSnap !== snap) {
          fallbackUndoStack.push(snap);
          if (fallbackUndoStack.length > 80) fallbackUndoStack.shift();
          fallbackRedoStack.length = 0;
          preTypingSnapshot = nowSnap;
        }
      }, 450);
    }

    if (e.target.closest('.hs-note-title')) {
      const titleEl = rec.querySelector('.hs-note-title');
      normalizePlainEditable(titleEl);
      renderFromDom({
        highlight: true,
        reveal: true,
        smoothScroll: false,
        revealKeys: [`li-sel:${key}`, 'editor-h2'],
      });
      return;
    }

    if (e.target.closest('.hs-note-editor')) {
      renderFromDom({
        highlight: true,
        reveal: true,
        smoothScroll: false,
        revealKeys: [`li-note:${key}`, 'editor-note'],
      });
      updateToolbarPressed();
    }
  });

  recordsEl.addEventListener('keydown', (e) => {
    const titleEl = e.target.closest?.('.hs-note-title');
    if (titleEl) {
      if (e.key === 'Enter') {
        e.preventDefault();
        const noteEl = titleEl.closest('article.hs-book-detail')?.querySelector('.hs-note-editor');
        noteEl?.focus();
      } else if (e.key === 'Escape') {
        titleEl.blur();
      }
      return;
    }

    const noteEl = e.target.closest?.('.hs-note-editor');
    if (noteEl) {
      if ((e.metaKey || e.ctrlKey) && !e.altKey) {
        const k = e.key.toLowerCase();
        if (k === 'b') {
          e.preventDefault();
          applyRichFormat('bold');
          return;
        }
        if (k === 'i') {
          e.preventDefault();
          applyRichFormat('italic');
          return;
        }
      }
      if (e.key === 'Escape') {
        noteEl.blur();
      }
    }
  });

  recordsEl.addEventListener('paste', (e) => {
    const editable = e.target.closest?.('.hs-note-title, .hs-note-editor');
    if (!editable) return;
    e.preventDefault();
    const text = cleanSingleLine(e.clipboardData?.getData('text/plain') || '');
    const sel = window.getSelection?.();
    if (!sel || !sel.rangeCount) return;
    runCommand('Paste text', () => {
      const range = sel.getRangeAt(0);
      range.deleteContents();
      range.insertNode(document.createTextNode(text));
      range.collapse(false);
      if (editable.classList.contains('hs-note-title')) {
        normalizePlainEditable(editable);
      }
    });
    renderFromDom({ highlight: true, reveal: true, smoothScroll: false });
  });

  if (toolbarEl) {
    toolbarEl.addEventListener('pointerdown', (e) => {
      if (e.target.closest('[data-fmt]')) {
        e.preventDefault();
      }
    });
    toolbarEl.addEventListener('click', (e) => {
      const btn = e.target.closest('[data-fmt]');
      if (!btn) return;
      applyRichFormat(btn.getAttribute('data-fmt'));
    });
  }

  document.addEventListener('selectionchange', () => {
    const noteEl = getActiveNoteEl();
    if (noteEl && document.activeElement === noteEl) {
      updateToolbarPressed();
    }
  });

  // Keep saved .hyperclay snapshot pristine if homepage itself saves
  const initialStageHtml = stage.innerHTML;
  function registerSnapshotGuard() {
    if (window.__hsHeroSnapRegistered || !window.clay?.onSnapshot) return;
    window.__hsHeroSnapRegistered = true;
    window.clay.onSnapshot((snapRoot) => {
      const snapStage = snapRoot.querySelector('#hero-stage');
      if (snapStage) snapStage.innerHTML = initialStageHtml;
    });
  }
  if (window.clay?.ready?.then) {
    window.clay.ready.then(registerSnapshotGuard, registerSnapshotGuard);
  }
  registerSnapshotGuard();

  setActiveRecord(getActiveRecord());
  renderFromDom({ highlight: false, reveal: false });
})();
