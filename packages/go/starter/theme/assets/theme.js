// Starter theme behavior: product gallery thumbnails and variant selection.
// No dependencies; everything degrades to the server-rendered page.
window.MerqaProduct = (product) => {
  if (!product) return;
  // Safe to run again on the same element (a featured product swapping to a sibling): earlier listeners go.
  product.merqaProductAbort?.abort();
  const controller = new AbortController(); product.merqaProductAbort = controller;
  const { signal } = controller;

  const json = (product.closest('[data-product-root]') || product.parentElement).querySelector('[data-product-json]');
  if (!json) return;
  let variants = [];
  try { variants = JSON.parse(json.textContent || '[]'); } catch { return; }
  try { window.MerqaCustomization?.render(product, JSON.parse(json.dataset.customizationFields || '[]')); } catch { return; }
  const button = product.querySelector('[data-add-to-cart]');
  const buyNow = product.querySelector('[data-buy-now]');
  const decimals = Number(json.dataset.currencyDecimals || 2);
  // Minor units, as the server printed them (MerqaShopping.money).
  const money = minor => window.MerqaShopping.money(minor, json.dataset.currency || 'USD', decimals, document.documentElement.lang);

  const showPurchaseOptions = variant => {
    const single = variant?.single_download === true;
    const amount = product.querySelector('[data-quantity]');
    if (single && amount) amount.value = '1';
    product.querySelectorAll('[data-qty], [data-qty-label]').forEach(el => { el.hidden = single; });
    product.querySelectorAll('[data-shipping-details]').forEach(el => { el.hidden = variant?.file_only === true; });
    window.MerqaQuantityPrices?.(product, single ? null : variant, money, 1);
  };
  showPurchaseOptions(variants.find(v=>String(v.id)===button?.dataset.variantId));
  // Options by position. A position without inputs (sibling products shown
  // as links) matches any value: every variant of this product shares it.
  const selected = () => {
    const options = [];
    product.querySelectorAll('[data-option-position]:checked').forEach((input) => { options[input.dataset.optionPosition - 1] = input.value; });
    return options;
  };

  // A sold-out refusal from the cart marks that variant unavailable and re-renders the form (button, stock line).
  // Ids compare as strings: the cart posts a number, the product JSON carries strings.
  product.addEventListener('merqa:sold-out', (event) => {
    const id = String(event.detail?.id ?? '');
    const variant = id && variants.find((v) => String(v.id) === id);
    if (!variant || variant.available === false) return;
    variant.available = false;
    product.dispatchEvent(new CustomEvent('change', { detail: { initialize: true } }));
  }, { signal });

  product.addEventListener('change', (event) => {
    if (!event.detail?.initialize && !event.target.matches('[data-option-position]')) return;
    // The chosen value shows next to its option name.
    const chosen = event.target.closest?.('fieldset')?.querySelector('[data-option-selected]');
    if (chosen) chosen.textContent = event.target.value;
    const options = selected();
    const variant = variants.find((v) => v.options.every((value, i) => value === '' || options[i] === undefined || value === options[i]));
    // Looked up now: a server refresh (MerqaVariantRegions) replaces the price region's contents.
    const price = product.querySelector('[data-product-price] [data-price]');
    const compare = product.querySelector('[data-product-price] [data-compare-price]');
    const priceBox = product.querySelector('[data-product-price]');
    const priceStyle = product.querySelector('[data-product-price] .price');
    showPurchaseOptions(variant);
    const url = new URL(window.location.href);
    const priced = variant?.price != null; // Without a price the line stays empty, as Liquid draws it; zero is a price.
    const onSale = priced && variant.compare_at_price > variant.price;
    product.querySelectorAll('[data-variant-sale-badge], [data-sale-only]').forEach(node => { node.hidden = !onSale; });
    if (!variant) {
      if (button) { button.disabled = true; button.dataset.available = 'false'; button.dataset.variantId = ''; button.textContent = button.dataset.labelUnavailable || button.dataset.labelSoldOut; }
      if (buyNow) { buyNow.disabled = true; buyNow.dataset.available = 'false'; buyNow.dataset.variantId = ''; }
      if (priceBox) priceBox.hidden = true;
      url.searchParams.delete('variant');
      if (!product.dataset?.quickProduct) window.history.replaceState({}, '', url);
      return;
    }
    if (priceBox) priceBox.hidden = false;
    if (price) price.textContent = !priced ? '' : money(variant.price) + (/\bproduct\b/.test(document.body?.dataset?.currencyCode) && json.dataset.currency ? ' ' + json.dataset.currency : '');
    // Unit price, prior price, tax and shipping note, delivery time, in place (the sticky bar copies the block: product.js).
    product.querySelectorAll('[data-product-price]').forEach(box => window.MerqaPriceLines?.(box, variant, money));
    if (compare) {
      compare.hidden = !onSale;
      (compare.querySelector?.('[data-compare-amount]') || compare).textContent = onSale ? money(variant.compare_at_price) : '';
    }
    if (priceStyle) priceStyle.classList.toggle('price--sale', onSale);
    // The gallery keeps the product's media; it moves to the variant's own image (product.js).
    product.dispatchEvent(new CustomEvent('merqa:variant', { detail: { variant } }));
    if (buyNow) {
      buyNow.disabled = !variant.available || Boolean(window.MerqaCart?.synthetic) || Boolean(window.MerqaCart?.state.needsRead);
      buyNow.dataset.available = String(variant.available);
      buyNow.dataset.variantId = variant.id;
    }
    if (button) {
      button.disabled = !variant.available || Boolean(window.MerqaCart?.synthetic) || Boolean(window.MerqaCart?.state.needsRead);
      button.dataset.available = String(variant.available);
      button.dataset.variantId = variant.id;
      button.textContent = variant.available ? button.dataset.labelAvailable : button.dataset.labelSoldOut;
    }
    url.searchParams.set('variant', variant.id);
    const main = product.dataset?.quickProduct ? null : product.closest('[data-product-root]');
    if (main?.hasAttribute('data-product-main')) {
      window.history.replaceState({}, '', url);
      // The page shows the in-page update at once; the server's rendering of this variant then settles it.
      if (event.detail?.initialize !== true) window.MerqaVariantRegions?.refresh(main, variant.id);
    }
  }, { signal });
};
document.querySelectorAll('[data-product]').forEach((product) => window.MerqaProduct(product));

