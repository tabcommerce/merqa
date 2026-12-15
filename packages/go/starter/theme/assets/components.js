// Marketing section behavior, loaded on demand by ui.js: before/after
// compare, scrolling images, product hotspots, tabs, image reveal, the privacy banner
// and the newsletter popup. Every section renders usable HTML first.
const reducedMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;
const preview = () => Boolean(window.__MERQA_PREVIEW__) && window.parent !== window;
const store = {
  get(key) { try { return localStorage.getItem(key); } catch { return null; } },
  set(key, value) { try { localStorage.setItem(key, value); } catch { /* private mode: ask again next visit */ } },
};

// ---------- before/after: the range input drives --pos ----------
class MerqaCompare extends HTMLElement {
  connectedCallback() {
    const range = this.querySelector('.compare-range');
    if (!range) return;
    const sync = () => this.style.setProperty('--pos', `${range.value}%`);
    range.addEventListener('input', sync);
    sync();
  }
}

// ---------- product hotspots: dots and cards highlight each other ----------
class MerqaLook extends HTMLElement {
  connectedCallback() {
    const first = this.querySelector('[data-look-item]')?.dataset.lookItem;
    if (first) this.select(first, false);
    this.addEventListener('click', (event) => {
      const dot = event.target.closest('[data-look-item]');
      if (dot) { this.select(dot.dataset.lookItem, true); return; }
      const card = event.target.closest('[data-look-card]');
      if (card && !event.target.closest('a, button')) this.select(card.dataset.lookCard, false);
    });
    this.addEventListener('pointerover', (event) => {
      const card = event.target.closest('[data-look-card]');
      if (card) this.select(card.dataset.lookCard, false);
    });
  }
  select(index, scroll) {
    this.querySelectorAll('[data-look-item]').forEach((dot) => dot.setAttribute('aria-pressed', String(dot.dataset.lookItem === index)));
    this.querySelectorAll('[data-look-card]').forEach((card) => {
      const active = card.dataset.lookCard === index;
      card.classList.toggle('is-active', active);
      if (active && scroll) card.scrollIntoView({ behavior: reducedMotion() ? 'auto' : 'smooth', block: 'nearest', inline: 'nearest' });
    });
  }
}

// ---------- tabs: ARIA tab list with arrow keys ----------
class MerqaTabs extends HTMLElement {
  connectedCallback() {
    const list = this.querySelector('[data-tabs-list]');
    this.tabs = [...this.querySelectorAll('[data-tab]')];
    this.panels = [...this.querySelectorAll('[data-tab-panel]')];
    if (!list || this.tabs.length < 2) return;
    list.hidden = false;
    list.setAttribute('role', 'tablist');
    this.classList.add('is-enhanced');
    this.tabs.forEach((tab, i) => {
      tab.setAttribute('role', 'tab');
      this.panels[i]?.setAttribute('role', 'tabpanel');
      this.panels[i]?.setAttribute('aria-labelledby', tab.id);
      tab.addEventListener('click', () => this.select(i));
      tab.addEventListener('keydown', (event) => {
        const rtl = getComputedStyle(this).direction === 'rtl';
        const step = { ArrowRight: rtl ? -1 : 1, ArrowLeft: rtl ? 1 : -1, Home: -Infinity, End: Infinity }[event.key];
        if (step === undefined) return;
        event.preventDefault();
        const next = step === -Infinity ? 0 : step === Infinity ? this.tabs.length - 1 : (i + step + this.tabs.length) % this.tabs.length;
        this.select(next);
        this.tabs[next].focus();
      });
    });
    this.select(0);
  }
  select(index) {
    this.tabs.forEach((tab, i) => {
      const active = i === index;
      tab.setAttribute('aria-selected', String(active));
      tab.tabIndex = active ? 0 : -1;
      if (this.panels[i]) this.panels[i].hidden = !active;
    });
  }
}

