import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
// The layout loads shopping-model.js before every theme script; its money formatter is the page's.
const shopping = () => { const w = {}; runInNewContext(readFileSync(new URL('./theme/assets/shopping-model.js', import.meta.url), 'utf8'), { window: w, AbortController, setTimeout, clearTimeout }); return w.MerqaShopping; };

const source = readFileSync(new URL('./theme/assets/recent.js', import.meta.url), 'utf8');
function model(initial, failing = false) {
  const storage = new Map(initial ? [['merqa:recent', initial]] : []);
  const window = {};
  runInNewContext(source, { window, document: { querySelector: () => null, querySelectorAll: () => [], addEventListener() {} }, location: { origin: 'https://shop.example', href: 'https://shop.example/' }, URL, JSON,
    localStorage: { getItem: (k) => { if (failing) throw new Error('blocked'); return storage.get(k) ?? null; }, setItem: (k, v) => { if (failing) throw new Error('blocked'); storage.set(k, v); } } });
  return { recent: window.MerqaRecent, storage };
}

test('recently viewed keeps a bounded list of same-origin product paths', () => {
  const { recent, storage } = model(JSON.stringify(['/products/old', 'https://evil.example/products/x', 42, '/product/invalid/', '/products/invalid/', '/products/old']));
  assert.deepEqual([...recent.list()], ['/products/old'], 'stored foreign, malformed and duplicate entries are dropped');
  recent.record('https://shop.example/products/a?variant=3#reviews');
  recent.record('https://other.example/products/b');
  recent.record('javascript:alert(1)');
  for (let i = 0; i < 20; i++) recent.record(`https://shop.example/products/p${i}`);
  recent.record('https://shop.example/products/a');
  const list = [...recent.list()];
  assert.equal(list.length, 12);
  assert.equal(list[0], '/products/a', 'newest first, query and fragment removed, no duplicate');
  assert.ok(list.every((path) => path.startsWith('/') && !path.startsWith('//')));
  assert.deepEqual([...recent.list('/products/a')], list.slice(1), 'the current product is excluded');
  assert.equal(JSON.parse(storage.get('merqa:recent')).length, 12);
  const blocked = model(null, true).recent;
  blocked.record('https://shop.example/products/a');
  assert.deepEqual([...blocked.list()], [], 'unavailable storage is not an error');
});

test('recent paths deduplicate products and resolve in the current market and locale', () => {
 const storage = new Map([['merqa:recent', JSON.stringify(['/products/cable', '/eu/de/products/cable', '/uk/products/mug'])]])
 const window={};
 runInNewContext(source,{window,document:{body:{dataset:{cartUrl:'/eu/de/cart'}},querySelector:()=>null,querySelectorAll:()=>[],addEventListener(){}},location:{origin:'https://shop.example',href:'https://shop.example/eu/de/'},URL,JSON,localStorage:{getItem:k=>storage.get(k)??null,setItem:(k,v)=>storage.set(k,v)}})
 assert.deepEqual([...window.MerqaRecent.list()],['/eu/de/products/cable','/eu/de/products/mug'])
 window.MerqaRecent.record('/products/cable?variant=7')
 assert.deepEqual([...window.MerqaRecent.list()],['/eu/de/products/cable','/eu/de/products/mug'])
})

// The section (sections/recently-viewed.liquid) stays out of sight until it has
// products, and a browser never reports an element without layout (hidden, or
// inside a hidden element) as intersecting: the watcher must observe something
// that is laid out, or the products never load.
const markup = readFileSync(new URL('./theme/sections/recently-viewed.liquid', import.meta.url), 'utf8');
const openingTag = (attr) => markup.match(new RegExp(`<[a-z]+\\b[^>]*\\b${attr}\\b[^>]*>`))?.[0] || '';
const hiddenIn = (tag) => /\shidden(?=[\s>])/.test(tag);