// Section Rendering (packages/contracts/section-rendering.md): after a
// variant change the product page asks for its main section rendered for
// that variant (?variant=&section_id=) and takes the variant-dependent
// regions ([data-variant-region]: price, stock, quantity prices)
// from it, so their markup comes from Liquid rather than a JavaScript copy.
// Region containers stay (scripts hold them); their contents and hidden
// state are replaced. Only the latest choice applies; a failure or a 5 s
// timeout leaves the in-page update.
window.MerqaVariantRegions = (() => {
  const pending = new WeakMap();
  const url = (href, variantId, sectionId) => {
    const next = new URL(href);
    next.hash = '';
    next.searchParams.delete('sections');
    next.searchParams.set('variant', variantId);
    next.searchParams.set('section_id', sectionId);
    return next.toString();
  };
  const groups = (scope) => {
    const map = new Map();
    scope.querySelectorAll('[data-variant-region]').forEach((node) => {
      const name = node.dataset.variantRegion;
      map.set(name, [...(map.get(name) || []), node]);
    });
    return map;
  };
  const apply = (root, fresh) => {
    const next = groups(fresh);
    groups(root).forEach((nodes, name) => nodes.forEach((node, index) => {
      const source = next.get(name)?.[index];
      if (!source) return;
      node.replaceChildren(...[...source.childNodes].map((child) => document.importNode(child, true)));
      node.hidden = source.hidden;
    }));
  };
  const refresh = async (root, variantId) => {
    // Never throws: the in-page update already stands when this fails.
    const sectionId = root?.closest?.('[data-merqa-section-id]')?.dataset?.merqaSectionId;
    if (!sectionId) return false;
    pending.get(root)?.abort();
    const controller = new AbortController();
    pending.set(root, controller);
    const timer = setTimeout(() => controller.abort(), 5000);
    try {
      const response = await fetch(url(location.href, variantId, sectionId), { credentials: 'same-origin', signal: controller.signal });
      if (!response.ok) return false;
      const html = await response.text();
      if (pending.get(root) !== controller) return false;
      apply(root, new DOMParser().parseFromString(html, 'text/html'));
      return true;
    } catch {
      return false;
    } finally {
      clearTimeout(timer);
      if (pending.get(root) === controller) pending.delete(root);
    }
  };
  return { url, apply, refresh };
})();
document.addEventListener('merqa:content', (event) => (event.detail?.root || document).querySelectorAll('[data-product]').forEach((product) => window.MerqaProduct(product)));

