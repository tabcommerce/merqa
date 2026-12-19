import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';

// Marketing section behavior (assets/components.js) at its browser boundary.
const source = readFileSync(new URL('./theme/assets/components.js', import.meta.url), 'utf8');

function load({ cookie = '', stored = {}, preview = false, openDialog = null } = {}) {
  const defined = {}, events = [], timers = [], listeners = {};
  const storage = { ...stored };
  class HTMLElement {
    constructor() { this.listeners = {}; this.dataset = {}; this.hidden = true; this.style = { setProperty: (k, v) => { this.style[k] = v; } }; }
    addEventListener(name, fn) { this.listeners[name] = fn; }
    classList = { add: () => {}, toggle: () => {} };
  }
  const document = {
    cookie,
    documentElement: { addEventListener() {}, removeEventListener() {} },
    addEventListener(name,fn) { listeners[name]=fn; }, removeEventListener() {},
    querySelector: (s) => (s === 'dialog[open]' ? openDialog : null),
    querySelectorAll: () => [],
    dispatchEvent: (event) => events.push(event),
  };
  const window = { __MERQA_PREVIEW__: preview ? {} : undefined, parent: preview ? {} : undefined, matchMedia: () => ({ matches: false }) };
  window.window = window;
  runInNewContext(source, {
    window, document, HTMLElement, CustomEvent: class { constructor(type, init) { this.type = type; this.detail = init?.detail; } },
    customElements: { get: (n) => defined[n], define: (n, c) => { defined[n] = c; } },
    localStorage: { getItem: (k) => storage[k] ?? null, setItem: (k, v) => { storage[k] = v; } },
    setTimeout: (fn, ms) => { timers.push({ fn, ms }); return timers.length; }, clearTimeout: () => {},
    getComputedStyle: () => ({ direction: 'ltr' }), CSS: { supports: () => true }, IntersectionObserver: class {}, Date, Number, String, Boolean, Math, Infinity,
  });
  return { defined, events, timers, storage, window, listeners };
}

test('the privacy banner asks once and hands the choice to the analytics runtime', () => {
  const { defined, events, storage } = load();
  const banner = new defined['merqa-privacy']();
  banner.connectedCallback();
  assert.equal(banner.hidden, false, 'shown without a remembered choice');
  banner.listeners.click({ target: { closest: () => ({ dataset: { privacy: 'decline' } }) } });
  assert.equal(events[0].type, 'merqa:consent');
  assert.equal(events[0].detail.granted, false);
  assert.equal(storage['merqa-privacy'], 'denied');
  assert.equal(banner.hidden, true);

  for (const remembered of [{ cookie: 'a=1; merqa_tracking=granted' }, { stored: { 'merqa-privacy': 'granted' } }]) {
    const again = load(remembered);
    const next = new again.defined['merqa-privacy']();
    next.connectedCallback();
    assert.equal(next.hidden, true, 'a remembered choice is not asked again');
  }
});

test('the newsletter popup waits, respects the snooze period and never stacks on a dialog', () => {
  const dialog = () => ({ id: 'popup-s', open: false, addEventListener() {}, showModal() { this.open = true; } });
  const fresh = load();
  const popup = new fresh.defined['merqa-popup']();
  popup.dataset = { delay: '5', days: '7', exit: 'false' };
  popup.querySelector = () => (popup.d ||= dialog());
  popup.connectedCallback();
  assert.equal(fresh.timers[0].ms, 5000);
  fresh.timers[0].fn();
  assert.equal(popup.d.open, true);

  const snoozed = load({ stored: { 'merqa-popup:popup-s': String(Date.now() + 86400000) } });
  const quiet = new snoozed.defined['merqa-popup']();
  quiet.dataset = { delay: '5', days: '7' };
  quiet.querySelector = () => dialog();
  quiet.connectedCallback();
  assert.equal(snoozed.timers.length, 0, 'closed within the period stays closed');

  const busy = load();
  const blocked = new busy.defined['merqa-popup']();
  blocked.dataset = { delay: '3', days: '7' };
  blocked.querySelector = () => (blocked.d ||= dialog());
  blocked.connectedCallback();
  const cart = { open: true };
  // Another dialog (the cart) opens before the timer fires.
  busy.timers[0].fn.call(null);
  assert.equal(blocked.d.open, true);
  const later = load({ openDialog: cart });
  const behind = new later.defined['merqa-popup']();
  behind.dataset = { delay: '3', days: '7' };
  behind.querySelector = () => (behind.d ||= dialog());
  behind.connectedCallback();
  assert.equal(later.timers.length, 0, 'does not schedule over an open dialog');
});

test('tabs select one panel and the compare slider follows its range', () => {
  const { defined } = load();
  const tab = (id) => ({ id, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; }, addEventListener() {}, focus() {} });
  const panel = () => ({ hidden: false, setAttribute() {} });
  const tabs = new defined['merqa-tabs']();
  const list = { hidden: true, setAttribute() {} };
  const t = [tab('a'), tab('b')], p = [panel(), panel()];
  tabs.querySelector = () => list;
  tabs.querySelectorAll = (s) => (s === '[data-tab]' ? t : p);
  tabs.connectedCallback();
  assert.equal(list.hidden, false);
  assert.deepEqual([t[0].attrs['aria-selected'], t[1].attrs['aria-selected']], ['true', 'false']);
  assert.deepEqual([p[0].hidden, p[1].hidden], [false, true]);
  tabs.select(1);
  assert.deepEqual([p[0].hidden, p[1].hidden], [true, false]);

  const compare = new defined['merqa-compare']();
  const range = { value: '30', addEventListener(name, fn) { this.fn = fn; } };
  compare.querySelector = () => range;
  compare.connectedCallback();
  assert.equal(compare.style['--pos'], '30%');
  range.value = '72'; range.fn();
  assert.equal(compare.style['--pos'], '72%');
});

