// Project W editor bridge, served only on editor preview pages (architecture
// §4.4) by Storefront and by the local editor in `merqa theme dev`.
// Protocol v3. Messages carry ids and sequences — never HTML. While the head
// is parsed (before theme scripts run) the bridge hands the editor one end of
// a MessageChannel with a `connect` message to the editor's origin; from then
// on both sides talk only through that port, which no other script in the
// page holds, so a script in the page cannot speak for the bridge. When the
// page goes, the bridge says `leaving` on its port and the next page connects.
// Selections, shortcuts and toolbar actions come only from real user input
// (event.isTrusted), never from events a script dispatches. When the editor
// reports a change, this script fetches fresh HTML from its own origin and
// merges it into the page with morphdom, so the page never flashes or loses
// its scroll position. The editing chrome (outlines, labels, toolbar,
// insertion line) lives in a shadow root on <html>, out of reach of theme CSS
// and of page merges.
//
// Configuration is the JSON in <script type="application/json"
// id="merqa-preview-config"> placed before this script (no inline script, so a
// `script-src 'self'` policy holds):
//   editorOrigin   origin of the editor window framing the page; the port
//                  is handed only to it
//   session        preview session id carried by every message
//   sequence       overlay sequence the page was rendered with
//   template       template the page rendered
//   sectionURL     same-origin endpoint for one section's fresh HTML; the
//                  bridge adds ?section=&seq=&path= (default /__merqa/section)
//   sequenceParam  query parameter carrying the sequence on page refreshes
//                  (default __merqa_seq)
//   data           "sample" when the page shows synthetic data (no cart to
//                  read: themes show a sample cart); absent for live data
// Both endpoints answer 409 until the overlay carrying seq is applied.
//
// The script runs while the head is parsed, so window.__MERQA_PREVIEW__ (the
// configuration) is set before theme scripts run — themes use it to switch
// off effects in previews; the editing chrome starts once the DOM is ready.
(() => {
  'use strict';
  // Editor events for theme scripts, in dispatch order: what stops being
  // selected first (block, then its section), then what becomes selected
  // (section, then its block). Block ids repeat across sections, so a block
  // is the pair (sectionId, blockId).
  function selectionEvents(prev, next) {
    const sameSection = prev.sectionId === next.sectionId;
    const sameBlock = sameSection && prev.blockId === next.blockId;
    const events = [];
    if (prev.blockId && !sameBlock) events.push({ type: 'merqa:block:deselect', sectionId: prev.sectionId, blockId: prev.blockId });
    if (prev.sectionId && !sameSection) events.push({ type: 'merqa:section:deselect', sectionId: prev.sectionId, blockId: null });
    if (next.sectionId && !sameSection) events.push({ type: 'merqa:section:select', sectionId: next.sectionId, blockId: null });
    if (next.blockId && !sameBlock) events.push({ type: 'merqa:block:select', sectionId: next.sectionId, blockId: next.blockId });
    return events;
  }

  // How long to wait before asking again for fresh HTML, or -1 to stop: 409
  // means the overlay with this sequence has not landed, 429/503 that the data
  // behind the page is busy (a page still loading holds the live developer
  // API's capacity). Both pass; anything else is the answer.
  function retryDelay(status, attempt, retryAfter) {
    if (status === 409) return 60 * (attempt + 1);
    if (status !== 429 && status !== 503) return -1;
    const asked = Number(retryAfter);
    return Math.min(2000, Number.isFinite(asked) && asked > 0 ? asked * 1000 : 200 * (attempt + 1));
  }
  /**
   * The insertion point a pointer at y is on: within edge px of a section's
   * top or bottom. The boundary between two sections of one group is a single
   * point (before the lower one), so crossing it does not move the line.
   * section: { id, top, bottom, nextId } (nextId: the following section in its group).
   */
  function insertionPoint(section, y, edge) {
    if (y - section.top < edge) return { sectionId: section.id, position: 'before' };
    if (section.bottom - y < edge) return section.nextId ? { sectionId: section.nextId, position: 'before' } : { sectionId: section.id, position: 'after' };
    return null;
  }

  // The platform's trusted shells (checkout family, account center) are apps
  // that draw themselves from their data-config: merging fresh server HTML
  // would put their loading skeleton back. They refresh themselves in place
  // (refreshShellInPlace) and reload only when they cannot.
  function refreshesByReload(doc) {
    return Boolean(doc.getElementById('merqa-checkout') || doc.getElementById('merqa-account'));
  }

  // A trusted shell offers window.__merqaShellRefresh(url): it fetches its page
  // at url (with the overlay sequence), takes the new brand, header and config
  // and re-renders without reloading. True when it did; false means reload.
  async function refreshShellInPlace(win, href, sequenceParam, sequence) {
    if (typeof win.__merqaShellRefresh !== 'function') return false;
    const url = new URL(href);
    url.hash = '';
    url.searchParams.set(sequenceParam, String(sequence));
    try {
      return (await win.__merqaShellRefresh(url.toString())) === true;
    } catch {
      return false;
    }
  }

  // The element a trusted shell marks for an editor target: regions are
  // data-merqa-section="<region>", blocks data-merqa-block="<region>:<index>"
  // (checkout-layout.md "Editor"). The shell's stylesheet draws the
  // merqa-pv-selected / merqa-pv-hovered outlines; the theme section chrome is not used there.
  function shellSelector(sectionId, blockId) {
    if (typeof sectionId !== 'string' || !/^[a-z0-9_]{1,64}$/.test(sectionId)) return null;
    if (blockId !== null && blockId !== undefined) return /^[0-9]{1,2}$/.test(String(blockId)) ? `[data-merqa-block="${sectionId}:${blockId}"]` : null;
    return `[data-merqa-section="${sectionId}"]`;
  }
  // The target a shell mark names (data-merqa-section, data-merqa-block), or null
  // when the mark is not a safe id: the inverse of shellSelector.
  function shellTarget(section, block) {
    if (block) {
      const parts = String(block).split(':');
      return parts.length === 2 && shellSelector(parts[0], parts[1]) ? { sectionId: parts[0], blockId: parts[1] } : null;
    }
    return shellSelector(section, null) ? { sectionId: section, blockId: null } : null;
  }

  const PROTOCOL = 3;
  // A message of this bridge for the editor.
  function envelope(session, type, payload) {
    return Object.assign({ source: 'merqa-preview', protocol: PROTOCOL, session, type }, payload || {});
  }
  // The editor's message from the port, or null when it is not one for this session.
  function editorMessage(data, session) {
    return data && typeof data === 'object' && data.source === 'merqa-editor' && data.protocol === PROTOCOL && data.session === session ? data : null;
  }
  // Only the person using the preview selects, presses shortcuts or uses the toolbar: never an event a script dispatched.
  function fromUser(event) {
    return !!event && event.isTrusted === true;
  }

  function logicalPath(location, prefix) {
    const path = location.pathname;
    if (!prefix) return path + location.search;
    if (!path.startsWith(prefix + '/')) return '/';
    const logical = path.slice(prefix.length) + location.search;
    return logical.includes(prefix) ? '/' : logical;
  }

  // Resolve against the logical page so even ../../ cannot escape a draft.
  function scopeURL(input, base, prefix) {
    if (!prefix) return input;
    try {
      const current = new URL(base);
      const target = new URL(input, current.origin + logicalPath(current, prefix));
      if (target.origin !== current.origin || target.username || target.password || target.protocol !== current.protocol) return input;
      const path = target.pathname + target.search + target.hash;
      return path.startsWith(prefix + '/') ? path : prefix + path;
    } catch {
      return input;
    }
  }

  function scopeNavigation(prefix) {
    const scoped = input => scopeURL(input, window.location.href, prefix);
    const originalFetch = window.fetch.bind(window);
    window.fetch = (input, init) => {
      if (input instanceof Request) {
        const path = scoped(input.url);
        if (path !== input.url) input = new Request(new URL(path, location.origin), input);
      } else input = scoped(input);
      return originalFetch(input, init);
    };
    const open = XMLHttpRequest.prototype.open;
    XMLHttpRequest.prototype.open = function(method, url, ...args) {
      return open.call(this, method, scoped(url), ...args);
    };
    for (const name of ['pushState', 'replaceState']) {
      const original = history[name].bind(history);
      history[name] = (state, title, url) => original(state, title, url == null ? url : scoped(url));
    }
    const rewrite = node => {
      const href = node.getAttribute('href');
      if (href == null) return;
      const next = scoped(href);
      if (next !== href) node.setAttribute('href', next);
    };
    // Also cover anchors added by theme scripts after an overlay refresh.
    for (const event of ['click', 'auxclick', 'contextmenu']) {
      document.addEventListener(event, e => {
        const link = e.target?.closest?.('a[href],area[href]');
        if (link) rewrite(link);
      }, true);
    }
    new MutationObserver(records => {
      for (const record of records) {
        for (const node of record.type === 'attributes' ? [record.target] : record.addedNodes) {
          if (node.matches?.('a[href],area[href]')) rewrite(node);
          if (record.type === 'childList') node.querySelectorAll?.('a[href],area[href]').forEach(rewrite);
        }
      }
    }).observe(document.documentElement, { childList: true, subtree: true, attributes: true, attributeFilter: ['href'] });
  }

  if (typeof window === 'undefined' && typeof module === 'object' && module.exports) {
    module.exports = { scopeURL, logicalPath, selectionEvents, retryDelay, insertionPoint, refreshesByReload, refreshShellInPlace, shellSelector, shellTarget, envelope, editorMessage, fromUser };
    return;
  }

  let config = null;
  try {
    const configEl = document.getElementById('merqa-preview-config');
    config = JSON.parse(configEl?.textContent || 'null');
    configEl?.remove();
  } catch {
    config = null;
  }
  if (!config || typeof config !== 'object' || typeof config.editorOrigin !== 'string' || typeof config.session !== 'string') return;
  const prefix = config.pathPrefix || window.location.pathname.match(/^\/__preview\/[a-z0-9]+(?=\/)/)?.[0] || '';
  if (prefix) scopeNavigation(prefix);
  if (config.resources && window.origin === 'null' && /^\/__preview-resources\/[a-z2-7]+$/.test(config.resources)) {
    // The resource handle grants only a guest read. Keep navigation and writes unchanged.
    const originalFetch = window.fetch.bind(window);
    window.fetch = (input, init) => {
      const url = new URL(input instanceof Request ? input.url : input, location.href);
      const method = init?.method || (input instanceof Request ? input.method : 'GET');
      if (method === 'GET' && url.origin === location.origin && url.pathname === '/api/storefront/v1/cart') {
        url.pathname = config.resources + url.pathname;
        input = input instanceof Request ? new Request(url, input) : url;
      }
      return originalFetch(input, init);
    };
  }
  config.selected = { sectionId: null, blockId: null };
  window.__MERQA_PREVIEW__ = {
    template: config.template,
    sequence: config.sequence,
    data: config.data,
    selected: config.selected,
  };
  const morph = window.morphdom;
  if (window.parent === window && !prefix && config.editorOrigin === location.origin) {
    // An independent storefront preview, never the editor frame or a share link.
    document.addEventListener('DOMContentLoaded', async () => {
      const isolated = window.origin === 'null';
      const response = isolated ? null : await fetch('/admin/preview', {cache:'no-store'}).catch(() => null);
      if (!isolated && !response?.ok) return;
      const theme = isolated ? null : await response.json();
      const zh = navigator.language.startsWith('zh');
      const host = document.createElement('div');
      const root = host.attachShadow({ mode: 'closed' });
      const style = new CSSStyleSheet();
      style.replaceSync(`
        :host { all:initial; position:fixed; inset:auto 12px max(14px,env(safe-area-inset-bottom)); z-index:2147483647; pointer-events:none; }
        nav { pointer-events:auto; width:fit-content; max-width:100%; margin:auto; display:flex; align-items:center; gap:12px;
          padding:7px 8px 7px 15px; border-radius:14px; background:#202020; color:#fff; box-shadow:0 4px 22px #0003;
          font:500 13px/20px system-ui,sans-serif; box-sizing:border-box; }
        span { min-width:0; overflow:hidden; white-space:nowrap; text-overflow:ellipsis; }
        a,button { color:inherit; background:none; font:inherit; white-space:nowrap; cursor:pointer; padding:6px; border:0; text-decoration:none; }
        a:hover { text-decoration:underline; }
        button { background:white; color:#202020; padding-inline:11px; border-radius:8px; }
        @media(max-width:420px) { nav { gap:4px; font-size:12px; } }
      `);
      root.adoptedStyleSheets = [style];
      const nav = document.createElement('nav');
      const label = document.createElement('span');
      label.textContent = (zh ? '预览 · ' : 'Preview · ') + (theme?.name ?? (zh ? '脚本隔离' : 'Isolated scripts'));
      const select = document.createElement('a');
      select.href = '/admin/themes';
      select.textContent = zh ? '切换主题' : 'Switch theme';
      const exit = document.createElement('button');
      exit.textContent = zh ? '退出预览' : 'Exit preview';
      exit.onclick = async () => {
        if (isolated) {
          location.assign('/admin/preview?leave=1');
          return;
        }
        exit.disabled = true;
        const result = await fetch('/admin/preview?exit=1', {method:'POST'}).catch(() => null);
        if (result?.ok) location.reload();
        else { exit.disabled = false; exit.textContent = zh ? '重试退出' : 'Retry exit'; }
      };
      nav.append(label,select,exit);
      root.append(nav);
      document.body.append(host);
    }, {once:true});
    return;
  }
  if (window.parent === window || typeof morph !== 'function') return;
  const local = (value) => typeof value === 'string' && value.startsWith('/') && !value.startsWith('//');
  const sectionURL = local(config.sectionURL) ? config.sectionURL : '/__merqa/section';
  const sequenceParam = typeof config.sequenceParam === 'string' && config.sequenceParam ? config.sequenceParam : '__merqa_seq';
  // The channel to the editor, handed over now: this script runs before the page's own scripts.
  const channel = new MessageChannel();
  const port = channel.port1;
  window.parent.postMessage(envelope(config.session, 'connect'), config.editorOrigin, [channel.port2]);
  window.addEventListener('pagehide', () => port.postMessage(envelope(config.session, 'leaving')));
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => start(), { once: true });
  else start();

  // Adds css to a document or shadow root as a constructed sheet (no style element for a policy to
  // block, nothing for a page merge to drop); a style element only where sheets cannot be constructed.
  function adoptStyles(target, css) {
    try {
      const sheet = new CSSStyleSheet();
      sheet.replaceSync(css);
      target.adoptedStyleSheets = [...target.adoptedStyleSheets, sheet];
    } catch {
      const style = document.createElement('style');
      style.textContent = css;
      (target === document ? document.head : target).appendChild(style);
    }
  }

  function start() {
  const send = (type, payload) => port.postMessage(envelope(config.session, type, payload));

  const pagePath = () => logicalPath(window.location, prefix);
  const sectionNode = (id) => document.querySelector(`[data-merqa-section-id="${CSS.escape(id)}"]`);
  const blockNode = (section, id) => section && section.querySelector(`[data-merqa-block-id="${CSS.escape(id)}"]`);

  // ---- Editing chrome ---------------------------------------------------------
  const host = document.createElement('merqa-editor-overlay');
  host.setAttribute('aria-hidden', 'true');
  const root = host.attachShadow({ mode: 'closed' });
  // Styles go in through the CSSOM (constructed sheets), not style elements, so a page whose
  // policy allows only nonce'd styles (the checkout and account shells, strict themes) still gets them.
  const CHROME_CSS = `
      :host { all: initial; }
      .layer { position: fixed; inset: 0; pointer-events: none; z-index: 2147483646; font: 500 12px/1 -apple-system, BlinkMacSystemFont, "Segoe UI", Inter, sans-serif; }
      .box { position: fixed; box-sizing: border-box; display: none; border-radius: 2px; }
      .box.on { display: block; }
      .hover { outline: 1px solid rgba(37, 99, 235, .9); outline-offset: -1px; }
      .hover.block { outline-style: dashed; }
      /* The selection's label and toolbar stay above the insertion line near its edge. */
      .selected { outline: 2px solid #2563eb; outline-offset: -2px; z-index: 2; }
      .chip, .tools, .insert button { zoom: var(--ui, 1); }
      .chip { position: absolute; left: -2px; top: -22px; height: 20px; padding: 0 7px; display: flex; align-items: center; gap: 4px;
              border-radius: 4px 4px 4px 0; background: #2563eb; color: #fff; white-space: nowrap; letter-spacing: .01em; }
      .hover .chip { background: rgba(37, 99, 235, .92); }
      .inside .chip { top: calc(var(--push, 0px) + 2px); left: 2px; border-radius: 4px; }
      .tools { position: absolute; right: -2px; top: -30px; display: flex; gap: 1px; padding: 2px; border-radius: 7px; background: #111827;
               box-shadow: 0 6px 16px rgba(17, 24, 39, .25); pointer-events: auto; }
      .inside .tools { top: calc(var(--push, 0px) + 6px); right: 6px; }
      .tools[hidden] { display: none; }
      .tools button { all: unset; box-sizing: border-box; width: 26px; height: 24px; display: grid; place-items: center; border-radius: 5px; color: #e5e7eb; cursor: pointer; }
      .tools button:hover { background: rgba(255,255,255,.14); color: #fff; }
      .tools button:disabled { opacity: .35; cursor: default; background: none; }
      .tools button:focus-visible { outline: 2px solid #93c5fd; }
      .tools svg { width: 16px; height: 16px; fill: none; stroke: currentColor; stroke-width: 1.7; stroke-linecap: round; stroke-linejoin: round; }
      .insert { position: fixed; height: 0; display: none; border-top: 2px solid #2563eb; z-index: 1; }
      .insert.on { display: block; }
      .insert button { all: unset; position: absolute; left: 50%; top: -12px; transform: translateX(-50%); height: 22px; padding: 0 10px 0 8px;
                       display: flex; align-items: center; gap: 4px; border-radius: 11px; background: #2563eb; color: #fff; cursor: pointer;
                       box-shadow: 0 4px 10px rgba(37, 99, 235, .35); pointer-events: auto; }
      .insert button:hover { background: #1d4ed8; }
      /* At the page's top or bottom edge the label sits inside the frame, beside the line. */
      .insert.edge-top button { top: 4px; }
      .insert.edge-bottom button { top: auto; bottom: 4px; }
      .ghost { outline: 2px dashed #7c3aed; outline-offset: -2px; background: rgba(124, 58, 237, .04); }
      .ghost .chip { background: #7c3aed; }
  `;
  root.innerHTML = `
    <div class="layer">
      <div class="box hover"><div class="chip"></div></div>
      <div class="box ghost"><div class="chip">Preview</div></div>
      <div class="box selected">
        <div class="chip"></div>
        <div class="tools" role="toolbar">
          <button data-action="move-up" title="Move up"><svg viewBox="0 0 20 20"><path d="M10 15V5M5.5 9.5 10 5l4.5 4.5"/></svg></button>
          <button data-action="move-down" title="Move down"><svg viewBox="0 0 20 20"><path d="M10 5v10M5.5 10.5 10 15l4.5-4.5"/></svg></button>
          <button data-action="duplicate" title="Duplicate"><svg viewBox="0 0 20 20"><rect x="7" y="7" width="9" height="9" rx="1.5"/><path d="M13 7V5.5A1.5 1.5 0 0 0 11.5 4h-6A1.5 1.5 0 0 0 4 5.5v6A1.5 1.5 0 0 0 5.5 13H7"/></svg></button>
          <button data-action="hide" title="Hide"><svg viewBox="0 0 20 20"><path d="M3 3l14 14M8.6 8.6a2 2 0 0 0 2.8 2.8M6.2 6.3C4.4 7.4 3 9.2 2.5 10c1.2 2 4 5 7.5 5 1.4 0 2.6-.4 3.7-1.1M9 5.1c.3 0 .7-.1 1-.1 3.5 0 6.3 3 7.5 5-.4.7-1 1.6-1.8 2.4"/></svg></button>
          <button data-action="remove" title="Remove"><svg viewBox="0 0 20 20"><path d="M4.5 6h11M8 6V4.5h4V6M6 6l.7 9.2a1.5 1.5 0 0 0 1.5 1.3h3.6a1.5 1.5 0 0 0 1.5-1.3L14 6"/></svg></button>
        </div>
      </div>
      <div class="insert"><button type="button"><svg viewBox="0 0 20 20" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2"><path d="M10 4v12M4 10h12"/></svg>Add section</button></div>
    </div>`;
  adoptStyles(root, CHROME_CSS);
  document.documentElement.appendChild(host);
  // The page scrolls inside the editor's frame: a thin scrollbar there, not
  // the classic gutter of "always show scrollbars". Editor previews only.
  adoptStyles(document, 'html{scrollbar-width:thin;scrollbar-color:rgba(0,0,0,.22) transparent}');
  const $ = (s) => root.querySelector(s);
  const hoverBox = $('.hover');
  const ghostBox = $('.ghost');
  const selectBox = $('.selected');
  const insertLine = $('.insert');

  let labels = { sections: {}, blocks: {}, locked: {} };
  let selected = { sectionId: null, blockId: null };
  let hovered = { sectionId: null, blockId: null };
  let ghostId = null;
  let insertAt = null; // { sectionId, position }

  // ---- Editor events for theme scripts ---------------------------------------
  // Themes open what is selected (a cart drawer, a popup, a slide) on
  // merqa:section:select / merqa:block:select and close it on the deselect events.
  function emit(type, sectionId, blockId) {
    const section = sectionId && sectionNode(sectionId);
    const el = blockId ? blockNode(section, blockId) : section;
    if (el) el.dispatchEvent(new CustomEvent(type, { bubbles: true, detail: { sectionId, blockId: blockId || null } }));
  }
  function setSelected(next) {
    const events = selectionEvents(selected, next);
    selected = next;
    // Scripts that start later (lazily loaded components) read the selection here.
    config.selected = { sectionId: next.sectionId, blockId: next.blockId };
    if (window.__MERQA_PREVIEW__) window.__MERQA_PREVIEW__.selected = config.selected;
    for (const e of events) emit(e.type, e.sectionId, e.blockId);
  }
  /** A section was replaced: it loads, and whatever was selected in it is selected again. */
  function reloaded(sectionId) {
    emit('merqa:section:load', sectionId, null);
    if (selected.sectionId !== sectionId) return;
    emit('merqa:section:select', sectionId, null);
    if (selected.blockId) emit('merqa:block:select', sectionId, selected.blockId);
  }

  const labelFor = (sectionId, blockId) =>
    // Block ids are unique within their section only.
    (blockId ? labels.blocks[sectionId]?.[blockId] : labels.sections[sectionId]) ||
    (blockId ? 'Block' : sectionNode(sectionId)?.getAttribute('data-merqa-section-type') || 'Section');

  function target(sectionId, blockId) {
    const section = sectionId && sectionNode(sectionId);
    if (!section) return null;
    return visible((blockId && blockNode(section, blockId)) || section);
  }

  const empty = (el) => { const r = el.getBoundingClientRect(); return r.width === 0 || r.height === 0; };
  /**
   * What to outline for an element. An overlay's wrapper has no size of its
   * own (its dialog or banner is fixed or in the top layer): use its first
   * visible descendant, or the wrapper when nothing is shown.
   */
  function visible(el) {
    if (!empty(el)) return el;
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_ELEMENT);
    for (let n = walker.nextNode(), i = 0; n && i < 200; n = walker.nextNode(), i++) {
      if (!empty(n)) return n;
    }
    return el;
  }

  let ui = 1;

  /** Bottom edge of whatever is pinned over the top of the viewport (a sticky header), unless it holds el. */
  function topInset(el) {
    let inset = 0;
    for (const hit of document.elementsFromPoint(window.innerWidth / 2, 1)) {
      for (let n = hit; n && n !== document.body && n !== document.documentElement; n = n.parentElement) {
        const position = getComputedStyle(n).position;
        if (position !== 'fixed' && position !== 'sticky') continue;
        const b = n.getBoundingClientRect();
        if (!n.contains(el) && b.top <= 1 && b.bottom < window.innerHeight / 2) inset = Math.max(inset, b.bottom);
        break;
      }
    }
    return inset;
  }

  function place(box, el) {
    if (!el) {
      box.classList.remove('on');
      return;
    }
    const r = el.getBoundingClientRect();
    if (r.width === 0 && r.height === 0) {
      box.classList.remove('on');
      return;
    }
    box.style.left = `${Math.max(r.left, 0)}px`;
    box.style.top = `${r.top}px`;
    box.style.width = `${Math.min(r.width, window.innerWidth - Math.max(r.left, 0))}px`;
    box.style.height = `${r.height}px`;
    // Labels go inside the box when there is no room above it, below any sticky header.
    const inset = topInset(el);
    box.classList.toggle('inside', r.top - inset < 34 * ui);
    box.style.setProperty('--push', `${Math.max(0, inset - r.top) / ui}px`);
    box.classList.add('on');
  }

  function render() {
    const sel = target(selected.sectionId, selected.blockId);
    place(selectBox, sel);
    if (sel) {
      selectBox.querySelector('.chip').textContent = labelFor(selected.sectionId, selected.blockId);
      const group = sel.closest('[data-merqa-section-id]')?.parentElement;
      const siblings = selected.blockId
        ? [...(sectionNode(selected.sectionId)?.querySelectorAll('[data-merqa-block-id]') || [])].filter(n => !n.getAttribute('data-merqa-block-id').includes('/') && (n.getAttribute('data-merqa-block-parent') || '') === (sel.getAttribute('data-merqa-block-parent') || ''))
        : [...(group?.children || [])].filter((n) => n.hasAttribute('data-merqa-section-id'));
      const index = siblings.indexOf(sel);
      selectBox.querySelector('[data-action="move-up"]').disabled = index <= 0;
      selectBox.querySelector('[data-action="move-down"]').disabled = index === -1 || index >= siblings.length - 1;
      selectBox.querySelector('.tools').hidden = !!selected.blockId?.includes('/');
      const locked = !selected.blockId && labels.locked[selected.sectionId];
      selectBox.querySelector('[data-action="duplicate"]').disabled = !!locked;
      selectBox.querySelector('[data-action="remove"]').disabled = !!locked;
    }
    const same = hovered.sectionId === selected.sectionId && hovered.blockId === selected.blockId;
    const hov = same ? null : target(hovered.sectionId, hovered.blockId);
    place(hoverBox, hov);
    hoverBox.classList.toggle('block', !!hovered.blockId);
    if (hov) hoverBox.querySelector('.chip').textContent = labelFor(hovered.sectionId, hovered.blockId);
    place(ghostBox, ghostId ? sectionNode(ghostId) : null);
    if (insertAt) {
      const el = sectionNode(insertAt.sectionId);
      if (el) {
        const r = el.getBoundingClientRect();
        insertLine.style.left = `${Math.max(r.left, 0) + 8}px`;
        insertLine.style.width = `${Math.max(r.width - 16, 0)}px`;
        // Kept inside the frame: the first section's line is at the very top.
        const y = Math.min(Math.max(insertAt.position === 'before' ? r.top : r.bottom, 0), window.innerHeight - 2);
        insertLine.style.top = `${y}px`;
        insertLine.classList.toggle('edge-top', y < 14 * ui);
        insertLine.classList.toggle('edge-bottom', y > window.innerHeight - 14 * ui);
        insertLine.classList.add('on');
      }
    } else insertLine.classList.remove('on');
  }

  let frame = 0;
  const schedule = () => {
    if (!frame) frame = requestAnimationFrame(() => { frame = 0; render(); });
  };
  window.addEventListener('scroll', schedule, { capture: true, passive: true });
  window.addEventListener('resize', schedule);
  new ResizeObserver(schedule).observe(document.documentElement);

  // ---- Pointer: hover, select, insert -----------------------------------------
  const EDGE = 14;
  // ---- Browse mode: the page as shoppers see it, no editing chrome --------------
  let browsing = false;
  let selectedBeforeBrowse = null;
  function setBrowsing(on) {
    if (on === browsing) return;
    browsing = on;
    root.querySelector('.layer').style.display = on ? 'none' : '';
    if (on) {
      // Overlays shown because they were selected close; they come back after.
      selectedBeforeBrowse = selected;
      setSelected({ sectionId: null, blockId: null });
      hovered = { sectionId: null, blockId: null };
      insertAt = null;
    } else if (selectedBeforeBrowse) {
      setSelected(selectedBeforeBrowse);
      selectedBeforeBrowse = null;
    }
    schedule();
  }

  // The line hides a moment after the pointer leaves it, so reaching for its
  // button never makes it blink.
  let hideInsert = 0;
  function setInsert(next) {
    clearTimeout(hideInsert);
    hideInsert = 0;
    if (next) {
      if (!insertAt || next.sectionId !== insertAt.sectionId || next.position !== insertAt.position) {
        insertAt = next;
        schedule();
      }
    } else if (insertAt) {
      hideInsert = setTimeout(() => { hideInsert = 0; insertAt = null; schedule(); }, 180);
    }
  }
  /** The following section in the same group (the template, or one layout section group). */
  function nextSectionId(section) {
    let n = section.nextElementSibling;
    while (n && !n.hasAttribute('data-merqa-section-id')) n = n.nextElementSibling;
    const group = (el) => el.getAttribute('data-merqa-section-group') || '';
    return n && group(n) === group(section) ? n.getAttribute('data-merqa-section-id') : null;
  }

  document.addEventListener('pointermove', (event) => {
    if (browsing || !fromUser(event)) return;
    // On the editing chrome (the insert button, the toolbar) the pointer is on
    // the overlay, not in a section: keep the hover, selection and line it belongs to.
    if (event.composedPath().includes(host)) {
      clearTimeout(hideInsert);
      hideInsert = 0;
      return;
    }
    const section = event.target.closest?.('[data-merqa-section-id]');
    const block = event.target.closest?.('[data-merqa-block-id]');
    const next = {
      sectionId: section ? section.getAttribute('data-merqa-section-id') : null,
      blockId: block && section && section.contains(block) ? block.getAttribute('data-merqa-block-id') : null,
    };
    let insert = null;
    if (section) {
      const r = section.getBoundingClientRect();
      insert = insertionPoint({ id: next.sectionId, top: r.top, bottom: r.bottom, nextId: nextSectionId(section) }, event.clientY, EDGE);
    }
    setInsert(insert);
    if (next.sectionId !== hovered.sectionId || next.blockId !== hovered.blockId) {
      hovered = next;
      send('hovered', next);
      schedule();
    }
  }, { passive: true });
  document.documentElement.addEventListener('pointerleave', (event) => {
    if (browsing || !fromUser(event)) return;
    hovered = { sectionId: null, blockId: null };
    clearTimeout(hideInsert);
    hideInsert = 0;
    insertAt = null;
    if (shellHover) {
      shellHover = '';
      shellMark('hovered', null, null, false);
    }
    send('hovered', hovered);
    schedule();
  });

  // First click selects; a click on a link inside what is already selected
  // follows it, so merchants can still browse the store in the preview.
  // Trusted shells: a click on a marked region or block selects it instead of acting.
  // The shell draws itself after this script starts and redraws on its own: marks are kept and put back.
  const shellMarks = { selected: null, hovered: null };
  const paintShell = (kind, scroll) => {
    const cls = kind === 'selected' ? 'merqa-pv-selected' : 'merqa-pv-hovered';
    const selector = shellMarks[kind];
    const el = selector && document.querySelector(selector);
    for (const other of document.querySelectorAll('.' + cls)) if (other !== el) other.classList.remove(cls);
    if (!el) return;
    el.classList.add(cls);
    if (scroll) el.scrollIntoView({ block: 'center', behavior: 'smooth' });
  };
  const shellMark = (kind, sectionId, blockId, scroll) => {
    shellMarks[kind] = shellSelector(sectionId, blockId);
    paintShell(kind, scroll);
  };
  // A shell routes inside itself (the account center's pages): the editor follows the new address as a new page.
  let shellPath = pagePath();
  new MutationObserver(() => {
    if (!refreshesByReload(document)) return;
    for (const kind of ['selected', 'hovered']) {
      const el = shellMarks[kind] && document.querySelector(shellMarks[kind]);
      if (el && !el.classList.contains(kind === 'selected' ? 'merqa-pv-selected' : 'merqa-pv-hovered')) paintShell(kind, kind === 'selected');
    }
    if (pagePath() !== shellPath) {
      shellPath = pagePath();
      send('ready', { path: shellPath, template: config.template, sequence: config.sequence });
    }
  }).observe(document.documentElement, { childList: true, subtree: true });
  const shellTargetAt = (node) => {
    const el = node?.closest?.('[data-merqa-block],[data-merqa-section]');
    return el ? shellTarget(el.getAttribute('data-merqa-section'), el.getAttribute('data-merqa-block')) : null;
  };
  document.addEventListener('click', (event) => {
    if (browsing || !fromUser(event) || !refreshesByReload(document)) return;
    const target = shellTargetAt(event.target);
    if (!target) return;
    event.preventDefault();
    event.stopPropagation();
    shellMark('selected', target.sectionId, target.blockId, false);
    send('selected', target);
  }, true);
  let shellHover = '';
  document.addEventListener('pointerover', (event) => {
    if (browsing || !fromUser(event) || !refreshesByReload(document)) return;
    const target = shellTargetAt(event.target);
    const key = target ? `${target.sectionId}:${target.blockId}` : '';
    if (key === shellHover) return;
    shellHover = key;
    shellMark('hovered', target?.sectionId ?? null, target?.blockId ?? null, false);
    send('hovered', target || { sectionId: null, blockId: null });
  }, { passive: true });
  document.addEventListener('click', (event) => {
    if (browsing || !fromUser(event)) return;
    const section = event.target?.closest?.('[data-merqa-section-id]');
    if (!section) return;
    const block = event.target?.closest?.('[data-merqa-block-id]');
    const sectionId = section.getAttribute('data-merqa-section-id');
    const blockId = block && section.contains(block) ? block.getAttribute('data-merqa-block-id') : null;
    const already = selected.sectionId === sectionId && (selected.blockId === blockId || !blockId);
    const interactive = event.target?.closest?.('a[href], button, input, select, textarea, summary, label');
    if (!already && interactive) event.preventDefault();
    if (interactive && interactive.matches('form button, button[type=submit]')) event.preventDefault();
    setSelected({ sectionId, blockId });
    send('selected', selected);
    schedule();
  }, true);
  // Editor shortcuts work with focus in the page too: they are passed to the
  // editor instead of the page (never while typing in a field, never in browse
  // mode except the mode switch itself).
  const typing = (el) => !!el && el.closest && !!el.closest('input:not([type=checkbox]):not([type=radio]):not([type=range]), textarea, select, [contenteditable="true"]');
  document.addEventListener('keydown', (event) => {
    if (!fromUser(event)) return;
    const mod = event.metaKey || event.ctrlKey;
    const key = event.key;
    const commandKey = mod && ['k', 's', 'z', 'd', '\\'].includes(key.toLowerCase());
    const bareKey = !mod && !event.altKey && ['p', '[', ']', '?', 'Escape', 'Delete', 'Backspace'].includes(key.length === 1 ? key.toLowerCase() : key);
    const moveKey = event.altKey && !mod && (key === 'ArrowUp' || key === 'ArrowDown');
    if (!commandKey && !((bareKey || moveKey) && !typing(event.target))) return;
    if (commandKey && key.toLowerCase() !== 'k' && typing(event.target)) return; // the field's own undo
    if (browsing && !(key.toLowerCase() === 'p' || commandKey)) return;
    event.preventDefault();
    send('key', { key, mod, shift: event.shiftKey, alt: event.altKey });
  }, true);

  // Forms in the preview never submit: they would act on the live store.
  document.addEventListener('submit', (event) => event.preventDefault(), true);

  selectBox.querySelector('.tools').addEventListener('click', (event) => {
    if (!fromUser(event)) return;
    const button = event.target?.closest?.('button[data-action]');
    if (!button || button.disabled || !selected.sectionId) return;
    send('action', { action: button.dataset.action, sectionId: selected.sectionId, blockId: selected.blockId });
  });
  insertLine.querySelector('button').addEventListener('click', (event) => {
    if (fromUser(event) && insertAt) send('insert', insertAt);
  });

  // ---- Fresh HTML from this origin --------------------------------------------
  // The editor shows that the preview is updating (in its top bar) from the
  // refresh it sends until the answer below; the page draws no progress of its own.
  const latest = new Map(); // what -> highest sequence requested

  async function fetchFresh(url, key, sequence) {
    latest.set(key, sequence);
    for (let attempt = 0; attempt < 8; attempt++) {
      if (latest.get(key) !== sequence) return null;
      const response = await fetch(url, { credentials: 'omit', cache: 'no-store' });
      const wait = retryDelay(response.status, attempt, response.headers.get('Retry-After'));
      if (wait >= 0 && attempt < 7) {
        await new Promise((r) => setTimeout(r, wait));
        continue;
      }
      if (latest.get(key) !== sequence) return null;
      return response;
    }
    return null;
  }

  const keepChrome = {
    onBeforeNodeDiscarded: (node) => node !== host,
    onBeforeElUpdated: (from, to) => !(from.isEqualNode && from.isEqualNode(to)),
  };

  async function refreshSection(sectionId, sequence) {
    try {
      const url = `${sectionURL}?section=${encodeURIComponent(sectionId)}&seq=${sequence}&path=${encodeURIComponent(pagePath())}`;
      const response = await fetchFresh(url, `section:${sectionId}`, sequence);
      if (!response) return;
      if (response.status === 404) return refreshPage(sequence);
      if (!response.ok) return send('error', { message: `Section render failed (${response.status})`, sectionId });
      const fresh = new DOMParser().parseFromString(await response.text(), 'text/html').body.firstElementChild;
      const current = sectionNode(sectionId);
      if (!fresh || !current) return refreshPage(sequence);
      morph(current, fresh, keepChrome);
      reloaded(sectionId);
      send('section-refreshed', { sectionId, sequence });
    } catch (err) {
      send('error', { message: 'Section refresh failed', sectionId });
    } finally {
      schedule();
    }
  }

  async function refreshPage(sequence) {
    if (refreshesByReload(document)) {
      // In place when the shell can; a reloaded page carries the latest overlay and says `ready` with its sequence.
      if (await refreshShellInPlace(window, window.location.href, sequenceParam, sequence)) {
        // The page now shows this overlay: a later `ready` (a route inside the shell) says so.
        config.sequence = Math.max(config.sequence || 0, sequence);
        send('page-refreshed', { sequence });
      } else window.location.reload();
      return;
    }
    try {
      const url = new URL(window.location.href);
      url.searchParams.set(sequenceParam, String(sequence));
      const response = await fetchFresh(url.toString(), 'page', sequence);
      if (!response) return;
      if (!response.ok) return send('error', { message: `Page render failed (${response.status})` });
      const doc = new DOMParser().parseFromString(await response.text(), 'text/html');
      morph(document.head, doc.head, keepChrome);
      morph(document.body, doc.body, keepChrome);
      for (const node of document.querySelectorAll('[data-merqa-section-id]')) reloaded(node.getAttribute('data-merqa-section-id'));
      send('page-refreshed', { sequence });
    } catch (err) {
      send('error', { message: 'Page refresh failed' });
    } finally {
      schedule();
    }
  }

  function scrollIntoView(sectionId, blockId) {
    const el = target(sectionId, blockId);
    if (!el || empty(el)) return;
    // Fixed and top-layer overlays are already in view wherever the page is scrolled.
    if (getComputedStyle(el).position === 'fixed' || el.matches('dialog[open]')) return;
    const r = el.getBoundingClientRect();
    const inset = topInset(el);
    if (r.top >= inset + 40 && r.bottom <= window.innerHeight - 20) return;
    // Near targets glide; far ones jump (a long animated scroll reads as the page moving on its own).
    const far = Math.abs(r.top) > window.innerHeight * 1.5;
    window.scrollTo({ top: Math.max(0, window.scrollY + r.top - inset - 48 * ui), behavior: far ? 'instant' : 'smooth' });
  }

  // ---- Messages from the editor ------------------------------------------------
  // Only through the port: messages posted on the window can come from any script in the page.
  port.onmessage = (event) => {
    const data = editorMessage(event.data, config.session);
    if (!data) return;
    if (refreshesByReload(document) && (data.type === 'select' || data.type === 'hover')) {
      if (!browsing || data.type === 'hover') shellMark(data.type === 'select' ? 'selected' : 'hovered', data.sectionId, data.blockId, data.scroll === true);
      return;
    }
    switch (data.type) {
      case 'labels':
        labels = { sections: data.sections || {}, blocks: data.blocks || {}, locked: data.locked || {} };
        schedule();
        break;
      case 'select':
        if (browsing) {
          // Shown again when editing resumes.
          selectedBeforeBrowse = { sectionId: data.sectionId || null, blockId: data.blockId || null };
          break;
        }
        setSelected({ sectionId: data.sectionId || null, blockId: data.blockId || null });
        if (data.scroll) scrollIntoView(selected.sectionId, selected.blockId);
        schedule();
        break;
      case 'hover':
        hovered = { sectionId: data.sectionId || null, blockId: data.blockId || null };
        if (data.scroll) scrollIntoView(hovered.sectionId, hovered.blockId);
        schedule();
        break;
      case 'viewport':
        // The editor scales the frame down; keep labels and toolbars readable.
        if (typeof data.scale === 'number' && data.scale > 0) {
          ui = Math.min(2.5, 1 / data.scale);
          root.querySelector('.layer').style.setProperty('--ui', String(ui));
        }
        if (data.mode === 'browse' || data.mode === 'edit') setBrowsing(data.mode === 'browse');
        // Phones and tablets show no scrollbar: the page gets the device's full width.
        // (CSSOM, not a style element: a theme's style-src policy cannot block it.)
        if (data.device === 'desktop' || data.device === 'tablet' || data.device === 'mobile') {
          if (data.device === 'desktop') document.documentElement.style.removeProperty('scrollbar-width');
          else document.documentElement.style.setProperty('scrollbar-width', 'none');
        }
        schedule();
        break;
      case 'ghost':
        ghostId = data.sectionId || null;
        if (ghostId && data.scroll) scrollIntoView(ghostId);
        schedule();
        break;
      case 'refresh-section':
        if (typeof data.sectionId === 'string' && Number.isInteger(data.sequence)) refreshSection(data.sectionId, data.sequence);
        break;
      case 'refresh-page':
        if (Number.isInteger(data.sequence)) refreshPage(data.sequence);
        break;
      case 'navigate':
        if (typeof data.path === 'string' && data.path.startsWith('/') && !data.path.startsWith('//') && !data.path.includes('\\')) {
          const target = new URL(data.path, window.location.origin);
          if (target.origin === window.location.origin) window.location.assign(scopeURL(data.path, window.location.href, prefix));
        }
        break;
    }
  };

  send('ready', { path: pagePath(), template: config.template, sequence: config.sequence });
  }
})();