// ---------- images with text, scrolling: the item at mid-screen picks the image ----------
class MerqaScrolly extends HTMLElement {
  connectedCallback() {
    const frames = [...this.querySelectorAll('[data-scrolly-frame]')];
    const items = [...this.querySelectorAll('[data-scrolly-item]')];
    if (frames.length < 2 || typeof IntersectionObserver === 'undefined') return;
    this.toggleAttribute('data-enhanced', true);
    this.observer = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        const index = entry.target.dataset.scrollyItem;
        frames.forEach((frame) => frame.toggleAttribute('data-active', frame.dataset.scrollyFrame === index));
        items.forEach((item) => item.toggleAttribute('data-active', item === entry.target));
      }
    }, { rootMargin: '-45% 0px -45% 0px' });
    items.forEach((item) => this.observer.observe(item));
  }
  disconnectedCallback() { this.observer?.disconnect(); }
}

// ---------- image reveal: class fallback where scroll timelines are missing ----------
function revealImages() {
  const frames = [...document.querySelectorAll('[data-image-reveal]')];
  if (!frames.length) return;
  if (reducedMotion() || CSS.supports?.('animation-timeline: view()')) return;
  // Without scroll-driven animations: the image's openness follows the scroll through the track.
  let frame;
  const update = () => {
    frame = null;
    frames.forEach((track) => {
      const box = track.getBoundingClientRect();
      const travel = Math.max(1, (box.height - window.innerHeight) * 0.85);
      const progress = Math.min(1, Math.max(0, -box.top / travel));
      track.style.setProperty('--p', progress.toFixed(3));
    });
  };
  frames.forEach((track) => track.setAttribute('data-progress', ''));
  window.addEventListener('scroll', () => { if (!frame) frame = requestAnimationFrame(update); }, { passive: true });
  window.addEventListener('resize', update);
  update();
}

// ---------- overlays in the theme editor ----------
// An overlay shows while its section is selected in the editor and hides when
// another is (editor events, docs/theme-development/capabilities.md). Outside
// the editor nothing listens.
function whileSelected(element, show, hide) {
  if (!preview()) return () => {};
  const mine = (event) => event.target instanceof Element && event.target.contains(element);
  const on = (event) => { if (mine(event)) show(); };
  const off = (event) => { if (mine(event)) hide(); };
  document.addEventListener('merqa:section:select', on);
  document.addEventListener('merqa:section:deselect', off);
  // Loaded after the editor selected this section: show it now.
  const id = element.closest('[data-merqa-section-id]')?.getAttribute('data-merqa-section-id');
  if (id && window.__MERQA_PREVIEW__.selected?.sectionId === id) queueMicrotask(show);
  return () => {
    document.removeEventListener('merqa:section:select', on);
    document.removeEventListener('merqa:section:deselect', off);
  };
}

// ---------- privacy banner: tracking consent (packages/contracts/analytics.md) ----------
const decided = () => /(?:^|;\s*)merqa_tracking=(granted|denied)/.test(document.cookie) || Boolean(store.get('merqa-privacy'));
class MerqaPrivacy extends HTMLElement {
  connectedCallback() {
    // In the editor: shown while selected, whatever this device chose.
    this.release = whileSelected(this, () => { this.hidden = false; }, () => { this.hidden = true; });
    if (window.MerqaConsent) {
      // The built-in controls own required-mode choices. Preserve an explicitly
      // configured legacy banner only when the visitor has not chosen.
      const state = window.MerqaConsent.get();
      if (state.mode === 'required' || state.decided) return;
    }
    if (preview() || (!window.MerqaConsent && decided())) return;
    this.hidden = false;
    this.addEventListener('click', (event) => {
      const button = event.target.closest('[data-privacy]');
      if (!button) return;
      const granted = button.dataset.privacy === 'accept';
      if (!window.MerqaConsent) store.set('merqa-privacy', granted ? 'granted' : 'denied');
      document.dispatchEvent(new CustomEvent('merqa:consent', { detail: { granted } }));
      this.hidden = true;
    });
  }
  disconnectedCallback() { this.release?.(); }
}

