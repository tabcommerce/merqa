// Product views, per product area ([data-product-root]: the product page's
// main section, a featured product): gallery thumbnails and zoom, stock for
// the chosen variant, and (product page only) the sticky add-to-cart bar. Variant selection itself stays in theme.js (MerqaProduct);
// this module only follows the state it publishes on the add-to-cart button.
// window.MerqaProductViews(root) runs again after a root's content is swapped.
// Loaded on demand by ui.js.
const live = new Set();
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
  const sync = () => {
    if (!addButton) return;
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
