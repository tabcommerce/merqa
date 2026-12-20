// Base interface behavior: native dialogs, header, menus, announcements
// and subtle scroll reveal. No dependencies; every control works as plain HTML
// first (links, <details>, forms) and gains behavior here.
const root = document.documentElement;
root.classList.add('js');
const config = (() => {
  try { return JSON.parse(document.getElementById('merqa-config')?.textContent || '{}'); } catch { return {}; }
})();
if (document.body?.dataset?.productTransition != null) import(config.assets.transition);
const reducedMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;

// Article and product pages share the same control, with or without a gallery.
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

// ---------- dialogs: [data-dialog-open="id"] opens <dialog id> ----------
// Native showModal() supplies focus containment, Escape and an inert page;
// we add backdrop clicks, focus return and aria-expanded on the opener.
// Shopping dialogs (cart drawer, quick view) are managed by shopping.js.
const openers = new WeakMap();
const openedAt = new WeakMap();
export function openDialog(dialog, opener) {
  if (!dialog || dialog.open) return;
  document.querySelectorAll('dialog[open]:not([data-shopping-dialog])').forEach((other) => other.close());
  openers.set(dialog, opener || document.activeElement);
  dialog.showModal();
  openedAt.set(dialog, performance.now());
  opener?.setAttribute('aria-expanded', 'true');
  // Search keeps the last query; selected, so typing replaces it.
  dialog.querySelector('[data-search-input]')?.select();
  dialog.dispatchEvent(new CustomEvent('merqa:open'));
}
document.addEventListener('click', (event) => {
  const opener = event.target.closest('[data-dialog-open]');
  if (opener) {
    const dialog = document.getElementById(opener.dataset.dialogOpen);
    if (dialog) { event.preventDefault(); openDialog(dialog, opener); }
    return;
  }
  const dialog = event.target.closest('dialog:not([data-shopping-dialog])');
  // A double click on an opener lands its second click on the new backdrop: not a request to close.
  if (dialog && event.target === dialog && performance.now() - (openedAt.get(dialog) || 0) < 350) return;
  if (dialog && (event.target === dialog || event.target.closest('[data-dialog-close]'))) dialog.close();
});
document.addEventListener('close', (event) => {
  const dialog = event.target;
  if (!(dialog instanceof HTMLDialogElement) || dialog.matches('[data-shopping-dialog]')) return;
  const opener = openers.get(dialog);
  opener?.setAttribute('aria-expanded', 'false');
  if (opener?.isConnected) opener.focus({ preventScroll: true });
}, true);
window.MerqaUI = { openDialog, contentReplaced: (scope) => contentReplaced(scope) };
// Editor: a selected popup link shows its dialog.
const popupDialog = (event) => event.target.closest?.('[data-popup-link]')?.querySelector(':scope > dialog');
document.addEventListener('merqa:block:select', (event) => { const dialog = popupDialog(event); if (dialog) openDialog(dialog); });
document.addEventListener('merqa:block:deselect', (event) => { const dialog = popupDialog(event); if (dialog?.open) dialog.close(); });

// ---------- disclosures: <button aria-expanded aria-controls> ----------
// Used by header menus and dropdowns. One open panel per group; Escape,
// an outside click or focus leaving the group closes it.
function setExpanded(button, open) {
  const panel = document.getElementById(button.getAttribute('aria-controls'));
  if (!panel) return;
  button.setAttribute('aria-expanded', String(open));
  panel.hidden = !open;
}
function closeGroup(group, except) {
  group.querySelectorAll('[data-disclosure][aria-expanded="true"]').forEach((button) => { if (button !== except) setExpanded(button, false); });
}
document.addEventListener('click', (event) => {
  const button = event.target.closest('[data-disclosure]');
  if (button) {
    const group = button.closest('[data-disclosure-group]') || document.body;
    const open = button.getAttribute('aria-expanded') !== 'true';
    closeGroup(group, button);
    setExpanded(button, open);
    return;
  }
  document.querySelectorAll('[data-disclosure-group]').forEach((group) => { if (!group.contains(event.target)) closeGroup(group); });
});
document.addEventListener('keydown', (event) => {
  if (event.key !== 'Escape') return;
  const open = document.querySelector('[data-disclosure][aria-expanded="true"]');
  if (!open) return;
  setExpanded(open, false);
  open.focus();
});
document.addEventListener('focusout', (event) => {
  const group = event.target.closest?.('[data-disclosure-group]');
  if (group && event.relatedTarget && !group.contains(event.relatedTarget)) closeGroup(group);
});

