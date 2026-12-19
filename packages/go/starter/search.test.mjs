import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
// The layout loads shopping-model.js before every theme script; its money formatter is the page's.
const shopping = () => { const w = {}; runInNewContext(readFileSync(new URL('./theme/assets/shopping-model.js', import.meta.url), 'utf8'), { window: w, AbortController, setTimeout, clearTimeout }); return w.MerqaShopping; };
const source = readFileSync(new URL('./theme/assets/search.js', import.meta.url), 'utf8');
const settle = () => new Promise(setImmediate);
function browser(formData = {}) {
  const listeners = {}, calls = [], timers = new Map(); let n = 0;
  const element = () => ({ children: [], dataset: {}, textContent: '', hidden: false, setAttribute() {}, append(...items) { this.children.push(...items); }, replaceChildren(...items) { this.children = items; } });
  const input = { ...element(), value: '', addEventListener: (name, fn) => listeners[name] = fn };
  const list = element(), status = element();
  const form = { dataset: { labelNoResults: 'No results', labelError: 'Use search', ...formData }, querySelector: s => s === '[data-search-input]' ? input : s === '[data-search-suggestions]' ? list : status };
  const document = { querySelector: () => null, querySelectorAll: s => s === '[data-predictive-search]' ? [form] : [], addEventListener() {}, createElement: tag => ({ ...element(), tag }), createTextNode: text => ({ text }), body: { dataset: { market: 'eu', locale: 'fr' }, append() {} } };
  runInNewContext(source, { window: { MerqaShopping: shopping() }, document, URL, URLSearchParams, AbortController, location: { origin: 'http://shop.localhost', href: 'http://shop.localhost/eu/fr/search', pathname: '/eu/fr/search', search: '' }, localStorage: { getItem: () => null }, setTimeout: fn => { timers.set(++n,fn); return n; }, clearTimeout: id => timers.delete(id), fetch: (path, options) => {
    if (path.includes('/wishlist')) return Promise.resolve({ ok: false, status: 503, json: async () => ({}) });
    return new Promise(resolve => calls.push({ path, options, resolve: data => resolve({ ok: true, json: async () => ({ data: { products: data } }) }) }));
  } });
  return { form, input, list, status, calls, type(value) { input.value=value; listeners.input?.({}); }, flush() { for(const fn of timers.values()) fn(); timers.clear(); } };
}
test('predictive search ignores superseded responses and keeps market context', async () => {
  const b=browser(); b.type('Sh'); b.flush(); b.type('Shirt'); b.flush();
  assert.equal(b.calls.length,2);
  assert.equal(new URL(b.calls[1].path,'http://shop.localhost').searchParams.get('market'),'eu');
  assert.equal(JSON.parse(b.calls[1].options.body).prefix,true);
  b.calls[1].resolve([{title:'Shirt',url:'/eu/fr/products/shirt'}]); await settle();
  b.calls[0].resolve([{title:'Old',url:'/products/old'}]); await settle();
  assert.equal(b.list.children[0].children[0].textContent,'Shirt');
  b.type(''); assert.equal(b.list.hidden,true);
});
test('predictive search only links same-origin public paths', async () => {
  const b=browser(); b.type('Sh'); b.flush(); assert.equal(b.calls.length,1);
  b.calls[0].resolve([{title:'Bad',url:'javascript:alert(1)'},{title:'Outside',url:'https://other.example/'},{title:'Good',url:'/products/good'}]);await settle();
  assert.equal(b.list.children.length,1);assert.equal(b.list.children[0].children[0].textContent,'Good');
});
test('search drawer queries products with the current market and locale and drops superseded responses', async () => {
  const b=browser({richResults:'', currency:'EUR', currencyDecimals:'2'}); b.type('La'); b.flush(); b.type('Lamp'); b.flush();
  assert.equal(b.calls.length,2);
  const query=new URL(b.calls[1].path,'http://shop.localhost').searchParams;
  assert.equal(query.get('market'),'eu'); assert.equal(query.get('locale'),'fr');
  b.calls[1].resolve([{title:'Lamp',url:'/eu/fr/products/lamp',price_min:2500,images:[{src:'https://media.example.com/lamp.jpg',alt:'Lamp'}]},{title:'Bare',url:'/eu/fr/products/bare',price_min:900,images:[{src:'javascript:alert(1)'}]}]); await settle();
  b.calls[0].resolve([{title:'Old',url:'/products/old'}]); await settle();
  assert.equal(b.list.children.length,2);
  const [link,image,price]=b.list.children[0].children;
  assert.equal(link.textContent,'Lamp');
  assert.equal(image.src,'https://media.example.com/lamp.jpg');
  assert.match(price.textContent,/25[.,]00/);
  assert.equal(b.list.children[1].children.some(child=>child.src),false,'unsafe image URLs are dropped');
});
test('search drawer moves idle → loading → results or empty, and back to idle when cleared', async () => {
  const b=browser({richResults:''});
  b.type('Li'); assert.equal(b.form.dataset.state,'loading');
  b.flush(); b.calls[0].resolve([{title:'Linen',url:'/products/linen'}]); await settle();
  assert.equal(b.form.dataset.state,'results');
  b.type('Lix'); b.flush(); b.calls[1].resolve([]); await settle();
  assert.equal(b.form.dataset.state,'empty');
  b.type(''); assert.equal(b.form.dataset.state,'idle');
});
test('predictive search supports multi-token queries', async () => {
  const b = browser({ richResults: '', currency: 'USD', currencyDecimals: '2' });
  b.type('red sh');
  b.flush();
  assert.equal(b.calls.length, 1);
  assert.deepEqual(JSON.parse(b.calls[0].options.body), { search: 'red sh', prefix: true, per_page: 6 });
  b.calls[0].resolve([{ title: 'Red Cotton Shirt', url: '/eu/fr/products/red-cotton-shirt', price_min: 1500 }]);
  await settle();
  assert.equal(b.list.children.length, 1);
  assert.equal(b.list.children[0].children[0].textContent, 'Red Cotton Shirt');
});
test('filter changes rebuild the products query and keep the url shareable', async () => {
  const window = {};
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), { window, document: { querySelectorAll: () => [], addEventListener() {} }, URL, URLSearchParams, AbortController, location: { origin: 'http://shop.localhost', href: 'http://shop.localhost/shop/' } });
  const catalog = window.MerqaCatalog;
  assert.equal(catalog.url('/shop/?page=4', [['q', ' tee '], ['filter.v.option.color', 'Blue'], ['filter.v.option.color', 'Red, dark'], ['filter.p.m.custom.organic', '1'], ['filter.v.price.gte', ''], ['filter.v.price.lte', '40'], ['page', '3']]),
    '/shop/?q=tee&filter.v.option.color=Blue&filter.v.option.color=Red%2C+dark&filter.p.m.custom.organic=1&filter.v.price.lte=40', 'empty values and the page are dropped; repeated values kept in order, a comma inside a value escaped');
  assert.equal(catalog.url('https://evil.example/x', [['q', 'a']]), null, 'only same-origin catalog URLs');
  const loads = [], applied = [], navigated = [];
  const deferred = () => { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; };
  const controller = catalog.controller({
    load: (url) => { const d = deferred(); loads.push({ url, ...d }); return d.promise; },
    apply: (html, url) => applied.push([html, url]),
    navigate: (url) => navigated.push(url),
  });
  controller.change('/shop/?q=a');
  controller.change('/shop/?q=ab');
  loads[1].resolve('<b>ab</b>'); await new Promise(setImmediate);
  loads[0].resolve('<b>a</b>'); await new Promise(setImmediate);
  assert.deepEqual(applied.map(([, url]) => url), ['/shop/?q=ab'], 'a superseded response never replaces newer results');
  controller.change('/shop/?q=x');
  loads[2].reject(new Error('offline')); await new Promise(setImmediate);
  assert.deepEqual([...navigated], ['/shop/?q=x'], 'a failed partial update falls back to loading the page');
});
// WEB-04: back and forward re-render the catalog for the restored URL without adding history entries.
test('back navigation re-renders the catalog without pushing history', async () => {
  const window = {};
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), { window, document: { querySelectorAll: () => [], addEventListener() {} }, URL, URLSearchParams, AbortController, location: { origin: 'http://shop.localhost', href: 'http://shop.localhost/shop/' } });
  const applied = [];
  const controller = window.MerqaCatalog.controller({ load: async (url) => `<b>${url}</b>`, apply: (html, url, options) => applied.push([url, options.push]), navigate: () => {} });
  await controller.change('/shop/?q=a');
  await controller.change('/shop/', { push: false });
  assert.deepEqual(applied, [['/shop/?q=a', true], ['/shop/', false]]);
});
// A page link starts the new page at the top of the list; filter changes and back/forward keep the scroll.
test('a page change asks for the top of the list, other changes keep the scroll', async () => {
  const window = {};
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), { window, document: { querySelectorAll: () => [], addEventListener() {} }, URL, URLSearchParams, AbortController, location: { origin: 'http://shop.localhost', href: 'http://shop.localhost/shop/' } });
  const applied = [];
  const controller = window.MerqaCatalog.controller({ load: async (url) => url, apply: (html, url, options) => applied.push([url, options.top]), navigate: () => {} });
  await controller.change('/shop/?filter.v.availability=1');
  await controller.change('/shop/page/2/', { top: true });
  await controller.change('/shop/', { push: false });
  assert.deepEqual(applied, [['/shop/?filter.v.availability=1', false], ['/shop/page/2/', true], ['/shop/', false]]);
});
// A typed end can fall between two slider steps (35.5 sits at 36): moving the other thumb must not round it.
test('a decimal range slider keeps the end the shopper did not move', () => {
  const window = {};
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), { window, document: { querySelectorAll: () => [], addEventListener() {} }, URL, URLSearchParams, AbortController, location: { origin: 'http://shop.localhost', href: 'http://shop.localhost/shop/' } });
  const range = (min, max, from, to) => {
    const fields = { '[data-range-min]': { value: from || min }, '[data-range-max]': { value: to || max }, '[data-price-min]': { value: from }, '[data-price-max]': { value: to } };
    const at = {};
    const wrap = { dataset: { min, max }, querySelector: (s) => fields[s], style: { setProperty: (name, value) => { at[name] = value; } } };
    return { at, low: fields['[data-range-min]'], high: fields['[data-range-max]'], from: fields['[data-price-min]'], to: fields['[data-price-max]'], sync: (source) => window.MerqaCatalog.syncRange(wrap, source) };
  };
  const r = range('27', '140', '', '35.5');
  r.high.value = '36'; r.low.value = '30'; r.sync(r.low);
  assert.deepEqual([r.from.value, r.to.value], ['30', '35.5']);
  r.low.value = '36'; r.sync(r.low);
  assert.deepEqual([r.from.value, r.to.value], ['35.5', '35.5'], 'a thumb stops at the other end');
  r.low.value = '27'; r.sync(r.low); r.high.value = '140'; r.sync(r.high);
  assert.deepEqual([r.from.value, r.to.value, r.at['--from'], r.at['--to']], ['', '', '0%', '100%'], 'a thumb at its end sets no limit');
  const decimal = range('0.1', '0.9', '0.25', '');
  decimal.sync(decimal.from);
  assert.deepEqual([decimal.low.value, decimal.high.value], ['0.25', '0.9'], 'typed decimals reach the slider unrounded');
});
test('predictive results mark the typed words inside the title', async () => {
  const b = browser({ richResults: '' });
  b.type('red sh'); b.flush();
  b.calls[0].resolve([{ title: 'Red Cotton Shirt (a.b)', url: '/products/red' }]); await settle();
  const link = b.list.children[0].children[0];
  assert.equal(link.textContent, 'Red Cotton Shirt (a.b)', 'the link keeps the whole title');
  assert.deepEqual(link.children.map((part) => part.tag === 'mark' ? `[${part.textContent}]` : part.text), ['[Red]', ' Cotton ', '[Sh]', 'irt (a.b)']);
});