test('recent products load when the section nears the viewport', async () => {
  const storage = new Map([['merqa:recent', JSON.stringify(['/products/a', '/products/b'])]]);
  const requests = [];
  let callback = null;
  const observed = new Set();
  const filled = [];
  const list = { replaceChildren: (...cards) => filled.push(...cards) };
  // The element that shows the products, and the element the script finds.
  const content = { hidden: hiddenIn(openingTag('data-recent-content') || openingTag('data-recently-viewed')) };
  const section = { dataset: { limit: '4' }, hidden: hiddenIn(openingTag('data-recently-viewed')), parent: null,
    querySelector: (s) => (s === '[data-recent-list]' ? list : s === '[data-recent-content]' ? content : null) };
  if (openingTag('data-recent-content')) content.parent = section;
  const laidOut = (el) => { for (let node = el; node; node = node.parent) if (node.hidden) return false; return true; };
  // The browser reports a nearby element, only when it has layout.
  const scrollNear = () => callback([...observed].map((target) => ({ target, isIntersecting: laidOut(target) })), { unobserve: (el) => observed.delete(el) });
  const element = () => ({ append () {}, style: {} });
  const product = (title) => `<script data-quick-product-json>${JSON.stringify({ title, variants: [{ price: 1200 }], currency: 'EUR' })}</script>`;
  runInNewContext(source, {
    window: { MerqaShopping: shopping() },
    document: { querySelector: () => null, querySelectorAll: (s) => (s === '[data-recently-viewed]' ? [section] : []), addEventListener() {}, createElement: element, documentElement: { lang: 'en' } },
    location: { origin: 'https://shop.example', href: 'https://shop.example/products/c' },
    URL, JSON, Promise, Intl, Number, Math,
    localStorage: { getItem: (k) => storage.get(k) ?? null, setItem: (k, v) => storage.set(k, v) },
    AbortSignal: { timeout: () => undefined },
    DOMParser: class { parseFromString (html) { const json = html.match(/>(.*)<\/script>/)?.[1]; return { querySelector: () => (json ? { textContent: json } : null) }; } },
    IntersectionObserver: class { constructor (fn) { callback = fn; } observe (el) { observed.add(el); } unobserve (el) { observed.delete(el); } },
    fetch: async (path) => { requests.push(path); return { ok: true, url: `https://shop.example${path}`, text: async () => product(path) }; },
  });
  await new Promise(setImmediate);
  assert.equal(requests.length, 0, 'product pages were fetched before the section was near');
  assert.ok(!laidOut(content), 'the empty section is shown before it has products');
  assert.equal(observed.size, 1);
  scrollNear();
  await new Promise(setImmediate);
  assert.deepEqual(requests, ['/products/a', '/products/b'], 'the section never loaded its products when it came near');
  assert.equal(filled.length, 2);
  assert.ok(laidOut(content), 'the filled section stays hidden');
  assert.equal(observed.size, 0, 'the section is still watched after loading');
});

test('recently viewed shows nothing when the visitor has no other products', async () => {
  let callback = null;
  const observed = new Set();
  const content = { hidden: true };
  const section = { dataset: {}, hidden: false, querySelector: (s) => (s === '[data-recent-list]' ? { replaceChildren () {} } : s === '[data-recent-content]' ? content : null) };
  const requests = [];
  runInNewContext(source, {
    window: { MerqaShopping: shopping() },
    document: { querySelector: () => null, querySelectorAll: (s) => (s === '[data-recently-viewed]' ? [section] : []), addEventListener() {} },
    location: { origin: 'https://shop.example', href: 'https://shop.example/' },
    URL, JSON, Promise,
    localStorage: { getItem: () => null, setItem () {} },
    IntersectionObserver: class { constructor (fn) { callback = fn; } observe (el) { observed.add(el); } unobserve (el) { observed.delete(el); } },
    fetch: async (path) => { requests.push(path); return { ok: false }; },
  });
  callback([...observed].map((target) => ({ target, isIntersecting: true })), { unobserve: (el) => observed.delete(el) });
  await new Promise(setImmediate);
  assert.deepEqual(requests, []);
  assert.equal(content.hidden, true, 'an empty section is shown');
});

test('required market recent history stays unread until marketing consent', () => {
 let grant=false, reads=0,writes=0
 const window={__MERQA_PREVIEW__:true,MerqaConsent:{get:()=>({mode:'required',decided:grant,marketing:grant})}}
 runInNewContext(source,{window,document:{body:{dataset:{}}},location:{origin:'https://shop.test'},URL,localStorage:{getItem(){reads++;return null},setItem(){writes++}}})
 const visit=()=>{window.MerqaRecent.list();window.MerqaRecent.record('/products/tee')}
 visit();assert.equal(reads+writes,0)
 grant=true;visit();assert.equal(reads,2);assert.equal(writes,1)
 grant=false;visit();assert.equal(reads,2);assert.equal(writes,1)
})