test('an editor section refresh initializes the new content and rebinds retained slideshow and carousel controls', () => {
  const ui = readFileSync(new URL('./theme/assets/ui.js', import.meta.url), 'utf8');
  const document = new EventTarget();
  Object.assign(document, {
    documentElement: { classList: { add() {} } },
    body: { hasAttribute: () => false },
    getElementById: () => null,
    querySelector: () => null,
    querySelectorAll: () => [],
  });
  const callbacks = new Map();
  runInNewContext(ui.replace(/^export /gm, ''), {
    window: {}, HTMLElement: class {}, customElements: { define() {} },
    document, CustomEvent, WeakMap,
  });
  const revealed = new Set();
  const widgets = ['merqa-slideshow', 'merqa-carousel'].map(name => ({
    refresh: () => callbacks.set(name, 'current'),
  }));
  const section = {
    querySelector: () => null,
    querySelectorAll(selector) {
      if (selector === '[data-reveal-item]') return [{ classList: { add: value => revealed.add(value) } }];
      if (selector.includes('merqa-slideshow') && selector.includes('merqa-carousel')) return widgets;
      return [];
    },
  };
  const event = new Event('merqa:section:load');
  Object.defineProperty(event, 'target', { get: () => section });
  let replaced;
  document.addEventListener('merqa:content', e => { replaced = e.detail.root; });
  document.dispatchEvent(event);
  assert.equal(replaced, section);
  assert.ok(revealed.has('is-revealed'));
  assert.deepEqual([...callbacks.keys()].sort(), ['merqa-carousel', 'merqa-slideshow']);
});

test('newsletter prompt follows marketing permission without reloading', () => {
  const page=load(), popup=new page.defined['merqa-popup']();
  let marketing=false;
  page.window.MerqaConsent={get:()=>({mode:'required',marketing})};
  const dialog={id:'n',open:false,addEventListener(){},showModal(){this.open=true},close(){this.open=false}};
  popup.querySelector=()=>dialog;
  popup.connectedCallback();assert.equal(page.timers.length,0);
  marketing=true;page.listeners['merqa:consent-change']();
  page.timers[0].fn();assert.equal(dialog.open,true);
  marketing=false;page.listeners['merqa:consent-change']();assert.equal(dialog.open,false);
});

test('long product galleries reveal the selected mark in either direction and leave visible marks still', () => {
  let Carousel;
  runInNewContext(readFileSync(new URL('./theme/assets/carousel.js', import.meta.url), 'utf8'), {
    HTMLElement: class { toggleAttribute() {} },
    customElements: { get() {}, define(_, ctor) { Carousel = ctor; } },
    document: { activeElement: null },
  });
  for (const direction of [1, -1]) {
    const gallery = new Carousel();
    gallery.single = true;
    gallery.track = { clientWidth: 300, scrollWidth: 1800, scrollLeft: 0 };
    gallery.slides = Array.from({ length: 6 }, () => ({ toggleAttribute() {} }));
    let offset = 0;
    const marks = gallery.slides.map((_, i) => ({
      setAttribute(name, value) { this[name] = value; },
      getBoundingClientRect() {
        const left = (direction === 1 ? i : 2 - i) * 26 - offset;
        return { left, right: left + 26 };
      },
    }));
    gallery.dots = {
      clientWidth: 78, scrollWidth: 156, querySelectorAll: () => marks,
      getBoundingClientRect: () => ({ left: 0, right: 78 }),
      scrollBy({ left }) { offset = direction * Math.max(0, Math.min(78, (offset + left) * direction)); },
    };
    for (const index of [1, 5, 4, 0]) {
      Object.defineProperty(gallery, 'index', { configurable: true, value: index });
      const before = offset;
      gallery.sync();
      assert.deepEqual(marks.filter(mark => mark['aria-current'] === 'true'), [marks[index]]);
      const rect = marks[index].getBoundingClientRect();
      assert.ok(rect.left >= 0 && rect.right <= 78);
      if (index === 1 || index === 4) assert.equal(offset, before);
    }
  }
});

test('article sharing works without a product gallery, including the copy fallback', async () => {
  const ui = readFileSync(new URL('./theme/assets/ui.js', import.meta.url), 'utf8').replace(/^export /gm, '');
  const document = Object.assign(new EventTarget(), {
    documentElement: { classList: { add() {} } }, body: { hasAttribute: () => false, dataset: {} },
    getElementById: () => null, querySelector: () => null, querySelectorAll: () => [],
  });
  const status = {}, calls = [];
  const button = {
    dataset: { shareUrl: '/journal/story', shareTitle: 'Story', labelCopied: 'Copied' },
    closest: selector => selector === '[data-share]' ? button : null,
    parentElement: { querySelector: () => status },
  };
  const navigator = { share: ({ url, title }) => calls.push([url, title]), clipboard: { writeText: url => calls.push(url) } };
  runInNewContext(ui, { window: {}, document, navigator, location: new URL('https://store.test/'), URL,
    HTMLElement: class {}, customElements: { define() {} }, CustomEvent });
  const click = new Event('click');
  Object.defineProperty(click, 'target', { value: button });
  document.dispatchEvent(click);
  delete navigator.share;
  document.dispatchEvent(click);
  await new Promise(setImmediate);
  assert.deepEqual(calls, [['https://store.test/journal/story', 'Story'], 'https://store.test/journal/story']);
  assert.equal(status.textContent, 'Copied');
});
