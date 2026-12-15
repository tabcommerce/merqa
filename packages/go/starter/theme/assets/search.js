// Predictive search for every [data-predictive-search] form (the header's search drawer, the search page).
// ui.js loads it when a search field is first focused (pages where nobody searches never fetch it) and calls
// window.MerqaSearch(document) again for forms added later (an editor section reload). A query typed before it
// arrived runs at once. Without it the form still submits to the search page.
// Title runs for the typed words: split() with a capture group alternates plain (even) and matched (odd) runs.
const searchHighlight = (title, query) => {
  const words = String(query).trim().split(/\s+/).filter(Boolean).sort((a, b) => b.length - a.length).map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  return String(title).split(new RegExp(`(${words.join('|') || '$^'})`, 'iu')).map((text, i) => ({ text, hit: i % 2 === 1 })).filter((part) => part.text);
};

// Bounded suggestions use the same storefront origin and market as the page.
// Stale/aborted answers never replace a newer query; ordinary form submission works without JS.
window.MerqaSearch = (scope) => scope.querySelectorAll('[data-predictive-search]').forEach((form) => {
  if (form.dataset.searchReady !== undefined) return;
  form.dataset.searchReady = '';
  const input = form.querySelector('[data-search-input]');
  const list = form.querySelector('[data-search-suggestions]');
  const status = form.querySelector('[data-search-status]');
  if (!input || !list || !status) return;
  let timer, controller, revision = 0;
  // data-state drives what the drawer shows: idle (quick links), loading
  // (skeleton), results or empty. Menu links matching the query show as chips.
  const links = form.querySelector('[data-search-links]');
  const setState = (state) => { form.dataset.state = state; };
  const matchLinks = (query) => {
    if (!links?.querySelectorAll) return;
    const needle = query.toLowerCase();
    let shown = 0;
    links.querySelectorAll('li').forEach((item) => {
      const hit = needle.length >= 2 && (item.firstElementChild?.dataset.searchText || '').includes(needle) && shown < 6;
      item.hidden = !hit; if (hit) shown++;
    });
    links.hidden = shown === 0;
  };
  const clear = () => { list.replaceChildren(); list.hidden = true; status.textContent = ''; };
  form.addEventListener?.('reset', () => { ++revision; clearTimeout(timer); controller?.abort(); clear(); matchLinks(''); setState('idle'); setTimeout(() => input.focus?.(), 0); });
  input.addEventListener('input', () => {
    const current = ++revision;
    clearTimeout(timer); controller?.abort(); clear();
    const query = input.value.trim();
    matchLinks(query);
    if (query.length < 2 || query.length > 100) { setState('idle'); return; }
    setState('loading');
    timer = setTimeout(async () => {
      controller = new AbortController();
      const context = new URLSearchParams();
      if (document.body.dataset.market) context.set('market', document.body.dataset.market);
      if (document.body.dataset.locale) context.set('locale', document.body.dataset.locale);
      try {
        const response = await fetch(`/api/storefront/v1/products/query?${context}`, { method: 'POST', credentials: 'same-origin', signal: controller.signal,
          headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ search: query, prefix: true, per_page: 6 }) });
        if (!response.ok) throw new Error('search unavailable');
        const result = await response.json();
        if (current !== revision) return;
        const products = Array.isArray(result.data?.products) ? result.data.products.slice(0, 6) : [];
        products.forEach((product) => {
          if (typeof product.url !== 'string' || typeof product.title !== 'string') return;
          let url;
          try { url = new URL(product.url, location.href); } catch { return; }
          if (url.origin !== location.origin || !['http:', 'https:'].includes(url.protocol)) return;
          const item = document.createElement('li');
          const link = document.createElement('a');
          link.href = url.pathname + url.search + url.hash; link.textContent = product.title;
          if (document.createTextNode) link.replaceChildren(...searchHighlight(product.title, query).map(({ text, hit }) => { if (!hit) return document.createTextNode(text); const mark = document.createElement('mark'); mark.textContent = text; return mark; }));
          item.append(link);
          // The search drawer adds a thumbnail and price; the link stays the row's first child.
          if (form.dataset.richResults !== undefined) {
            const picture = Array.isArray(product.images) ? product.images[0] : null;
            let src;
            try { src = picture && new URL(picture.src, location.href); } catch { src = null; }
            if (src && ['https:', 'http:'].includes(src.protocol)) {
              const image = document.createElement('img');
              image.src = src.href; image.alt = ''; image.loading = 'lazy'; image.width = 80; image.height = 80;
              item.append(image);
            }
            if (Number.isInteger(product.price_min)) {
              const price = document.createElement('span');
              price.className = 'search-hit-price';
              // The price, then the same small lines as a product card (snippets/price.liquid), in the same order.
              const line = (fill) => { const small = document.createElement('small'); small.className = 'price-line'; fill(small); price.append(small); };
              try {
                const decimals = Number(form.dataset.currencyDecimals ?? 2);
                const money = minor => window.MerqaShopping.money(minor, form.dataset.currency || 'USD', decimals, document.documentElement?.lang);
                price.textContent = money(product.price_min);
                if (product.unit_price) line(node => { node.textContent = (product.unit_price.varies ? form.dataset.from+' ' : '')+money(product.unit_price.amount)+' / '+product.unit_price.reference; });
                if (Number.isInteger(product.lowest_prior_price)) line(node => { node.textContent = form.dataset.priorPrice+' '+money(product.lowest_prior_price); });
              } catch { price.textContent = ''; }
              if (product.tax_shipping_notice) line(node => window.MerqaPriceNotice(node, product.tax_shipping_notice));
              if (product.delivery_time) line(node => window.MerqaDeliveryTime(node, product.delivery_time));
              item.append(price);
            }
          }
          list.append(item);
        });
        list.hidden = list.children.length === 0;
        status.textContent = list.hidden ? form.dataset.labelNoResults : '';
        setState(list.hidden ? 'empty' : 'results');
      } catch (error) {
        if (current !== revision || error.name === 'AbortError') return;
        clear(); status.textContent = form.dataset.labelError; setState('empty');
      }
    }, 200);
  });
  input.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') { ++revision; clearTimeout(timer); controller?.abort(); clear(); setState('idle'); }
    if (event.key === 'ArrowDown' && !list.hidden) { event.preventDefault(); list.querySelector('a')?.focus(); }
  });
  // Arrows move through the results; up from the first returns to the field.
  list.addEventListener?.('keydown', (event) => {
    const results = [...list.querySelectorAll('a')], i = results.indexOf(document.activeElement), step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (!step || i < 0) return;
    event.preventDefault();
    (i + step < 0 ? input : results[Math.min(i + step, results.length - 1)]).focus();
  });
  if (input.value?.trim()) input.dispatchEvent?.(new Event('input'));
});
window.MerqaSearch(document);