// ---------- newsletter popup: once per period, after a delay or on exit ----------
class MerqaPopup extends HTMLElement {
  connectedCallback() {
    this.dialog = this.querySelector('dialog');
    if (!this.dialog) return;
    this.allowed = () => {
      const s = window.MerqaConsent?.get();
      return s ? s.marketing : document.querySelector?.('meta[name="merqa-consent"]')?.content !== 'required';
    };
    const key = `merqa-popup:${this.dialog.id}`;
    const days = Number(this.dataset.days) || 14;
    this.release = whileSelected(this, () => this.open(), () => this.dialog.open && this.dialog.close());
    if (preview()) return;
    const remember = days => { if (this.allowed()) store.set(key, String(Date.now() + days * 86400000)); };
    this.onClose = () => remember(days);
    this.onSubmit = () => remember(365);
    this.dialog.addEventListener('close', this.onClose);
    // A long pause only after a signup that went through (forms.js): a refused or failed one may be tried again.
    this.dialog.addEventListener('merqa:form-success', this.onSubmit);
    this.refresh = () => {
      this.stop();
      if (!this.allowed()) { if (this.dialog.open) this.dialog.close(); return; }
      if (Date.now() < Number(store.get(key)) || document.querySelector('dialog[open]')) return;
      this.timer = setTimeout(() => this.open(), Math.max(3, Number(this.dataset.delay) || 8) * 1000);
      if (this.dataset.exit === 'true' && window.matchMedia('(hover: hover) and (pointer: fine)').matches) {
        this.onLeave = event => { if (event.clientY <= 0 && !event.relatedTarget) this.open(); };
        document.documentElement.addEventListener('mouseleave', this.onLeave);
      }
    };
    document.addEventListener('merqa:consent-change', this.refresh);
    this.refresh();
  }
  stop() {
    clearTimeout(this.timer);
    if (this.onLeave) document.documentElement.removeEventListener('mouseleave', this.onLeave);
    this.onLeave = null;
  }
  disconnectedCallback() {
    this.stop();
    if (this.refresh) {
      document.removeEventListener('merqa:consent-change', this.refresh);
      this.dialog.removeEventListener('close',this.onClose);
      this.dialog.removeEventListener('merqa:form-success',this.onSubmit);
    }
    this.release?.();
  }
  open() {
    this.stop();
    if (!this.allowed()) return;
    if (this.dialog.open || document.querySelector('dialog[open]')) return;
    if (window.MerqaUI?.openDialog) window.MerqaUI.openDialog(this.dialog);
    else this.dialog.showModal();
  }
}

// <merqa-megadrawer>: Impact's side-panel mega menu. A link with its own links
// opens them in a second column on click; one at a time (menus never open on hover).
class MerqaMegadrawer extends HTMLElement {
  connectedCallback() {
    this.openers = [...this.querySelectorAll('[data-megadrawer-open]')];
    this.openers.forEach((button) => {
      button.addEventListener('click', () => this.show(button, button.getAttribute('aria-expanded') !== 'true'));
    });
    this.closest('dialog')?.addEventListener('close', () => this.openers.forEach((b) => this.show(b, false)));
  }
  show(button, open) {
    this.openers.forEach((other) => {
      const active = other === button && open;
      other.setAttribute('aria-expanded', String(active));
      const panel = document.getElementById(other.getAttribute('aria-controls'));
      if (panel) panel.hidden = !active;
    });
    this.toggleAttribute('data-expanded', open);
  }
}

for (const [name, element] of [['merqa-scrolly', MerqaScrolly], ['merqa-compare', MerqaCompare], ['merqa-look', MerqaLook], ['merqa-tabs', MerqaTabs], ['merqa-privacy', MerqaPrivacy], ['merqa-popup', MerqaPopup], ['merqa-megadrawer', MerqaMegadrawer]]) {
  if (!customElements.get(name)) customElements.define(name, element);
}
revealImages();
