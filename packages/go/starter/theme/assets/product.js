// Product views, per product area ([data-product-root]: the product page's
// main section, a featured product): gallery thumbnails and zoom, stock for
// the chosen variant, and (product page only) the sticky add-to-cart bar. Variant selection itself stays in theme.js (MerqaProduct);
// this module only follows the state it publishes on the add-to-cart button.
// window.MerqaProductViews(root) runs again after a root's content is swapped.
// Loaded on demand by ui.js.
const live = new Set();
// The server prices each quantity break. Until it finds a plan for this
// exact SKU the ordinary buttons work unchanged, including without JS.
function purchaseOptions(root, product, add, variants, signal) {
  const box = product?.querySelector('[data-purchase-options]');
  if (!box || !add || !root.hasAttribute('data-product-main') || window.__MERQA_PREVIEW__) return;
  const json = root.querySelector('[data-product-json]');
  if (!json || product.querySelector('[data-line-property], [data-customization-key]') ||
      !['', 'null', '[]'].includes(json.dataset.customizationFields || '')) return;
  const id = box.dataset.purchaseOptions;
  const query = new URLSearchParams({ product_id: id });
  for (const key of ['market', 'locale']) if (document.body.dataset[key]) query.set(key, document.body.dataset[key]);
  const quantity = product.querySelector('[data-quantity]');
  const review = product.querySelector('[data-plan-checkout]');
  const once = box.querySelector('[value="once"]');
  const repeat = box.querySelector('[value="repeat"]');
  once.name = repeat.name = 'purchase-' + id;
  const details = box.querySelector('.purchase-details');
  const group = box.querySelector('[data-plan-group]');
  const pills = box.querySelector('[data-plan]');
  const field = 'plan-' + id;
  const lang = document.documentElement.lang || 'en';
  const money = value => window.MerqaShopping.money(value, json.dataset.currency, Number(json.dataset.currencyDecimals || 2), lang);
  // A saving is what the customer pays less than buying once at this quantity, in whole percent rounded down.
  // discount_bps is the plan's rate off the list price, which a sale can already beat: it is never shown.
  // The locale places the sign (Arabic keeps it with the number); only the hyphen becomes a minus.
  const percent = new Intl.NumberFormat(lang, { style: 'percent', maximumFractionDigits: 0, signDisplay: 'exceptZero' });
  const saved = p => Number.isSafeInteger(p.one_time_unit) && p.one_time_unit > 0 ? Math.max(0, Math.floor((p.one_time_unit - p.unit) * 100 / p.one_time_unit)) : 0;
  const saving = p => saved(p) ? percent.format(-saved(p) / 100).replace('-', '−') : '';
  // Read aloud, that short label is "minus five percent". Screen readers get checkout's sentence instead, the label is hidden from them.
  const plain = new Intl.NumberFormat(lang, { style: 'percent', maximumFractionDigits: 0 });
  const spoken = p => saved(p) ? box.dataset.saving.replace('{percent}', plain.format(saved(p) / 100)) : '';
  const interval = p => box.dataset.interval.replace('[weeks]', p.weeks);
  const notes = new Map();
  let sku, quoted, picked, timer, request, plans = [], choices = [];
  const update = () => {
    const plan = choices.find(p => p.id === picked);
    const active = Boolean(plan && repeat.checked);
    root.toggleAttribute('data-recurring', active);
    details.hidden = review.hidden = !active;
    if (!plan) return;
    review.disabled = quoted !== Number(quantity.value) || add.disabled;
    box.querySelector('[data-plan-price]').textContent = review.disabled ? '—' : money(plan.unit);
    const badge = box.querySelector('[data-plan-saving]');
    badge.hidden = review.disabled || !saved(plan);
    badge.textContent = saving(plan);
    box.querySelector('[data-plan-saving-text]').textContent = badge.hidden ? '' : spoken(plan);
    // The choice names its frequency unless the frequency pills below already show it.
    const named = box.querySelector('[data-plan-interval]');
    named.hidden = active && choices.length > 1;
    named.textContent = interval(plan);
    box.querySelector('[data-plan-total]').textContent = review.disabled ? '—'
      : quoted > 1 ? quoted + ' × ' + money(plan.unit) + ' = ' + money(plan.subtotal) : money(plan.subtotal);
    const due = new Date();
    due.setDate(due.getDate() + 7 * plan.weeks);
    box.querySelector('[data-plan-date]').textContent = due.toLocaleDateString(lang, { dateStyle: 'medium' });
  };
  const sync = (refresh = false) => {
    const current = add.dataset.available === 'true' ? add.dataset.variantId : '';
    if (sku === current && !refresh) { update(); return; }
    const kept = sku === current && repeat.checked && picked;
    sku = current;
    const variant = variants.find(v => String(v.id) === sku);
    choices = variant?.price > 0 ? plans.filter(p => String(p.product_id) === id &&
      String(p.variant_id || p.product_id) === sku && p.currency === json.dataset.currency) : [];
    box.hidden = !choices.length;
    if (choices.some(p => p.id === kept)) picked = kept;
    else { picked = choices[0]?.id; once.checked = true; }
    // One frequency needs no choice. Several that save the same name it once, so only differing ones name theirs.
    group.hidden = choices.length < 2;
    const varied = new Set(choices.map(saved)).size > 1;
    // A new quote for the same choices keeps the pills, and the focus on them. Only their savings are rewritten.
    const labels = choices.map(p => [p.id, p.weeks].join(':')).join();
    if (pills.dataset.labels === labels) {
      pills.querySelectorAll('input').forEach(input => { input.checked = input.value === picked; });
    } else {
      notes.clear();
      pills.replaceChildren(...choices.map(p => {
        const pill = document.createElement('label');
        const input = document.createElement('input');
        const text = document.createElement('span');
        const off = document.createElement('small');
        const said = document.createElement('span');
        pill.className = 'pill';
        off.setAttribute('aria-hidden', 'true');
        said.className = 'visually-hidden';
        Object.assign(input, { type: 'radio', name: field, value: p.id, checked: p.id === picked });
        text.textContent = interval(p);
        text.append(' ', off, ' ', said);
        notes.set(p.id, [off, said]);
        pill.append(input, text);
        return pill;
      }));
    }
    for (const p of choices) {
      const [off, said] = notes.get(p.id);
      off.textContent = varied ? saving(p) : '';
      off.hidden = !off.textContent;
      said.textContent = varied ? spoken(p) : '';
    }
    pills.dataset.labels = labels;
    // The one-time price is the one the saving is measured against: the store's price for this quantity when it sends one.
    if (choices.length) box.querySelector('[data-once-price]').textContent = money(choices[0].one_time_unit > 0 ? choices[0].one_time_unit : variant.price);
    update();
  };
  const load = async () => {
    const count = Number(quantity.value);
    if (quoted === count || !Number.isInteger(count) || count < 1 || count > 999) return;
    const controller = new AbortController();
    request = controller;
    query.set('quantity', count);
    let fresh;
    try {
      const res = await fetch('/api/storefront/v1/purchase-plans?' + query, { signal: controller.signal });
      fresh = res.ok && (await res.json()).data.plans;
    } catch { /* Handled below: an unavailable offer never blocks ordinary purchasing. */ }
    if (controller.signal.aborted) return;
    // Without a quote for this quantity the offer is withdrawn, so no disabled button stands in the way of buying once.
    plans = Array.isArray(fresh) ? fresh : [];
    quoted = Array.isArray(fresh) ? count : undefined;
    sync(true);
  };
  const observer = new MutationObserver(() => sync());
  observer.observe(add, { attributes: true, attributeFilter: ['data-available', 'data-variant-id', 'disabled'] });
  signal.addEventListener('abort', () => {
    clearTimeout(timer);
    request?.abort();
    observer.disconnect();
    root.removeAttribute('data-recurring');
    box.hidden = review.hidden = true;
  }, { once: true });
  box.addEventListener('change', (event) => {
    if (event.target?.name === field) picked = event.target.value;
    update();
  }, { signal });
  quantity.addEventListener('input', () => {
    update();
    clearTimeout(timer);
    request?.abort();
    timer = setTimeout(load, 200);
  }, { signal });
  review.addEventListener('click', () => {
    sync();
    if (review.hidden || review.disabled || !quantity.reportValidity()) return;
    const url = new URL(box.dataset.checkout, location.origin);
    url.searchParams.set('purchase_plan', picked);
    url.searchParams.set('product_id', id);
    url.searchParams.set('quantity', quantity.value);
    location.assign(url);
  }, { signal });
  load();
}

