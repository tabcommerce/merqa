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
    const controller = catalog.controller({
      async load(url, signal) {
        root.setAttribute('aria-busy', 'true');
        try {
          const response = await fetch(url, { credentials: 'same-origin', signal: window.MerqaShopping.timeoutSignal(15000, signal) });
          if (!response.ok || new URL(response.url || url, location.href).origin !== location.origin) throw new Error('unavailable');
          return await response.text();
        } finally {
          root.removeAttribute('aria-busy');
        }
      },
      apply(html, url, { push, top }) {
        const next = new DOMParser().parseFromString(html, 'text/html').querySelector(`[data-catalog="${root.dataset.catalog}"]`);
        if (!next) { location.assign(url); return; }
        const focused = document.activeElement?.id;
        for (const part of root.querySelectorAll('[data-catalog-part]')) {
          const replacement = next.querySelector(`[data-catalog-part="${part.dataset.catalogPart}"]`);
          if (replacement) part.replaceChildren(...replacement.childNodes);
        }
        if (push) history.pushState({ catalog: true }, '', url);
        // The toolbar sits below the sticky header (scroll-margin in theme.css).
        if (top) root.querySelector('[data-catalog-part="bar"]')?.scrollIntoView({ block: 'start', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
        document.dispatchEvent(new CustomEvent('merqa:catalog:updated'));
        announce(root);
        if (focused) document.getElementById(focused)?.focus({ preventScroll: true });
        const status = root.querySelector('[data-catalog-status]');
        const count = root.querySelector('[data-catalog-count]');
        if (status && count) status.textContent = count.textContent.trim();
      },
      navigate(url) { location.assign(url); },
    });
    const refresh = (form, submitter) => {
      const data = submitter ? new FormData(form, submitter) : new FormData(form);
      const url = catalog.url(form.action, [...data.entries()]);
      if (url) controller.change(url);
    };
    let debounceTimer;
    root.addEventListener('input', (event) => {
      const wrap = event.target.closest('[data-price-range]');
      if (wrap) catalog.syncRange(wrap, event.target);
      const form = event.target.closest('[data-catalog-form]');
      if (!form || !event.target.matches('input[inputmode="decimal"]')) return;
      clearTimeout(debounceTimer);
      debounceTimer = setTimeout(() => refresh(form), 450);
    });
    root.addEventListener('change', (event) => {
      const wrap = event.target.closest('[data-price-range]');
      if (wrap) catalog.syncRange(wrap, event.target);
      const form = event.target.closest('[data-catalog-form]');
      if (!form || event.target.matches('[type="search"]')) return;
      clearTimeout(debounceTimer);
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
      if (url) controller.change(page ? `${url}${url.includes('?') ? '&' : '?'}page=${encodeURIComponent(page)}` : url, { top: Boolean(link.closest('.pagination')) });
    });
    window.addEventListener('popstate', () => controller.change(location.pathname + location.search, { push: false }));
  });

  // A product list with no collection chosen yet (a fresh store's home) shows the store's products from the
  // all-products listing instead of example cards, as soon as the store has any.
  const filled = new WeakSet();
  const fill = async (section) => {
    if (filled.has(section)) return;
    filled.add(section);
    const slots = [...section.querySelectorAll('[data-placeholder-card]')];
    const url = section.dataset.fillProducts;
    if (!slots.length || !url) return;
    try {
      const response = await fetch(url, { credentials: 'same-origin', signal: window.MerqaShopping.timeoutSignal(15000) });
      if (!response.ok || new URL(response.url || url, location.href).origin !== location.origin) return;
      const doc = new DOMParser().parseFromString(await response.text(), 'text/html');
      const cards = [...doc.querySelectorAll('[data-catalog] .pcard')].slice(0, slots.length);
      if (!cards.length) return;
      slots.forEach((slot, i) => {
        if (!cards[i]) { slot.remove(); return; }
        slot.replaceChildren(document.importNode(cards[i], true));
        slot.removeAttribute('data-placeholder-card');
      });
      announce(section);
    } catch { /* The example cards stay. */ }
  };
  const scan = (scope) => scope?.querySelectorAll?.('[data-fill-products]').forEach(fill);
  scan(document);
  document.addEventListener('merqa:section:load', (event) => scan(event.target));
})();