// ---------- header: sticky, hide on scroll down, transparent over the first section ----------
class MerqaHeader extends HTMLElement {
  connectedCallback() {
    this.disconnectedCallback();
    this._abort = new AbortController();
    const { signal } = this._abort;
    this.header = this.querySelector('.site-header') || this;
    const mode = this.dataset.sticky;
    const measure = () => {
      root.style.setProperty('--merqa-header-height', `${this.header.offsetHeight}px`);
      root.style.setProperty('--merqa-header-offset', mode ? `${this.header.offsetHeight}px` : '0px');
    };
    measure();
    this._ro = new ResizeObserver(measure);
    this._ro.observe(this.header);
    let last = window.scrollY;
    let ticking = false;
    const update = () => {
      ticking = false;
      const y = window.scrollY;
      this.header.classList.toggle('is-stuck', y > 4);
      if (mode === 'hide' && !this.header.contains(document.activeElement) && !this.querySelector('[aria-expanded="true"]')) {
        this.header.classList.toggle('is-hidden', y > last && y > this.header.offsetHeight * 2);
      }
      last = y;
    };
    window.addEventListener('scroll', () => { if (!ticking) { ticking = true; this._raf = requestAnimationFrame(update); } }, { passive: true, signal });
    update();
    // Every menu (dropdown, mega menu, side panel) opens on click, never on hover: one predictable trigger.
  }
  disconnectedCallback() {
    this._abort?.abort();
    this._abort = null;
    this._ro?.disconnect();
    this._ro = null;
    if (this._raf) { cancelAnimationFrame(this._raf); this._raf = 0; }
  }
}
customElements.define('merqa-header', MerqaHeader);

