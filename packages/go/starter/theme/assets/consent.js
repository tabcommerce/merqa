// Privacy choices (packages/contracts/storefront-consent.md): the banner and the choice dialog of snippets/consent.liquid.
// The platform runtime keeps the state: this reads MerqaConsent.get(), records with MerqaConsent.set() and follows
// merqa:consent-change. ui.js loads it for a visitor who has not chosen, or when something asks to open the choices.
// A market that does not ask has no banner: tracking is on until the shopper opts out in the dialog.
(() => {
  const api = window.MerqaConsent;
  const root = document.querySelector('merqa-consent');
  if (!api || !root || window.MerqaConsentPanel) return;
  const banner = root.querySelector('[data-consent-banner]');
  const dialog = root.querySelector('dialog');
  const note = root.querySelector('[data-consent-gpc]');
  const accept = root.querySelector('[data-consent-dialog] [data-consent-choice="accept"]');
  const purposes = [...root.querySelectorAll('[data-consent-purpose]')];
  const live = document.querySelector('[data-live="polite"]');
  // The page keeps room for the banner at its end and the sticky buy bar sits above it (theme.css), so nothing
  // the banner covers is out of reach and nothing moves when it appears. A page's primary action (the buy button, or
  // one marked data-consent-keep: cart checkout, withdrawal steps) is never hidden under it: on wide screens the
  // corner card takes the other corner; on phones the product's buy bar (product.js, told by merqa:consent-space) and
  // a page's data-consent-standin bar (the cart's) stand in, above the banner, while it covers the action.
  const phone = () => !window.matchMedia('(width >= 48rem)').matches;
  function standIn() {
    const open = !banner.hidden && phone();
    const space = open ? window.innerHeight - banner.getBoundingClientRect().top : 0;
    for (const bar of document.querySelectorAll('[data-consent-standin]')) {
      const r = bar.parentElement?.querySelector('[data-consent-keep]')?.getBoundingClientRect();
      const show = !!r && open && r.width > 0 && r.top < window.innerHeight && r.bottom > window.innerHeight - space;
      bar.classList.toggle('is-visible', show);
      bar.toggleAttribute('inert', !show);
      bar.setAttribute('aria-hidden', String(!show));
    }
  }
  let frame = 0;
  const onScroll = () => { if (!frame) frame = requestAnimationFrame(() => { frame = 0; standIn(); }); };
  function reserve() {
    const open = !banner.hidden;
    if (open && !phone()) {
      delete banner.dataset.side;
      const card = banner.getBoundingClientRect();
      const covers = [...document.querySelectorAll('[data-consent-keep], [data-add-to-cart]')].some((el) => {
        const r = el.getBoundingClientRect();
        return r.width > 0 && r.right > card.left && r.left < card.right && r.bottom > card.top && r.top < card.bottom;
      });
      if (covers) banner.dataset.side = 'end';
    }
    document.documentElement.style.setProperty('--merqa-consent-space', open ? `${Math.max(0, Math.ceil(window.innerHeight - banner.getBoundingClientRect().top))}px` : '0px');
    window.dispatchEvent(new Event('merqa:consent-space'));
    if (open) window.addEventListener('scroll', onScroll, { passive: true });
    else window.removeEventListener('scroll', onScroll);
    standIn();
  }
  let observer;
  const locked = (state) => state.mode === 'required' && (navigator.globalPrivacyControl === true || window.__merqaGPC === true);

  function showBanner() {
    const state = api.get();
    if (!banner || state.mode !== 'required' || state.decided || !banner.hidden) return;
    banner.hidden = false;
    reserve();
    if (typeof ResizeObserver === 'function') (observer = new ResizeObserver(reserve)).observe(banner);
    api.shown();
    // Once, without trapping: Tab moves on into the page.
    banner.focus({ preventScroll: true });
  }
  function hideBanner() {
    if (!banner || banner.hidden) return;
    const focused = banner.contains(document.activeElement);
    banner.hidden = true;
    observer?.disconnect();
    reserve();
    if (focused) document.getElementById('main')?.focus({ preventScroll: true });
  }
  function sync() {
    const state = api.get();
    const lock = locked(state);
    for (const input of purposes) {
      input.checked = state[input.dataset.consentPurpose] === true;
      input.disabled = lock;
    }
    note.hidden = !lock;
    if (accept) accept.disabled = lock;
    if (state.decided) hideBanner();
  }
  function choose(choice) {
    api.set(choice);
    if (dialog.open) dialog.close();
    hideBanner();
    if (live) live.textContent = root.dataset.saved || '';
  }
  // Reopening the choices is another showing; moving from the banner to its dialog is the same one.
  function open(count) {
    if (dialog.open) return;
    sync();
    if (window.MerqaUI?.openDialog) window.MerqaUI.openDialog(dialog);
    else dialog.showModal();
    if (count) api.shown();
  }

  root.addEventListener('click', (event) => {
    const button = event.target.closest('button');
    if (!button) return;
    const choice = button.dataset.consentChoice;
    if (choice === 'accept') choose({ analytics: true, marketing: true });
    else if (choice === 'reject') choose({ analytics: false, marketing: false });
    else if (choice === 'save') choose(Object.fromEntries(purposes.map((input) => [input.dataset.consentPurpose, input.checked])));
    else if ('consentManage' in button.dataset) open(false);
    else if ('consentClose' in button.dataset) dialog.close();
  });
  document.addEventListener('merqa:consent-change', sync);
  window.MerqaConsentPanel = { open: () => open(!banner || banner.hidden) };
  showBanner();
})();
