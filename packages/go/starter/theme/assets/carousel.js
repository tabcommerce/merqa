// <merqa-carousel>: scroll-snap track with previous/next buttons, optional dots
// and, for slideshows, autoplay that pauses on hover, focus and request.
// Loaded on demand by ui.js. Without it the track still scrolls and snaps.
const reducedMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;

class MerqaCarousel extends HTMLElement {
  connectedCallback() {
    this.refresh();
  }
  refresh() {
    this.disconnectedCallback();
    this.track = this.querySelector('.carousel-track');
    if (!this.track) return;
    this._abort = new AbortController();
    const { signal } = this._abort;
    this.slides = [...this.track.children];
    this.prev = this.querySelector('[data-carousel-prev]');
    this.next = this.querySelector('[data-carousel-next]');
    this.dots = this.querySelector('[data-carousel-dots]');
    this.pause = this.querySelector('[data-carousel-pause]');
    this.single = this.hasAttribute('data-single');
    this.prev?.addEventListener('click', () => this.step(-1), { signal });
    this.next?.addEventListener('click', () => this.step(1), { signal });
    if (this.dots) {
      this.dots.replaceChildren(...this.slides.map((_, i) => {
        const button = document.createElement('button');
        button.type = 'button';
        // A slide's data-dot-label (e.g. a year) becomes the dot's visible text.
        const label = this.slides[i].dataset.dotLabel;
        if (label) button.textContent = label;
        button.setAttribute('aria-label', (this.dataset.labelSlide || 'Slide %n').replace('%n', label || String(i + 1)));
        button.addEventListener('click', () => { this.stop(); this.go(i); }, { signal });
        return button;
      }));
    }
    this.track.addEventListener('scroll', () => { cancelAnimationFrame(this._frame); this._frame = requestAnimationFrame(() => this.sync()); }, { passive: true, signal });
    this._ro = new ResizeObserver(() => this.sync());
    this._ro.observe(this.track);
    // data-start: open on that slide without an animation (a product gallery starting at the chosen variant's image).
    const start = Number(this.dataset.start) || 0;
    if (start > 0 && this.slides[start]) this.track.scrollTo({ left: this.offset(start) * (this.rtl ? -1 : 1), behavior: 'instant' });
    this.sync();
    if (this.dataset.autoplay && this.slides.length > 1 && !reducedMotion()) {
      this.pause?.addEventListener('click', () => (this.timer ? this.stop() : this.play()), { signal });
      ['pointerenter', 'focusin'].forEach((name) => this.addEventListener(name, () => { this.held = true; }, { signal }));
      ['pointerleave', 'focusout'].forEach((name) => this.addEventListener(name, () => { this.held = false; }, { signal }));
      this.play();
    } else if (this.pause) {
      this.pause.hidden = true;
    }
  }
  disconnectedCallback() {
    this.stop();
    this._abort?.abort();
    this._abort = null;
    this._ro?.disconnect();
    this._ro = null;
    if (this._frame) { cancelAnimationFrame(this._frame); this._frame = 0; }
  }
  get rtl() { return getComputedStyle(this.track).direction === 'rtl'; }
  get index() {
    const start = Math.abs(this.track.scrollLeft);
    let best = 0;
    this.slides.forEach((slide, i) => {
      const offset = Math.abs(this.rtl ? this.track.clientWidth - slide.offsetLeft - slide.offsetWidth : slide.offsetLeft - this.track.offsetLeft);
      if (Math.abs(offset - start) < Math.abs(this.offset(best) - start)) best = i;
    });
    return best;
  }
  offset(i) {
    const slide = this.slides[i];
    if (!slide) return 0;
    return Math.abs(this.rtl ? this.track.clientWidth - slide.offsetLeft - slide.offsetWidth : slide.offsetLeft - this.track.offsetLeft);
  }
  go(i) {
    const target = Math.max(0, Math.min(this.slides.length - 1, i));
    const left = this.offset(target) * (this.rtl ? -1 : 1);
    this.track.scrollTo({ left, behavior: reducedMotion() ? 'auto' : 'smooth' });
  }
  step(direction) {
    this.stop();
    if (this.single) { this.go(this.index + direction); return; }
    const width = this.track.clientWidth * direction * (this.rtl ? -1 : 1);
    this.track.scrollBy({ left: width, behavior: reducedMotion() ? 'auto' : 'smooth' });
  }
  sync() {
    const max = this.track.scrollWidth - this.track.clientWidth;
    const position = Math.abs(this.track.scrollLeft);
    // A focused arrow that reaches the end would drop focus to the page when it is disabled: hand focus to the other arrow first.
    const focused = document.activeElement;
    if (this.prev) this.prev.disabled = position <= 2;
    if (this.next) this.next.disabled = position >= max - 2;
    const stuck = [this.prev, this.next].find((button) => button && button.disabled && button === focused);
    if (stuck) [this.prev, this.next].find((button) => button && button !== stuck && !button.disabled)?.focus({ preventScroll: true });
    const scrollable = max > 2;
    this.toggleAttribute('data-scrollable', scrollable);
    const current = this.index;
    const markers = this.dots?.querySelectorAll('button');
    markers?.forEach((dot, i) => dot.setAttribute('aria-current', String(i === current)));
    if (this.single) {
      // Keep the selected mark visible in long galleries without scrolling the page.
      if (markers?.[current] && this.dots.scrollWidth > this.dots.clientWidth) {
        const strip = this.dots.getBoundingClientRect();
        const mark = markers[current].getBoundingClientRect();
        if (mark.left < strip.left || mark.right > strip.right) {
          this.dots.scrollBy({ left: (mark.left + mark.right - strip.left - strip.right) / 2, behavior: 'instant' });
        }
      }
      // Off-screen slides leave the tab order only while the track scrolls (not in a desktop grid).
      this.slides.forEach((slide, i) => slide.toggleAttribute('inert', scrollable && i !== current));
    }
  }
  play() {
    clearInterval(this.timer);
    this.timer = setInterval(() => {
      if (this.held || document.hidden) return;
      const i = this.index;
      this.go(i >= this.slides.length - 1 ? 0 : i + 1);
    }, Number(this.dataset.autoplay) * 1000 || 6000);
    this.pause?.setAttribute('aria-pressed', 'false');
  }
  stop() {
    if (!this.timer) return;
    clearInterval(this.timer);
    this.timer = null;
    this.pause?.setAttribute('aria-pressed', 'true');
  }
}
if (!customElements.get('merqa-carousel')) customElements.define('merqa-carousel', MerqaCarousel);