// ---------- market and language menus (<details>): one open at a time,
// closed by a click elsewhere or Escape (focus returns to the summary) ----------
const openMenus = () => document.querySelectorAll('details.locale-menu[open]');
document.addEventListener('toggle', (event) => {
  const menu = event.target;
  if (!menu.matches?.('details.locale-menu') || !menu.open) return;
  openMenus().forEach((other) => { if (other !== menu) other.open = false; });
}, true);
document.addEventListener('click', (event) => {
  openMenus().forEach((menu) => { if (!menu.contains(event.target)) menu.open = false; });
});
document.addEventListener('keydown', (event) => {
  if (event.key !== 'Escape') return;
  openMenus().forEach((menu) => { menu.open = false; menu.querySelector('summary')?.focus(); });
});
// Menus (role="menu", e.g. Sort by) answer the arrow keys, Home and End, as menus do.
document.addEventListener('keydown', (event) => {
  const menu = event.target.closest?.('details.locale-menu');
  const list = menu?.querySelector('[role="menu"]');
  if (!list || !['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
  const items = [...list.querySelectorAll('[role^="menuitem"]:not([disabled])')];
  if (!items.length) return;
  event.preventDefault();
  if (!menu.open) menu.open = true;
  const at = items.indexOf(document.activeElement);
  const checked = items.findIndex((item) => item.getAttribute('aria-checked') === 'true');
  let next;
  if (event.key === 'Home') next = 0;
  else if (event.key === 'End') next = items.length - 1;
  else if (at < 0) next = checked >= 0 ? checked : event.key === 'ArrowUp' ? items.length - 1 : 0;
  else next = (at + (event.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length;
  items[next].focus();
});

// ---------- mobile menu: nested levels slide in ----------
document.addEventListener('click', (event) => {
  const forward = event.target.closest('[data-menu-level]');
  if (forward) {
    const level = document.getElementById(forward.dataset.menuLevel);
    if (!level) return;
    level.classList.add('is-open');
    level.removeAttribute('inert');
    // The level it slides over stays out of the tab order, so focus never moves behind the open level.
    forward.closest('.menu-level')?.setAttribute('inert', '');
    forward.setAttribute('aria-expanded', 'true');
    level.querySelector('[data-menu-back]')?.focus();
    return;
  }
  const back = event.target.closest('[data-menu-back]');
  if (back) {
    const level = back.closest('.menu-level');
    level.classList.remove('is-open');
    level.setAttribute('inert', '');
    const opener = document.querySelector(`[data-menu-level="${level.id}"]`);
    opener?.closest('.menu-level')?.removeAttribute('inert');
    opener?.setAttribute('aria-expanded', 'false');
    opener?.focus();
  }
});
document.addEventListener('close', (event) => {
  event.target.querySelectorAll?.('.menu-level.is-open').forEach((level) => { level.classList.remove('is-open'); level.setAttribute('inert', ''); });
  event.target.querySelectorAll?.('.menu-level:not([data-sub])').forEach((level) => level.removeAttribute('inert'));
}, true);

// ---------- announcements: rotate with a pause control ----------
class MerqaAnnouncements extends HTMLElement {
  connectedCallback() {
    this.disconnectedCallback();
    this.items = [...this.querySelectorAll('[data-announcement]')];
    if (this.items.length < 2) return;
    this._abort = new AbortController();
    const { signal } = this._abort;
    this.index = 0;
    this.show(0);
    this.pause = this.querySelector('[data-announcement-pause]');
    this.querySelector('[data-announcement-prev]')?.addEventListener('click', () => { this.stop(); this.show(this.index - 1); }, { signal });
    this.querySelector('[data-announcement-next]')?.addEventListener('click', () => { this.stop(); this.show(this.index + 1); }, { signal });
    this.pause?.addEventListener('click', () => (this.timer ? this.stop() : this.play()), { signal });
    this.addEventListener('pointerenter', () => this.hold(true), { signal });
    this.addEventListener('pointerleave', () => this.hold(false), { signal });
    this.addEventListener('focusin', () => this.hold(true), { signal });
    this.addEventListener('focusout', () => this.hold(false), { signal });
    if (this.dataset.autoplay && !reducedMotion()) this.play();
  }
  disconnectedCallback() {
    this.stop();
    this._abort?.abort();
    this._abort = null;
  }
  show(index) {
    this.index = (index + this.items.length) % this.items.length;
    this.items.forEach((item, i) => {
      const current = i === this.index;
      item.setAttribute('aria-hidden', String(!current));
      item.toggleAttribute('inert', !current);
    });
  }
  play() {
    clearInterval(this.timer);
    this.timer = setInterval(() => { if (!this.held) this.show(this.index + 1); }, Number(this.dataset.autoplay) * 1000 || 5000);
    this.pause?.setAttribute('aria-pressed', 'false');
  }
  stop() {
    clearInterval(this.timer);
    this.timer = null;
    this.pause?.setAttribute('aria-pressed', 'true');
  }
  hold(value) { this.held = value; }
}
customElements.define('merqa-announcements', MerqaAnnouncements);

// ---------- dismissible notices ----------
document.addEventListener('click', (event) => {
  const button = event.target.closest('[data-dismiss]');
  if (!button) return;
  const target = button.closest('[data-dismissible]');
  if (!target) return;
  target.hidden = true;
  try { sessionStorage.setItem(`merqa:dismiss:${target.dataset.dismissible}`, '1'); } catch { /* private mode */ }
});
const hideDismissed = (scope) => scope.querySelectorAll('[data-dismissible]').forEach((node) => {
  try { if (sessionStorage.getItem(`merqa:dismiss:${node.dataset.dismissible}`)) node.hidden = true; } catch { /* private mode */ }
});
hideDismissed(document);

// ---------- scroll reveal (Animation settings) ----------
// Opt-in subtle fade on scroll; always visible without JS and with reduced motion.
if (document.body.hasAttribute('data-reveal') && 'IntersectionObserver' in window && !reducedMotion()) {
  const observer = new IntersectionObserver((entries) => {
    entries.filter((entry) => entry.isIntersecting).forEach((entry) => {
      entry.target.classList.add('is-revealed');
      observer.unobserve(entry.target);
    });
  }, { rootMargin: '80px 0px 80px 0px', threshold: 0 });
  document.querySelectorAll('[data-reveal-item]').forEach((item) => {
    if (item.getBoundingClientRect().top <= window.innerHeight + 80) item.classList.add('is-revealed');
    else observer.observe(item);
  });
} else {
  document.querySelectorAll('[data-reveal-item]').forEach((item) => item.classList.add('is-revealed'));
}

// ---------- on-demand modules ----------
const loadModules = (scope) => {
  if (scope.querySelector('[data-recent-record], [data-recently-viewed]') && config.assets?.recent) import(config.assets.recent);
  if (scope.querySelector('[data-native-form], [data-comments]') && config.assets?.forms) import(config.assets.forms);
  if (scope.querySelector('[data-video], [data-consent-media], [data-background-video]') && config.assets?.video) import(config.assets.video);
  if (scope.querySelector('merqa-carousel') && config.assets?.carousel) import(config.assets.carousel);
  if (scope.querySelector('merqa-slideshow') && config.assets?.slideshow) import(config.assets.slideshow);
  if (scope.querySelector('[data-gallery]') && config.assets?.product) import(config.assets.product);
  if (scope.querySelector('[data-quick-view]') && config.assets?.quick) import(config.assets.quick);
  if (scope.querySelector('[data-catalog], [data-fill-products]') && config.assets?.catalog) import(config.assets.catalog);
  if (scope.querySelector('merqa-scrolly, merqa-compare, merqa-look, merqa-tabs, merqa-privacy, merqa-popup, merqa-megadrawer, [data-image-reveal]') && config.assets?.components) import(config.assets.components);
};
loadModules(document);
// Privacy choices (storefront-consent.md): the banner for a visitor who has not chosen, the dialog on request.
if (document.querySelector('merqa-consent') && config.assets?.consent) {
  const consent = () => import(config.assets.consent);
  const state = window.MerqaConsent?.get();
  if (state?.mode === 'required' && !state.decided) consent();
  document.addEventListener('merqa:consent-open', () => consent().then(() => window.MerqaConsentPanel?.open()));
  document.addEventListener('click', (event) => { if (event.target.closest?.('[data-consent-open]')) window.MerqaConsent?.open(); });
}
// Predictive search arrives with the first focus in a search form that is not set up yet.
const loadSearch = (target) => {
  if (target?.closest?.('[data-predictive-search]:not([data-search-ready])') && config.assets?.search) import(config.assets.search).then(() => window.MerqaSearch?.(document));
};
document.addEventListener('focusin', (event) => loadSearch(event.target));
loadSearch(document.activeElement);

// ---------- replaced content ----------
// A script that swaps page content in place (a combined listing's sibling on
// the product page) announces it with merqa:content { root }; every module sets
// up the new nodes the way it set up the page. Swapped content is shown at
// once: entrance animations are for arriving on a page, not for a swap.
export function contentReplaced(scope) {
  document.dispatchEvent(new CustomEvent('merqa:content', { detail: { root: scope } }));
}
document.addEventListener('merqa:section:load', (event) => {
  const section = event.target;
  // The editor morphs the section in place. Existing hosts keep their JS
  // instances even when their slides, buttons and settings are replaced.
  section.querySelectorAll('merqa-carousel, merqa-slideshow').forEach(widget => widget.refresh?.());
  contentReplaced(section);
});
document.addEventListener('merqa:content', (event) => {
  const scope = event.detail?.root || document;
  hideDismissed(scope);
  scope.querySelectorAll('[data-reveal-item]').forEach((item) => item.classList.add('is-revealed'));
  loadModules(scope);
});
// ---------- quantity steppers: [data-qty] > [data-qty-step] buttons and a number input ----------
document.addEventListener('click', (event) => {
  const button = event.target.closest('[data-qty-step]');
  if (!button) return;
  const input = button.closest('[data-qty]')?.querySelector('input[type="number"]');
  if (!input || input.disabled) return;
  if (Number(button.dataset.qtyStep) > 0) input.stepUp(); else input.stepDown();
  input.dispatchEvent(new Event('input', { bubbles: true }));
  input.dispatchEvent(new Event('change', { bubbles: true }));
});