// Product page: a sibling product (a combined listing's other value, shown as
// a link) replaces the page content, title and address in place, and focus
// stays on the chosen value. On any failure the link simply navigates.
document.addEventListener('click', async (event) => {
  const link = event.target.closest('[data-product-root][data-product-main] .pills > a.pill[href]');
  if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  const url = new URL(link.href, location.href);
  const main = document.getElementById('main');
  if (url.origin !== location.origin || !main) return;
  event.preventDefault();
  const root = link.closest('[data-product-root]');
  const value = link.title;
  root.setAttribute('aria-busy', 'true');
  try {
    const response = await fetch(url, { credentials: 'same-origin', signal: window.MerqaShopping?.timeoutSignal(15000) || AbortSignal.timeout(15000) });
    const final = new URL(response.url || url.href, location.href);
    if (!response.ok || final.origin !== location.origin) throw new Error('unavailable');
    const doc = new DOMParser().parseFromString(await response.text(), 'text/html');
    const next = doc.getElementById('main');
    if (!next?.querySelector('[data-product-root][data-product-main]')) throw new Error('unavailable');
    main.replaceChildren(...[...next.childNodes].map((node) => document.importNode(node, true)));
    if (doc.title) document.title = doc.title;
    const canonical = doc.querySelector('link[rel="canonical"]')?.getAttribute('href');
    if (canonical) document.querySelector('link[rel="canonical"]')?.setAttribute('href', canonical);
    window.history.replaceState(window.history.state, '', final.pathname + final.search + final.hash);
    window.MerqaUI?.contentReplaced(main);
    const chosen = [...main.querySelectorAll('[data-product-main] .pills > [aria-current="true"]')].find((pill) => pill.title === value);
    if (chosen) { chosen.tabIndex = -1; chosen.focus({ preventScroll: true }); }
  } catch {
    location.assign(url.href);
  } finally {
    root.removeAttribute('aria-busy');
  }
});

