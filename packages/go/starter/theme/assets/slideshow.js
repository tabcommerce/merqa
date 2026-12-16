// <merqa-slideshow>: stacked slides that crossfade with progress bars, counter,
// prev/next arrows, touch swipe, optional autoplay and Theme Editor sync.
// The stylesheet skips slides that are neither first, active nor [data-ready]
// (content-visibility), so their lazy images wait: a slide is readied when it
// may be shown next (autoplay after the page has loaded, or the shopper
// reaching for the slideshow) and the editor preview readies every slide.
const reducedMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;
const pad2 = (n) => (n < 10 ? `0${n}` : String(n));

class MerqaSlideshow extends HTMLElement {
  connectedCallback() {
    this.refresh();
  }
  refresh() {
    this.disconnectedCallback();
    this.slides = [...this.querySelectorAll(':scope > [data-slide]')];
    this.dots = [...this.querySelectorAll('[data-slide-to]')];
    this.counter = this.querySelector('[data-slideshow-current]');
    this.pause = this.querySelector('[data-slideshow-pause]');
    this.prevBtn = this.querySelector('[data-slideshow-prev]');
    this.nextBtn = this.querySelector('[data-slideshow-next]');
    if (this.slides.length === 0) return;
    if (window.__MERQA_PREVIEW__) this.slides.forEach((slide) => slide.toggleAttribute('data-ready', true));
    this.current = Math.max(0, this.slides.findIndex((slide) => slide.classList.contains('is-active')));
    this.applyActive(this.current);
    if (this.slides.length < 2) return;
    this._abort = new AbortController();
    const { signal } = this._abort;
    this.prevBtn?.addEventListener('click', () => { this.stop(); this.show(this.current - 1); }, { signal });
    this.nextBtn?.addEventListener('click', () => { this.stop(); this.show(this.current + 1); }, { signal });
    this.dots.forEach((dot) => dot.addEventListener('click', () => { this.stop(); this.show(Number(dot.dataset.slideTo)); }, { signal }));
    this.addEventListener('animationend', (event) => {
      if ((event.target.classList?.contains('slideshow-ring') || event.target.classList?.contains('slideshow-bar-fill')) && event.target.closest('[aria-current="true"]')) {
        this.show(this.current + 1);
      }
    }, { signal });
    const near = () => this.readyNeighbours();
    ['pointerenter', 'pointerdown', 'focusin'].forEach((type) => this.addEventListener(type, near, { signal, once: true }));
    this.addEventListener('focusin', (event) => { this.toggleAttribute('data-held', Boolean(event.target.closest('[data-slide]') && event.target.matches(':focus-visible'))); }, { signal });
    this.addEventListener('focusout', (event) => { if (!event.relatedTarget?.closest?.('[data-slide]')) this.toggleAttribute('data-held', false); }, { signal });
    document.addEventListener('visibilitychange', () => this.toggleAttribute('data-hidden', document.hidden), { signal });
    this.pause?.addEventListener('click', () => (this.hasAttribute('data-playing') ? this.stop() : this.play()), { signal });
    // Sync active slide when selecting a slide or nested block inside the Theme Editor.
    document.addEventListener('merqa:block:select', (event) => {
      const target = event.target instanceof Element ? event.target : null;
      const slide = target?.closest?.('[data-slide]');
      if (!slide || slide.parentElement !== this) return;
      const index = this.slides.indexOf(slide);
      if (index >= 0) { this.stop(); this.show(index); }
    }, { signal });
    // Horizontal swipe on touch screens.
    let swipe = null;
    this.addEventListener('pointerdown', (event) => {
      swipe = event.pointerType === 'touch' && event.isPrimary
        ? { id: event.pointerId, x: event.clientX, y: event.clientY } : null;
    }, { signal });
    this.addEventListener('pointercancel', () => { swipe = null; }, { signal });
    this.addEventListener('pointerup', (event) => {
      if (!swipe || swipe.id !== event.pointerId) return;
      const dx = event.clientX - swipe.x;
      const dy = event.clientY - swipe.y;
      swipe = null;
      if (Math.abs(dx) < 50 || Math.abs(dx) <= Math.abs(dy)) return;
      const rtl = getComputedStyle(this).direction === 'rtl';
      this.stop(); this.show(this.current + ((dx < 0) !== rtl ? 1 : -1));
    }, { signal });
    if (this.dataset.autoplay && !reducedMotion()) this.play();
    else if (this.pause) this.pause.hidden = true;
  }
  disconnectedCallback() {
    clearInterval(this._timer);
    this._timer = null;
    this._abort?.abort();
    this._abort = null;
  }
  ready(index) {
    this.slides[(index + this.slides.length) % this.slides.length]?.toggleAttribute('data-ready', true);
  }
  readyNeighbours() {
    this.ready(this.current + 1);
    this.ready(this.current - 1);
  }
  applyActive(index) {
    this.ready(index);
    this.slides.forEach((slide, i) => {
      const active = i === index;
      slide.classList.toggle('is-active', active);
      slide.toggleAttribute('inert', !active);
      slide.setAttribute('aria-hidden', String(!active));
    });
    this.dots.forEach((dot, i) => dot.setAttribute('aria-current', String(i === index)));
    if (this.counter) this.counter.textContent = pad2(index + 1);
  }
  show(index) {
    const next = (index + this.slides.length) % this.slides.length;
    if (next === this.current) { this.restartProgress(); return; }
    this.ready(next);
    this.slides.forEach((slide, i) => {
      const active = i === next;
      slide.classList.toggle('is-active', active);
      slide.classList.toggle('was-active', i === this.current);
      slide.toggleAttribute('inert', !active);
      slide.setAttribute('aria-hidden', String(!active));
    });
    this.dots.forEach((dot, i) => dot.setAttribute('aria-current', String(i === next)));
    if (this.counter) this.counter.textContent = pad2(next + 1);
    this.current = next;
    this.readyNeighbours();
    this.paintBackground();
    this.restartProgress();
  }
  paintBackground() {
    const bg = this.slides[this.current]?.dataset.background;
    this.closest('.slideshow')?.style.setProperty('--slideshow-bg', bg || '');
  }
  restartProgress() {
    const el = this.dots[this.current]?.querySelector('.slideshow-bar-fill, .slideshow-ring');
    if (!el) return;
    el.style.animation = 'none';
    void el.getBoundingClientRect();
    el.style.animation = '';
  }
  play() {
    this.toggleAttribute('data-playing', true);
    // The next slide's image may start once the page itself has loaded.
    const soon = () => this.ready(this.current + 1);
    if (document.readyState === 'complete') soon();
    else window.addEventListener('load', soon, { once: true, signal: this._abort?.signal });
    this.pause?.setAttribute('aria-pressed', 'false');
    this.restartProgress();
    clearInterval(this._timer);
    if (!this.dots.length) {
      this._timer = setInterval(() => {
        if (!this.hasAttribute('data-held') && !this.hasAttribute('data-hidden')) this.show(this.current + 1);
      }, (Number(this.dataset.autoplay) || 6) * 1000);
    }
  }
  stop() {
    clearInterval(this._timer);
    this._timer = null;
    this.toggleAttribute('data-playing', false);
    this.pause?.setAttribute('aria-pressed', 'true');
  }
}
if (!customElements.get('merqa-slideshow')) customElements.define('merqa-slideshow', MerqaSlideshow);