function views(root) {
  // Content swapped out (merqa:content) takes its window listeners with it.
  live.forEach((other) => { if (!other.isConnected) { other.merqaViewsAbort?.abort(); live.delete(other); } });
  live.add(root);
  root.merqaViewsAbort?.abort();
  const controller = new AbortController(); root.merqaViewsAbort = controller;
  const { signal } = controller;
  const gallery = root.querySelector('[data-gallery]');
  const product = root.querySelector('[data-product]');
  const addButton = product?.querySelector('[data-add-to-cart]');
  // SKU blocks follow the chosen variant at once (the product page's region refresh then settles them);
  // a variant without its own SKU shows the product's.
  product?.addEventListener('merqa:variant', (event) => {
    product.querySelectorAll('[data-product-sku]').forEach((node) => {
      const sku = event.detail?.variant?.sku || node.dataset.productSku || '';
      const value = node.querySelector('[data-sku-value]');
      if (value) value.textContent = sku;
      node.hidden = !sku;
    });
  }, { signal });

  // ---------- gallery ----------
  if (gallery) {
    const carousel = gallery.querySelector('merqa-carousel');
    const thumbs = [...gallery.querySelectorAll('[data-gallery-thumb]')];
    const show = (index) => {
      customElements.whenDefined('merqa-carousel').then(() => carousel?.go?.(index));
      thumbs.forEach((thumb, i) => thumb.setAttribute('aria-current', String(i === index)));
    };
    thumbs.forEach((thumb) => thumb.addEventListener('click', () => show(Number(thumb.dataset.galleryThumb)), { signal }));
    carousel?.querySelector('.carousel-track')?.addEventListener('scroll', () => {
      const current = carousel.index;
      if (Number.isInteger(current)) thumbs.forEach((thumb, i) => thumb.setAttribute('aria-current', String(i === current)));
    }, { passive: true, signal });
    // A new variant moves the gallery to its own image (theme.js sends merqa:variant); a variant without one leaves it.
    // A swiping gallery slides there; a grid (all images at once) scrolls the image into view only if it is out of sight.
    product?.addEventListener('merqa:variant', (event) => {
      const id = event.detail?.variant?.featured_media?.id;
      if (id == null) return;
      const items = [...gallery.querySelectorAll('.gallery-track > [data-media-id]')];
      const index = items.findIndex((item) => item.dataset.mediaId === String(id));
      if (index < 0) return;
      const track = carousel?.querySelector('.carousel-track');
      if (track && track.scrollWidth > track.clientWidth + 1) { show(index); return; }
      thumbs.forEach((thumb, i) => thumb.setAttribute('aria-current', String(i === index)));
      items[index].scrollIntoView({ block: 'nearest', behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
    }, { signal });
    const zoom = gallery.dataset.zoomDialog ? document.getElementById(gallery.dataset.zoomDialog) : null;
    const track = zoom?.querySelector('[data-zoom-track]');
    gallery.addEventListener('click', (event) => {
      const item = event.target.closest('[data-zoom-index]');
      if (!item || !zoom || !track) return;
      window.MerqaUI?.openDialog(zoom, item);
      const slide = track.children[Number(item.dataset.zoomIndex)];
      requestAnimationFrame(() => slide?.scrollIntoView({ block: 'nearest', inline: 'start' }));
      track.focus({ preventScroll: true });
    }, { signal });
    // Zoom: arrows, a counter and the arrow keys move between images.
    const prev = zoom?.querySelector('[data-zoom-prev]');
    const next = zoom?.querySelector('[data-zoom-next]');
    const count = zoom?.querySelector('[data-zoom-count]');
    const zoomIndex = () => Math.round(Math.abs(track.scrollLeft) / Math.max(1, track.clientWidth));
    const syncZoom = () => {
      if (!track) return;
      const index = zoomIndex(), total = track.children.length;
      if (count) count.textContent = `${index + 1} / ${total}`;
      if (prev) prev.disabled = index <= 0;
      if (next) next.disabled = index >= total - 1;
    };
    const step = (direction) => {
      if (!track) return;
      const rtl = getComputedStyle(track).direction === 'rtl';
      track.scrollBy({ left: direction * (rtl ? -1 : 1) * track.clientWidth, behavior: 'smooth' });
    };
    prev?.addEventListener('click', () => step(-1), { signal });
    next?.addEventListener('click', () => step(1), { signal });
    track?.addEventListener('scroll', syncZoom, { passive: true, signal });
    zoom?.addEventListener('toggle', () => requestAnimationFrame(syncZoom), { signal });
    zoom?.addEventListener('keydown', (event) => {
      if (!track || !['ArrowLeft', 'ArrowRight'].includes(event.key)) return;
      const rtl = getComputedStyle(track).direction === 'rtl';
      step((event.key === 'ArrowRight' ? 1 : -1) * (rtl ? -1 : 1));
      event.preventDefault();
    }, { signal });
  }

  // ---------- variant-dependent status: stock ----------
  const variants = (() => {
    try { return JSON.parse(root.querySelector('[data-product-json]')?.textContent || '[]'); } catch { return []; }
  })();
  purchaseOptions(root, product, addButton, variants, signal);
  const inventory = product?.querySelector('[data-inventory]');

  // ---------- sticky add-to-cart bar (the product page's main section only) ----------
  const bar = root.hasAttribute('data-product-main') ? document.querySelector('[data-sticky-buy]') : null;
  const stickyButton = bar?.querySelector('[data-sticky-add]');
  const stickyPrice = bar?.querySelector('[data-sticky-price]');
  const syncSticky = () => {
    if (!bar || !addButton) return;
    stickyButton.disabled = addButton.disabled;
    if (addButton.getAttribute('aria-busy') === 'true') stickyButton.setAttribute('aria-busy', 'true'); else stickyButton.removeAttribute('aria-busy');
    stickyButton.textContent = addButton.textContent.trim();
    // The bar shows the same price markup as the page (sale color, struck compare price), without its hooks.
    const price = product.querySelector('[data-product-price] .price');
    if (stickyPrice && price) {
      const copy = price.cloneNode(true);
      copy.querySelectorAll('[data-price], [data-compare-price]').forEach((node) => { node.removeAttribute('data-price'); node.removeAttribute('data-compare-price'); });
      stickyPrice.replaceChildren(copy);
    }
  };
  // What one press adds: the chosen variant's price times the quantity. Empty (no figure) with volume prices,
  // which depend on the whole cart, and with customizations, which may add to the price.
  const amount = product?.querySelector('[data-quantity]');
  const money = root.querySelector('[data-product-json]')?.dataset;
  const syncPrice = () => {
    if (!addButton || addButton.dataset.btnPrice === undefined || !money) return;
    const variant = variants.find((v) => String(v.id) === addButton.dataset.variantId);
    const count = Number(amount?.value || 1);
    const plain = variant?.price != null && !variant.quantity_prices?.length && ['', 'null', '[]'].includes(money.customizationFields || '') && Number.isInteger(count) && count > 0;
    const text = plain ? window.MerqaShopping.money(variant.price * count, money.currency, Number(money.currencyDecimals || 2), document.documentElement.lang) : '';
    if (addButton.dataset.btnPrice !== text) addButton.dataset.btnPrice = text;
  };
  amount?.addEventListener('input', syncPrice, { signal });
  const sync = () => {
    if (!addButton) return;
    syncPrice();
    const available = addButton.dataset.available === 'true';
    if (inventory) {
      inventory.querySelector('[data-available]')?.setAttribute('data-available', String(available));
      const text = inventory.querySelector('[data-inventory-text]');
      const count = variants.find((v) => String(v.id) === addButton.dataset.variantId)?.inventory_quantity;
      if (text) text.textContent = !available ? inventory.dataset.labelSoldOut : Number.isInteger(count) ? inventory.dataset.labelCount.replace('[count]', String(count)) : inventory.dataset.labelInStock;
      inventory.hidden = !addButton.dataset.variantId;
    }
    syncSticky();
  };
  if (bar && addButton) {
    // Adds from where the shopper is (the cart opens over the page). A required personalization field that is
    // still empty takes focus instead, so the browser scrolls to it and says what is missing.
    stickyButton.addEventListener('click', () => {
      const missing = [...product.querySelectorAll('[data-customization-key], [data-line-property]')].find((input) => !input.checkValidity());
      if (missing) { missing.reportValidity(); return; }
      addButton.click();
    }, { signal });
    // Shown once the add-to-cart button has scrolled above the viewport, or while the consent banner covers it
    // (consent.js keeps --merqa-consent-space; the bar sits above the banner). A scroll check (not
    // IntersectionObserver) also catches jumps past it.
    let frame = 0;
    const place = () => {
      frame = 0;
      const footer = document.querySelector('footer, .site-footer');
      const nearFooter = footer ? footer.getBoundingClientRect().top < window.innerHeight - 24 : false;
      const rect = addButton.getBoundingClientRect();
      const banner = parseFloat(document.documentElement.style.getPropertyValue('--merqa-consent-space')) || 0;
      const covered = banner > 0 && rect.top < window.innerHeight && rect.bottom > window.innerHeight - banner;
      const show = (rect.bottom < 0 || covered) && !nearFooter;
      if (bar.classList.contains('is-visible') === show) return;
      bar.classList.toggle('is-visible', show);
      bar.toggleAttribute('inert', !show);
      bar.setAttribute('aria-hidden', String(!show));
    };
    window.addEventListener('scroll', () => { if (!frame) frame = requestAnimationFrame(place); }, { passive: true, signal });
    window.addEventListener('merqa:consent-space', () => { if (!frame) frame = requestAnimationFrame(place); }, { signal });
    place();
  }
  if (addButton) {
    const observer = new MutationObserver(sync);
    observer.observe(addButton, { attributes: true, childList: true, characterData: true, subtree: true });
    signal.addEventListener('abort', () => observer.disconnect());
    sync();
  }
}
window.MerqaProductViews = views;
document.querySelectorAll('[data-product-root]').forEach(views);
document.addEventListener('merqa:content', (event) => (event.detail?.root || document).querySelectorAll('[data-product-root]').forEach(views));

// ---------- share ----------
document.addEventListener('click', async (event) => {
  const button = event.target.closest('[data-share]');
  if (!button) return;
  const url = new URL(button.dataset.shareUrl || location.pathname, location.origin).href;
  const status = button.parentElement.querySelector('[data-share-status]');
  if (navigator.share) {
    try { await navigator.share({ url, title: button.dataset.shareTitle }); } catch { /* dismissed */ }
    return;
  }
  try {
    await navigator.clipboard.writeText(url);
    if (status) status.textContent = button.dataset.labelCopied;
  } catch {
    if (status) status.textContent = url;
  }
});