// Featured product: a sibling product (a combined listing's other colour)
// swaps in place instead of leaving the page. The sibling's product page
// supplies its data (quick-product-data) and its gallery, built by the same
// snippet; the swatches keep this section's own shape. On any failure the
// link simply navigates.
(() => {
  const safeLocalHref = (raw) => {
    if (typeof raw !== 'string') return null;
    try {
      const u = new URL(raw, location.href);
      if (u.origin !== location.origin || (u.protocol !== 'http:' && u.protocol !== 'https:')) return null;
      return u.pathname + u.search + u.hash;
    } catch { return null; }
  };
  const swap = (root, data, doc) => {
    const product = root.querySelector('[data-product]');
    const json = root.querySelector('[data-product-json]');
    const productHref = safeLocalHref(data?.url);
    if (!product || !json || !productHref || !Array.isArray(data?.variants) || !data.variants.length) throw new Error('unavailable');
    json.textContent = JSON.stringify(data.variants);
    root.querySelectorAll('[data-product-link]').forEach((link) => { link.href = productHref; if (link.matches('[data-product-title]')) link.textContent = data.title; });
    const gallery = root.querySelector('[data-gallery]');
    const source = doc.querySelector('[data-product-main] [data-gallery]');
    if (gallery && source) gallery.replaceChildren(...[...source.children].map((node) => document.importNode(node, true)));
    const rating = root.querySelector('[data-swap="rating"]');
    const summary = doc.querySelector('[data-product-main] [data-review-summary]');
    if (rating) rating.replaceChildren(...(summary && !summary.hidden ? [...summary.childNodes].map((node) => document.importNode(node, true)) : []));
    // Sibling values: the chosen one becomes current, the previous one a link.
    product.querySelectorAll('fieldset.options').forEach((field, index) => {
      const option = data.options?.[index];
      if (!option) return;
      const chosen = field.querySelector('[data-option-selected]'); if (chosen) chosen.textContent = option.selected_value || '';
      field.querySelectorAll('.pills > a.pill, .pills > span.pill').forEach((pill) => {
        const value = option.values?.find((v) => (v?.name ?? v) === pill.title);
        const valueHref = value && typeof value === 'object' ? safeLocalHref(value.product_url) : null;
        if (!valueHref) return;
        const next = document.createElement(value.selected ? 'span' : 'a');
        next.className = pill.className; next.title = pill.title;
        if (value.selected) next.setAttribute('aria-current', 'true'); else next.href = valueHref;
        if (value.available === false) next.dataset.unavailable = '';
        next.append(...pill.childNodes);
        pill.replaceWith(next);
      });
    });
    window.MerqaProduct(product);
    product.dispatchEvent(new CustomEvent('change', { detail: { initialize: true } }));
    window.MerqaProductViews?.(root);
  };
  document.addEventListener('click', async (event) => {
    const link = event.target.closest('[data-product-root]:not([data-product-main]) .pills > a.pill[href]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    const url = new URL(link.href, location.href);
    if (url.origin !== location.origin) return;
    const root = link.closest('[data-product-root]');
    event.preventDefault();
    root.setAttribute('aria-busy', 'true');
    try {
      const response = await fetch(url, { credentials: 'same-origin', signal: window.MerqaShopping?.timeoutSignal(15000) || AbortSignal.timeout(15000) });
      const final = new URL(response.url || url.href, location.href);
      if (!response.ok || final.origin !== location.origin) throw new Error('unavailable');
      const doc = new DOMParser().parseFromString(await response.text(), 'text/html');
      swap(root, JSON.parse(doc.querySelector('[data-quick-product-json]')?.textContent || 'null'), doc);
    } catch {
      location.assign(url.href);
    } finally {
      root.removeAttribute('aria-busy');
    }
  });
})();

// Wishlist (customer-account-pages.md "Wishlist"): a guest's list lives in
// this browser; signed in, the store keeps it in the customer's account and
// the browser's list is merged in once. Hearts stay hidden until the list is
// known, so none shows without this script.
//
// Pages without wishlist controls never ask; others reuse the store's answer
// for two minutes in sessionStorage, except the wishlist page itself.
(() => {
  // Preview never reads a real customer's list or mutates browser storage.
  if (window.__MERQA_PREVIEW__) return;
  const KEY = 'merqa:wishlist';
  const LIMIT = 50;
  const page = document.querySelector('[data-wishlist-page]');
  let signedIn = false;
  let busy = false;
  let ids = [];
  let ready = false;
  const READ = 'merqa:wishlist:read';
  const READ_MS = 120000;
  const session = () => {
    const mode = window.MerqaConsent?.get().mode || document.querySelector('meta[name="merqa-consent"]')?.content;
    if (mode === 'required') return null;
    try { return window.sessionStorage || null; } catch { return null; }
  };
  const remember = (signed, list) => {
    try { session()?.setItem(READ, JSON.stringify({ until: Date.now() + READ_MS, signed_in: signed, product_ids: signed ? list : [] })); } catch { /* storage is optional */ }
  };
  const forget = () => { try { session()?.removeItem(READ); } catch { /* storage is optional */ } };
  const shown = () => Boolean(page) || ['[data-wishlist-toggle]', '[data-wishlist-count]', '[data-wishlist-link]'].some((selector) => document.querySelectorAll(selector).length > 0);
  let started = false;
  // Content swapped in later (merqa:content) gets the same toggle state, and
  // may bring the first wishlist control of the page.
  document.addEventListener('merqa:content', () => { if (ready) render(); else if (!started && shown()) start(); });

  const stored = () => {
    try {
      const list = JSON.parse(localStorage.getItem(KEY) || '[]');
      return Array.isArray(list) ? [...new Set(list.filter((id) => Number.isInteger(id) && id > 0))].slice(0, LIMIT) : [];
    } catch { return []; }
  };
  const store = (list) => {
    try { if (list.length) localStorage.setItem(KEY, JSON.stringify(list)); else localStorage.removeItem(KEY); } catch { /* private mode */ }
  };
  const call = async (method, path = '', body) => {
    try {
      const response = await fetch(`/api/storefront/v1/wishlist${path}`, {
        method, credentials: 'same-origin',
        headers: method === 'GET' ? {} : { 'Content-Type': 'application/json' },
        body: body ? JSON.stringify(body) : undefined,
      });
      const json = await response.json().catch(() => ({}));
      return { ok: response.ok, status: response.status, data: json.data };
    } catch { return { ok: false, status: 0 }; }
  };

  const read = async () => {
    if (!page) {
      try {
        const saved = JSON.parse(session()?.getItem(READ) || 'null');
        if (saved && saved.until > Date.now() && Array.isArray(saved.product_ids)) return { ok: true, status: 200, data: saved };
      } catch { /* a damaged entry is read again */ }
    }
    const answer = await call('GET');
    if (answer.ok && answer.data) remember(Boolean(answer.data.signed_in), answer.data.product_ids || []);
    return answer;
  };

  // What happened to a save, shown and read out.
  const status = document.createElement('p');
  status.className = 'visually-hidden';
  status.setAttribute('role', 'status');
  document.body.append(status);
  let shownFor = 0;
  const say = (text, link) => {
    status.textContent = text;
    if (link) status.append(link);
    status.className = text ? 'notice floating-notice' : 'visually-hidden';
    if (text && !link) status.dataset.tone = 'error'; else delete status.dataset.tone;
    clearTimeout(shownFor);
    if (text) shownFor = setTimeout(() => say(''), 6000);
  };

  // A guest's page shows the products the address names.
  const guestPage = () => location.pathname + query();
  const query = () => (ids.length ? `?products=${ids.join(',')}` : '');
  const listUrl = (href) => new URL(href, location.href).pathname + (signedIn ? '' : query());
  const sayStored = (button) => {
    if (page || !button.dataset.labelSaved) return;
    const link = document.createElement('a');
    link.href = listUrl(button.dataset.wishlistUrl);
    link.textContent = `${button.dataset.labelView} (${ids.length})`;
    say(button.dataset.labelSaved, link);
  };

  const render = () => {
    const saved = new Set(ids);
    document.querySelectorAll('[data-wishlist-toggle]').forEach((button) => {
      button.hidden = false;
      button.setAttribute('aria-pressed', String(saved.has(Number(button.dataset.productId))));
    });
    document.querySelectorAll('[data-wishlist-count]').forEach((count) => {
      count.textContent = String(ids.length);
      count.hidden = ids.length === 0;
    });
    document.querySelectorAll('[data-wishlist-link]').forEach((link) => {
      link.href = listUrl(link.href);
    });
    if (page) {
      page.querySelectorAll('[data-wishlist-item]').forEach((item) => { item.hidden = !saved.has(Number(item.dataset.wishlistItem)); });
      const empty = page.querySelector('[data-wishlist-empty]');
      if (empty) empty.hidden = page.querySelectorAll('[data-wishlist-item]:not([hidden])').length > 0;
      if (!signedIn) history.replaceState(history.state, '', guestPage());
    }
  };

  const toggle = async (button) => {
    if (busy) return;
    say('');
    const id = Number(button.dataset.productId);
    const adding = !ids.includes(id);
    if (adding && ids.length >= LIMIT) { say(button.dataset.labelFull); return; }
    if (signedIn) {
      busy = true;
      document.querySelectorAll('[data-wishlist-toggle]').forEach((control) => { control.disabled = true; });
      const answer = adding ? await call('POST', '/items', { product_ids: [id] }) : await call('DELETE', `/items/${id}`);
      busy = false;
      document.querySelectorAll('[data-wishlist-toggle]').forEach((control) => { control.disabled = false; });
      if (answer.ok) {
        ids = answer.data.product_ids;
        remember(true, ids);
        render();
        if (adding && ids.includes(id)) sayStored(button);
        else if (adding && answer.data.full) say(button.dataset.labelFull);
        return;
      }
      if (answer.status !== 401) { say(button.dataset.labelError); return; }
      // Signed out elsewhere: this browser keeps the list from now on.
      signedIn = false;
      forget();
      ids = stored();
      if (adding === ids.includes(id)) { render(); return; }
    }
    ids = adding ? [id, ...ids] : ids.filter((saved) => saved !== id);
    store(ids);
    render();
    if (adding) sayStored(button);
  };

  document.addEventListener('click', (event) => {
    const button = event.target.closest('[data-wishlist-toggle]');
    if (!button) return;
    event.preventDefault();
    toggle(button);
  });

  const start = async () => {
    started = true;
    const answer = await read();
    // An unavailable account API is not evidence that the shopper is a guest.
    if (!answer.ok) return;
    signedIn = Boolean(answer.ok && answer.data && answer.data.signed_in);
    if (!signedIn) {
      ids = stored();
      const wanted = new URLSearchParams(location.search).get('products') || '';
      if (page && wanted !== ids.join(',')) { location.replace(guestPage()); return; }
      // The fresh guest page holds published products only: drop the other IDs, they would still take slots.
      if (page && page.querySelector('[data-wishlist-guest]')) {
        const available = new Set(Array.from(page.querySelectorAll('[data-wishlist-item]'), (item) => Number(item.dataset.wishlistItem)));
        ids = ids.filter((id) => available.has(id));
        store(ids);
      }
      ready = true;
      render();
      return;
    }
    ids = answer.data.product_ids;
    const guest = stored();
    if (guest.length) {
      // Signed in with a list from browsing as a guest: merge it in once (newest first, in front).
      const merged = await call('POST', '/items', { product_ids: guest });
      if (merged.ok) {
        store([]);
        const changed = merged.data.product_ids.join(',') !== ids.join(',');
        ids = merged.data.product_ids;
        remember(true, ids);
        if (page && changed) { location.reload(); return; }
      }
    }
    ready = true;
    render();
  };
  if (shown()) start();
})();