test('a product list with no collection shows the store products instead of example cards', async () => {
  const slots = [0, 1, 2].map(() => ({ replaceChildren(node) { this.node = node; }, removeAttribute() { this.filled = true; }, remove() { this.removed = true; } }));
  const section = { dataset: { fillProducts: '/shop/' }, querySelectorAll: (s) => s === '[data-placeholder-card]' ? slots : [] };
  const cards = ['tee', 'mug'];
  const fetched = [];
  const window = { MerqaShopping: { timeoutSignal: () => undefined } };
  const events = [];
  const document = { querySelectorAll: (s) => s === '[data-fill-products]' ? [section] : [], addEventListener() {}, importNode: (node) => ({ copy: node }),
    dispatchEvent(event) { events.push([event.type, event.detail?.root, slots.filter((slot) => slot.node).length]); } };
  class DOMParser { parseFromString() { return { querySelectorAll: (s) => s === '[data-catalog] .pcard' ? cards : [] }; } }
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), { window, document, DOMParser, URL, URLSearchParams, AbortController, CustomEvent,
    location: { origin: 'http://shop.localhost', href: 'http://shop.localhost/' },
    fetch: async (url) => { fetched.push(url); return { ok: true, url: 'http://shop.localhost/shop/', text: async () => '<html></html>' }; } });
  await new Promise(setImmediate); await new Promise(setImmediate);
  assert.deepEqual(fetched, ['/shop/']);
  assert.deepEqual(slots.map((slot) => slot.node?.copy), ['tee', 'mug', undefined]);
  assert.equal(slots[2].removed, true, 'a store with fewer products shows only those');
  assert.deepEqual(events, [['merqa:content', section, 2]], 'the new cards announce themselves once, after they are in the page');
});

