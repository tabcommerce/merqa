// Collection and search filters. Without JavaScript the filter form is a
// plain GET form. With it, a change builds the same shareable URL, fetches
// that same-origin page and swaps in its results and facets; the newest
// request wins, and a failed update falls back to loading the page.
(() => {
  const catalog = {
    // The catalog URL for a form's entries: empty values and the page number
    // are dropped (a new filter starts again at page 1). Same origin only.
    url(action, entries) {
      let target;
      try { target = new URL(action, location.href); } catch { return null; }
      if (target.origin !== location.origin) return null;
      const params = new URLSearchParams();
      for (const [name, value] of entries) {
        const text = typeof value === 'string' ? value.trim() : '';
        if (!text || name === 'page') continue;
        params.append(name, text);
      }
      const query = params.toString();
      return target.pathname + (query ? `?${query}` : '');
    },
    // Keeps a range filter's slider and its two fields together. A thumb writes only its own field: the other
    // end may hold a typed value between two slider steps. A thumb at its end empties the field (no limit).
    syncRange(wrap, source) {
      const minBound = Number(wrap.dataset.min);
      const maxBound = Number(wrap.dataset.max);
      if (!Number.isFinite(minBound) || !Number.isFinite(maxBound) || maxBound <= minBound) return;
      const rMin = wrap.querySelector('[data-range-min]');
      const rMax = wrap.querySelector('[data-range-max]');
      const iMin = wrap.querySelector('[data-price-min]');
      const iMax = wrap.querySelector('[data-price-max]');
      if (!rMin || !rMax || !iMin || !iMax) return;
      const typed = (field, bound) => {
        const value = field.value.trim() === '' ? bound : Number(field.value);
        return Number.isFinite(value) ? Math.min(maxBound, Math.max(minBound, value)) : bound;
      };
      let lo = source === rMin ? Number(rMin.value) : typed(iMin, minBound);
      let hi = source === rMax ? Number(rMax.value) : typed(iMax, maxBound);
      if (source === rMin) {
        lo = Math.min(lo, hi);
        iMin.value = lo <= minBound ? '' : String(lo);
      } else if (source === rMax) {
        hi = Math.max(lo, hi);
        iMax.value = hi >= maxBound ? '' : String(hi);
      } else if (lo > hi) [lo, hi] = [hi, lo];
      rMin.value = String(lo);
      rMax.value = String(hi);
      const span = maxBound - minBound;
      wrap.style.setProperty('--from', `${((lo - minBound) / span) * 100}%`);
      wrap.style.setProperty('--to', `${((hi - minBound) / span) * 100}%`);
    },
    controller({ load, apply, navigate }) {
      let revision = 0;
      let abort;
      return {
        // Drops the request under way: its answer is never applied.
        cancel() {
          ++revision;
          abort?.abort();
        },
        // push: false re-renders a URL the browser already shows (back and forward), adding no history entry;
        // top: true (a page link) starts the new page at the top of the list.
        async change(url, { push = true, top = false } = {}) {
          const current = ++revision;
          abort?.abort();
          abort = new AbortController();
          try {
            const html = await load(url, abort.signal);
            if (current !== revision) return;
            apply(html, url, { push, top });
          } catch (error) {
            if (current !== revision || error?.name === 'AbortError') return;
            navigate(url);
          }
        },
      };
    },
  };
  window.MerqaCatalog = catalog;

  // New cards get their hearts and quick-add buttons from the merqa:content listeners (ui.js).
  const announce = (root) => document.dispatchEvent(new CustomEvent('merqa:content', { detail: { root } }));

  document.querySelectorAll('[data-catalog]').forEach((root) => {
    let debounceTimer;
    // The order just picked, until a page shows it: the filter forms still name the order they were rendered with.
    let sort;
    // A slider thumb is under the pointer (held); the answer that came for the page meanwhile (waiting).
    let held = false;
    let waiting;
    const show = (html, url, { push, top }) => {
      const next = new DOMParser().parseFromString(html, 'text/html').querySelector(`[data-catalog="${root.dataset.catalog}"]`);
      if (!next) { location.assign(url); return; }
      // The focused control is replaced with the rest. Its replacement takes the focus and, in a text field, the
      // caret or selection, so typing goes on where it was. The value is the fetched one, except a search word
      // typed since the last request sent it: that draft stays in its field until Enter sends it.
      const active = document.activeElement;
      const selection = typeof active?.selectionStart === 'number' ? [active.selectionStart, active.selectionEnd, active.selectionDirection] : null;
      const drafts = Array.from(root.querySelectorAll('[data-catalog-part] input[type="search"]'))
        .filter((field) => field.id && field.value !== field.defaultValue).map((field) => [field.id, field.value]);
      for (const part of root.querySelectorAll('[data-catalog-part]')) {
        const replacement = next.querySelector(`[data-catalog-part="${part.dataset.catalogPart}"]`);
        if (replacement) part.replaceChildren(...replacement.childNodes);
      }
      for (const [id, value] of drafts) {
        const field = document.getElementById(id);
        if (field) field.value = value;
      }
      // The forms on the page name its order now.
      sort = undefined;
      if (push) history.pushState({ catalog: true }, '', url);
      // The toolbar sits below the sticky header (scroll-margin in theme.css).
      if (top) root.querySelector('[data-catalog-part="bar"]')?.scrollIntoView({ block: 'start', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
      document.dispatchEvent(new CustomEvent('merqa:catalog:updated'));
      announce(root);
      const again = active?.id ? document.getElementById(active.id) : null;
      if (again && again !== active) {
        again.focus({ preventScroll: true });
        if (selection && typeof again.selectionStart === 'number') again.setSelectionRange(...selection);
      }
      const status = root.querySelector('[data-catalog-status]');
      const count = root.querySelector('[data-catalog-count]');
      if (status && count) status.textContent = count.textContent.trim();
    };
    const controller = catalog.controller({
      async load(url, signal) {
        // Any request (a filter, a page link, back or forward) replaces the one a typed price was waiting to send.
        clearTimeout(debounceTimer);
        waiting = undefined;
        root.setAttribute('aria-busy', 'true');
        try {
          const response = await fetch(url, { credentials: 'same-origin', signal: window.MerqaShopping.timeoutSignal(15000, signal) });
          if (!response.ok || new URL(response.url || url, location.href).origin !== location.origin) throw new Error('unavailable');
          return await response.text();
        } finally {
          // A dropped request leaves the busy state to whatever dropped it.
          if (!signal.aborted) root.removeAttribute('aria-busy');
        }
      },
      // Replacing a slider thumb under the pointer would end the drag: the answer waits for the release.
      apply(...answer) {
        if (held) waiting = answer;
        else show(...answer);
      },
      navigate(url) { location.assign(url); },
    });
    const refresh = (form, submitter) => {
      const data = submitter ? new FormData(form, submitter) : new FormData(form);
      let entries = [...data.entries()];
      // A price or a filter sent before the answer to a new order goes with that order, not with its form's.
      if (submitter?.name === 'sort_by') sort = submitter.value;
      else if (sort !== undefined) entries = [...entries.filter(([name]) => name !== 'sort_by'), ['sort_by', sort]];
      // A search word that is sent is no draft any more (show).
      for (const field of form.querySelectorAll('input[type="search"]')) field.defaultValue = field.value;
      const url = catalog.url(form.action, entries);
      if (url) controller.change(url);
    };
    root.addEventListener('input', (event) => {
      const wrap = event.target.closest('[data-price-range]');
      if (wrap) catalog.syncRange(wrap, event.target);
      const form = event.target.closest('[data-catalog-form]');
      if (!form || !event.target.matches('input[inputmode="decimal"]')) return;
      // An answer on its way would replace the field under the caret: the price is sent again once the typing pauses.
      controller.cancel();
      waiting = undefined;
      root.removeAttribute('aria-busy');
      clearTimeout(debounceTimer);
      debounceTimer = setTimeout(() => refresh(form), 450);
    });
    root.addEventListener('change', (event) => {
      const wrap = event.target.closest('[data-price-range]');
      if (wrap) catalog.syncRange(wrap, event.target);
      const form = event.target.closest('[data-catalog-form]');
      if (!form || event.target.matches('[type="search"]')) return;
      refresh(form);
    });
    root.addEventListener('submit', (event) => {
      const form = event.target.closest('[data-catalog-form]');
      if (!form) return;
      event.preventDefault();
      form.querySelectorAll('details[open]').forEach((d) => { d.open = false; });
      refresh(form, event.submitter);
    });
    root.addEventListener('click', (event) => {
      const link = event.target.closest('a[data-catalog-link]');
      if (!link || event.metaKey || event.ctrlKey || event.shiftKey) return;
      event.preventDefault();
      const url = catalog.url(link.href, [...new URL(link.href, location.href).searchParams.entries()].filter(([name]) => name !== 'page'));
      const page = new URL(link.href, location.href).searchParams.get('page');
      // A link names its own order, as back and forward do.
      sort = undefined;
      if (url) controller.change(page ? `${url}${url.includes('?') ? '&' : '?'}page=${encodeURIComponent(page)}` : url, { top: Boolean(link.closest('.pagination')) });
    });
    window.addEventListener('popstate', () => {
      sort = undefined;
      controller.change(location.pathname + location.search, { push: false });
    });
    root.addEventListener('pointerdown', (event) => {
      if (event.target.matches?.('input[type="range"]')) held = true;
    });
    // The thumb is let go. A change it made is reported in this same task and asks again (load forgets the answer
    // that waited); a thumb back where it started reports none, and the answer that waited is shown.
    const release = () => {
      if (held) setTimeout(() => {
        const answer = waiting;
        held = false;
        waiting = undefined;
        if (answer) show(...answer);
      });
    };
    window.addEventListener('pointerup', release);
    window.addEventListener('pointercancel', release);
  });

  // A product list with no collection chosen yet (a fresh store's home) shows the store's products from the
  // all-products listing instead of example cards, as soon as the store has any.
  const listing = async (url) => {
    const response = await fetch(url, { credentials: 'same-origin', signal: window.MerqaShopping.timeoutSignal(15000) });
    if (!response.ok || new URL(response.url || url, location.href).origin !== location.origin) return [];
    const doc = new DOMParser().parseFromString(await response.text(), 'text/html');
    return [...doc.querySelectorAll('[data-catalog] .pcard')];
  };
  const examples = (section) => [...section.querySelectorAll('[data-placeholder-card]')];
  const fill = async (section, listings) => {
    const url = section.dataset.fillProducts;
    if (!url || !examples(section).length) return;
    try {
      if (!listings.has(url)) listings.set(url, listing(url));
      const cards = await listings.get(url);
      // Read after the wait: only the example cards still in the section are replaced.
      const slots = examples(section);
      if (!cards.length || !slots.length) return;
      slots.forEach((slot, i) => {
        if (!cards[i]) { slot.remove(); return; }
        slot.replaceChildren(document.importNode(cards[i], true));
        slot.removeAttribute('data-placeholder-card');
      });
      announce(section);
    } catch { /* The example cards stay. */ }
  };
  // One fetch and parse serve every list of a scan. The editor merges a reloaded section into the page with its
  // example cards back: that scan reads the listing anew and fills the same section again.
  const scan = (scope) => {
    const listings = new Map();
    for (const section of scope?.querySelectorAll?.('[data-fill-products]') ?? []) fill(section, listings);
  };
  scan(document);
  document.addEventListener('merqa:section:load', (event) => scan(event.target));
})();
