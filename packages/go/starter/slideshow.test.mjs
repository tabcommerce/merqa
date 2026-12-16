import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';

// <merqa-slideshow> (assets/slideshow.js) at its browser boundary. Slides that are
// not ready are skipped by the stylesheet, so their lazy images wait: a slide
// must be ready by the time it can be shown, and not before it may be needed.
const source = readFileSync(new URL('./theme/assets/slideshow.js', import.meta.url), 'utf8');

function node() {
  const attrs = new Map();
  const classes = new Set();
  const listeners = {};
  return {
    dataset: {},
    classList: { contains: (c) => classes.has(c), toggle: (c, on) => { if (on ?? !classes.has(c)) classes.add(c); else classes.delete(c); } },
    hasAttribute: (n) => attrs.has(n),
    setAttribute: (n, v) => attrs.set(n, String(v)),
    getAttribute: (n) => attrs.get(n) ?? null,
    toggleAttribute: (n, on) => { if (on ?? !attrs.has(n)) attrs.set(n, ''); else attrs.delete(n); },
    addEventListener: (type, fn, opts) => { (listeners[type] ||= []).push({ fn, once: opts?.once }); opts?.signal?.addEventListener?.('abort', () => { listeners[type] = []; }); },
    fire(type, event = {}) { const list = listeners[type] || []; listeners[type] = list.filter((l) => !l.once); list.forEach((l) => l.fn({ target: this, ...event })); },
  };
}

function mount({ count = 3, autoplay = '', preview = false, readyState = 'loading' } = {}) {
  const docListeners = {}, winListeners = {};
  const on = (store) => (type, fn, opts) => { (store[type] ||= []).push({ fn, once: opts?.once }); };
  const fire = (store, type, event) => { const list = store[type] || []; store[type] = list.filter((l) => !l.once); list.forEach((l) => l.fn(event)); };
  const document = { readyState, hidden: false, addEventListener: on(docListeners) };
  const window = { matchMedia: () => ({ matches: false }), addEventListener: on(winListeners), __MERQA_PREVIEW__: preview ? {} : undefined };
  let Slideshow = null;
  class HTMLElement {}
  Object.assign(HTMLElement.prototype, node());
  runInNewContext(source, {
    window, document, HTMLElement, Element: Object, AbortController, Number, Math, String, Boolean,
    customElements: { get: () => Slideshow, define: (_, c) => { Slideshow = c; } },
    getComputedStyle: () => ({ direction: 'ltr' }),
    setInterval: () => 1, clearInterval() {},
  });
  const frame = Object.assign(new Slideshow(), node());
  frame.dataset.autoplay = autoplay;
  const slides = Array.from({ length: count }, () => {
    const slide = node();
    slide.parentElement = frame;
    slide.closest = (s) => (s === '[data-slide]' ? slide : null);
    return slide;
  });
  const next = node();
  frame.querySelectorAll = (s) => (s === ':scope > [data-slide]' ? slides : []);
  frame.querySelector = (s) => (s === '[data-slideshow-next]' ? next : null);
  frame.closest = () => null;
  frame.connectedCallback();
  const ready = () => slides.flatMap((slide, i) => (slide.hasAttribute('data-ready') || slide.classList.contains('is-active') ? [i] : []));
  return {
    frame, slides, next, ready,
    active: () => slides.findIndex((slide) => slide.classList.contains('is-active')),
    load: () => { document.readyState = 'complete'; fire(winListeners, 'load', {}); },
    select: (i) => fire(docListeners, 'merqa:block:select', { target: slides[i] }),
  };
}

test('later slides wait until the page has loaded and autoplay will show them', () => {
  const show = mount({ autoplay: '5' });
  assert.deepEqual(show.ready(), [0], 'a later slide is ready while the page is still loading');
  show.load();
  assert.deepEqual(show.ready(), [0, 1], 'autoplay can show the second slide before its image loads');
  show.next.fire('click');
  assert.equal(show.active(), 1);
  assert.deepEqual(show.ready(), [0, 1, 2], 'the slide after the shown one is not readied');
});

test('without autoplay a later slide is readied when the shopper reaches for the slideshow', () => {
  const show = mount({ readyState: 'complete' });
  assert.deepEqual(show.ready(), [0]);
  show.frame.fire('pointerenter');
  assert.deepEqual(show.ready(), [0, 1, 2], 'next and previous (wrapping) slides are readied on approach');
  const keys = mount({ count: 4, readyState: 'complete' });
  keys.frame.fire('focusin', { target: keys.frame });
  assert.deepEqual(keys.ready(), [0, 1, 3]);
});

test('the theme editor shows every slide and selects a slide that was never shown', () => {
  const show = mount({ count: 4 });
  show.select(2);
  assert.equal(show.active(), 2);
  assert.ok(show.slides[2].hasAttribute('data-ready'), 'a selected slide stays skipped');
  const editor = mount({ count: 3, preview: true });
  assert.deepEqual(editor.ready(), [0, 1, 2], 'editor preview skips slides the merchant may hover or select');
  assert.ok(editor.slides.every((slide) => slide.hasAttribute('data-ready')));
});

test('horizontal touch swipes switch slides, vertical and interrupted gestures do not', () => {
  const { frame, active } = mount({ count: 2 });
  const touch = { pointerId: 1, isPrimary: true, pointerType: 'touch', clientX: 120, clientY: 100 };
  const start = () => frame.fire('pointerdown', touch);
  const end = (clientX, clientY = 110) => frame.fire('pointerup', { ...touch, clientX, clientY });
  start();
  end(60, 220);
  assert.equal(active(), 0);
  start();
  frame.fire('pointercancel', touch);
  end(20);
  assert.equal(active(), 0);
  start();
  end(20);
  assert.equal(active(), 1);
  start();
  end(220);
  assert.equal(active(), 0);
});