// The hearts and quick-add buttons of a replaced grid are set up by the merqa:content listeners.
test('a replaced catalog grid announces its new content and keeps its own event', async () => {
  const events = [];
  const on = {};
  const part = { dataset: { catalogPart: 'grid' }, replaceChildren(...nodes) { this.nodes = nodes; } };
  const root = { dataset: { catalog: 'main' }, setAttribute() {}, removeAttribute() {}, addEventListener: (type, listener) => { on[type] = listener; },
    querySelectorAll: (s) => s === '[data-catalog-part]' ? [part] : [], querySelector: () => null };
  const document = { activeElement: null, querySelectorAll: (s) => s === '[data-catalog]' ? [root] : [], addEventListener() {},
    dispatchEvent(event) { events.push([event.type, event.detail?.root, part.nodes]); } };
  const next = { querySelector: () => ({ childNodes: ['new card'] }) };
  class DOMParser { parseFromString() { return { querySelector: () => next }; } }
  class FormData { entries() { return [['sort_by', 'title-ascending']]; } }
  const window = { MerqaShopping: { timeoutSignal: () => undefined }, addEventListener() {} };
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), { window, document, DOMParser, FormData, URL, URLSearchParams, AbortController, CustomEvent, setTimeout, clearTimeout,
    history: { pushState() {} }, location: { origin: 'http://shop.localhost', href: 'http://shop.localhost/shop/', assign() { throw new Error('navigated'); } },
    fetch: async () => ({ ok: true, url: 'http://shop.localhost/shop/', text: async () => '<html></html>' }) });
  const form = { action: 'http://shop.localhost/shop/', querySelectorAll: () => [] };
  on.change({ target: { closest: (s) => s === '[data-catalog-form]' ? form : null, matches: () => false } });
  await new Promise(setImmediate); await new Promise(setImmediate);
  assert.deepEqual(events, [['merqa:catalog:updated', undefined, ['new card']], ['merqa:content', root, ['new card']]]);
});
