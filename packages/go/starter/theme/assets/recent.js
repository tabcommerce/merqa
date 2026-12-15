// Recently viewed products: this browser keeps at most 12 same-origin
// product paths (no product data); the section fetches each product page
// fresh when it nears the screen, so prices and availability are current.
(() => {
  const KEY = 'merqa:recent';
  const LIMIT = 12;
  const prefix = (document.body?.dataset.cartUrl || '/cart').replace(/\/cart$/, '');
  const clean = (value) => {
    if (typeof value !== 'string') return null;
    let url;
    try { url = new URL(value, location.origin); } catch { return null; }
    if (url.origin !== location.origin || !['http:', 'https:'].includes(url.protocol)) return null;
    const product = url.pathname.match(/\/products\/[^/]+$/);
    return product ? prefix + product[0] : null;
  };
  const allowed = () => { const s = window.MerqaConsent?.get(); return s ? s.marketing : document.querySelector?.('meta[name="merqa-consent"]')?.content !== 'required'; };
  const read = () => {
    if (!allowed()) return [];
    try {
      const list = JSON.parse(localStorage.getItem(KEY) || '[]');
      return Array.isArray(list) ? [...new Set(list.map(clean).filter(Boolean))].slice(0, LIMIT) : [];
    } catch { return []; }
  };
  const recent = {
    list(exclude) {
      const skip = exclude ? clean(exclude) : null;
      return read().filter((path) => path !== skip);
    },
    record(value) {
      const path = clean(value);
      if (!path || !allowed()) return;
      const list = [path, ...read().filter((item) => item !== path)].slice(0, LIMIT);
      try { localStorage.setItem(KEY, JSON.stringify(list)); } catch { /* private mode */ }
    },
  };
  window.MerqaRecent = recent;
  if (window.__MERQA_PREVIEW__) return;

  let here = null;
  const recordFrom = (scope) => {
    const current = scope.querySelector('[data-recent-record]');
    if (current) { try { here = JSON.parse(current.textContent); recent.record(here); } catch { /* malformed */ } }
  };
  recordFrom(document);

  const money = (cents, currency, decimals) => window.MerqaShopping.money(cents, currency, decimals, document.documentElement.lang);
  const card = (product, path) => {
    const item = document.createElement('li');
    const article = document.createElement('article'); article.className = 'pcard';
    const media = document.createElement('div'); media.className = 'media pcard-media';
    const src = product.featured_image?.src;
    let safe = null;
    try { safe = src && new URL(src, location.href); } catch { safe = null; }
    if (safe && ['http:', 'https:'].includes(safe.protocol)) {
      const img = document.createElement('img'); img.src = safe.href; img.alt = product.featured_image.alt || product.title; img.loading = 'lazy'; media.append(img);
    }
    const body = document.createElement('div'); body.className = 'pcard-body';
    const link = document.createElement('a'); link.className = 'pcard-title'; link.href = path; link.textContent = product.title;
    const prices = (product.variants || []).map((v) => v.price).filter(Number.isFinite);
    const price = document.createElement('span'); price.className = 'price';
    if (prices.length) price.textContent = money(Math.min(...prices), product.currency, Number(product.currency_decimals ?? 2));
    body.append(link, price); article.append(media, body); item.append(article);
    return item;
  };
  // A section fetches its product pages only when it comes near the screen. The
  // watched element is never hidden (a hidden one never intersects); the
  // content inside it stays hidden until there are products to show.
  let watcher = null;
  const fill = (scope) => scope.querySelectorAll('[data-recently-viewed]').forEach((section) => {
    if (typeof IntersectionObserver !== 'function') { load(section); return; }
    watcher ||= new IntersectionObserver((entries, observer) => entries.forEach((entry) => {
      if (!entry.isIntersecting) return;
      observer.unobserve(entry.target);
      load(entry.target);
    }), { rootMargin: '400px 0px' });
    watcher.observe(section);
  });
  const load = async (section) => {
    const list = section.querySelector('[data-recent-list]');
    const limit = Number(section.dataset.limit) || 4;
    const paths = recent.list(here).slice(0, limit);
    if (!list || !paths.length) return;
    const products = await Promise.all(paths.map(async (path) => {
      try {
        const response = await fetch(path, { credentials: 'same-origin', signal: window.MerqaShopping?.timeoutSignal(10000) || AbortSignal.timeout(10000) });
        if (!response.ok || new URL(response.url || path, location.href).origin !== location.origin) return null;
        const doc = new DOMParser().parseFromString(await response.text(), 'text/html');
        const data = JSON.parse(doc.querySelector('[data-quick-product-json]')?.textContent || 'null');
        return data && typeof data.title === 'string' ? card(data, path) : null;
      } catch { return null; }
    }));
    const cards = products.filter(Boolean);
    if (!cards.length || !allowed()) return;
    list.replaceChildren(...cards);
    const content = section.querySelector('[data-recent-content]');
    if (content) content.hidden = false;
  };
  fill(document);
  document.addEventListener('merqa:consent-change', () => {
    if (allowed()) { recordFrom(document); fill(document); }
    else document.querySelectorAll('[data-recent-content]').forEach(node => { node.hidden = true; });
  });
  // A sibling product swapped in (merqa:content) is a product view of its own.
  document.addEventListener('merqa:content', (event) => { const scope = event.detail?.root || document; recordFrom(scope); fill(scope); });
})();
