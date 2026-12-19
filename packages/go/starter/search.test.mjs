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

test('history navigation cancels a pending price filter and keeps the new request busy', async () => {
  const on = {}, timers = new Set(), requests = [];
  const listen = (type, handler) => { on[type] = handler; };
  const root = { addEventListener: listen, setAttribute() { this.busy = true; }, removeAttribute() { this.busy = false; } };
  const form = { action: '/shop/' };
  const target = { closest: s => s === '[data-catalog-form]' ? form : null, matches: () => true };
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), {
    document: { querySelectorAll: s => s === '[data-catalog]' ? [root] : [], addEventListener() {} },
    window: { addEventListener: listen, MerqaShopping: { timeoutSignal: (_, signal) => signal } },
    location: new URL('https://store.test/shop/?page=2'), URL, URLSearchParams, AbortController,
    FormData: class { entries() { return [['min', '20']]; } },
    setTimeout(fn) { timers.add(fn); return fn; }, clearTimeout(fn) { timers.delete(fn); },
    fetch: (url, { signal }) => new Promise((resolve, reject) => {
      requests.push(url);
      signal.addEventListener('abort', () => reject(signal.reason));
    }),
  });
  on.input({ target });
  on.popstate();
  for (const run of timers) run();
  assert.deepEqual(requests, ['/shop/?page=2']);
  on.popstate();
  await new Promise(setImmediate);
  assert.equal(root.busy, true, 'an aborted fetch must not clear the next request’s busy state');
});

test('home sections share a listing per scan, and a section the editor reloads in place fills again', async () => {
  let reads = 0, parses = 0, reload;
  const shown = [];
  const section = () => {
    const slot = { example: true, replaceChildren(card) { shown.push(card); }, removeAttribute() { this.example = false; } };
    return { slot, dataset: { fillProducts: '/shop/' }, querySelectorAll: () => slot.example ? [slot] : [] };
  };
  const sections = [section(), section()];
  const scope = { querySelectorAll: s => s === '[data-fill-products]' ? sections : [] };
  const document = {
    ...scope, importNode: card => ({ ...card }), dispatchEvent() {},
    addEventListener(type, fn) { if (type === 'merqa:section:load') reload = fn; },
  };
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), {
    window: { MerqaShopping: { timeoutSignal() {} } }, document, location: new URL('https://store.test/'), URL, CustomEvent,
    fetch: async () => new Response(String(++reads)),
    DOMParser: class { parseFromString(id) { parses++; return { querySelectorAll: () => [{ id }] }; } },
  });
  await new Promise(setImmediate);
  assert.equal(reads, 1);
  assert.equal(parses, 1);
  assert.notEqual(shown[0], shown[1]);
  // The editor merges a reloaded section into the page: the same elements, with their example cards back.
  for (const { slot } of sections) slot.example = true;
  reload({ target: scope });
  await new Promise(setImmediate);
  assert.deepEqual(shown.map(card => card.id), ['1', '1', '2', '2']);
});

// A catalog whose filter part holds the given controls. Every answer swaps in new controls, as a fetched page does;
// a control that leaves the page loses the focus, and a new text field starts with its caret at 0.
function catalogPage(controls) {
  const on = {}, timers = new Set(), requests = [], navigated = [];
  const listen = (type, handler) => { on[type] = handler; };
  const form = { action: '/shop/', querySelectorAll: () => [] };
  let shown = [];
  const document = { activeElement: null, addEventListener() {}, dispatchEvent() {},
    querySelectorAll: (s) => s === '[data-catalog]' ? [root] : [], getElementById: (id) => shown.find((control) => control.id === id) ?? null };
  const control = (props) => ({ ...props, focus() { document.activeElement = this; },
    closest: (s) => s === '[data-catalog-form]' ? form : null, matches: (s) => s === 'input[inputmode="decimal"]' ? props.selectionStart !== null : false });
  const price = (id, value) => control({ id, name: id, value, selectionStart: 0, selectionEnd: 0, selectionDirection: 'none',
    // As in the DOM: an offset past the value stops at its end.
    setSelectionRange(start, end, direction) { Object.assign(this, { selectionStart: Math.min(start, this.value.length), selectionEnd: Math.min(end, this.value.length), selectionDirection: direction }); } });
  const checkbox = (id) => control({ id, selectionStart: null, selectionEnd: null, setSelectionRange() { throw new Error('InvalidStateError'); } });
  const part = { dataset: { catalogPart: 'facets-side' }, replaceChildren(...nodes) { if (shown.includes(document.activeElement)) document.activeElement = null; shown = nodes; } };
  const root = { busy: false, dataset: { catalog: 'main' }, addEventListener: listen, setAttribute() { this.busy = true; }, removeAttribute() { this.busy = false; },
    querySelectorAll: (s) => s === '[data-catalog-part]' ? [part] : [], querySelector: () => null };
  part.replaceChildren(...controls({ price, checkbox }));
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), {
    document, window: { addEventListener: listen, MerqaShopping: { timeoutSignal: (_, signal) => signal } },
    location: Object.assign(new URL('https://store.test/shop/'), { assign: (url) => navigated.push(url) }), history: { pushState() {} },
    URL, URLSearchParams, AbortController, CustomEvent,
    FormData: class { entries() { return shown.filter((item) => item.name && item.value).map((item) => [item.name, item.value]); } },
    // The fetched page is its new controls: the parser hands them to the part.
    DOMParser: class { parseFromString(nodes) { return { querySelector: () => ({ querySelector: () => ({ childNodes: nodes }) }) }; } },
    setTimeout(fn) { timers.add(fn); return fn; }, clearTimeout(fn) { timers.delete(fn); },
    fetch: (url, { signal }) => new Promise((resolve, reject) => {
      signal.addEventListener('abort', () => reject(signal.reason));
      requests.push({ url, signal, answer: async (...nodes) => { resolve({ ok: true, text: async () => nodes }); await new Promise(setImmediate); } });
    }),
  });
  return { document, root, requests, navigated, price, checkbox, popstate: () => on.popstate(), change: (target) => on.change({ target }),
    pause() { for (const run of [...timers]) { timers.delete(run); run(); } },
    type(field, value, at = value.length) { Object.assign(field, { value, selectionStart: at, selectionEnd: at }); on.input({ target: field }); } };
}

test('a price filter that refreshes mid-edit leaves the caret and the selection where the shopper had them', async () => {
  const page = catalogPage(({ price }) => [price('side-from', ''), price('side-to', '')]);
  const from = page.document.getElementById('side-from');
  from.focus();
  page.type(from, '125');
  page.pause();
  assert.deepEqual(page.requests.map((request) => request.url), ['/shop/?side-from=125']);
  // Arrow keys move the caret without an input event.
  from.selectionStart = from.selectionEnd = 1;
  await page.requests[0].answer(page.price('side-from', '125'), page.price('side-to', '900'));
  const again = page.document.activeElement;
  assert.notEqual(again, from, 'the field is the fetched one');
  assert.deepEqual([again.id, again.value, again.selectionStart, again.selectionEnd], ['side-from', '125', 1, 1], 'the next digit lands where the caret was');

  // Tab selects the next field whole: typing must still replace it after a refresh.
  const to = page.document.getElementById('side-to');
  to.focus();
  Object.assign(to, { selectionStart: 0, selectionEnd: 3, selectionDirection: 'backward' });
  page.popstate();
  await page.requests[1].answer(page.price('side-from', '125'), page.price('side-to', '900'));
  const next = page.document.activeElement;
  assert.notEqual(next, to);
  assert.deepEqual([next.id, next.selectionStart, next.selectionEnd, next.selectionDirection], ['side-to', 0, 3, 'backward']);
  assert.deepEqual(page.navigated, []);
});

test('a price the server answers differently is shown as answered, with the caret inside it', async () => {
  const page = catalogPage(({ price }) => [price('side-from', '')]);
  const from = page.document.getElementById('side-from');
  from.focus();
  page.type(from, '20 ');
  page.pause();
  await page.requests[0].answer(page.price('side-from', '20'));
  const again = page.document.activeElement;
  assert.deepEqual([again.value, again.selectionStart, again.selectionEnd], ['20', 2, 2]);
});

test('typing on while a price filter loads drops that answer and filters once more with the whole price', async () => {
  const page = catalogPage(({ price }) => [price('side-from', '')]);
  const from = page.document.getElementById('side-from');
  from.focus();
  page.type(from, '2');
  page.pause();
  page.type(from, '20');
  assert.equal(page.requests[0].signal.aborted, true);
  assert.equal(page.root.busy, false, 'nothing loads while the shopper types');
  await new Promise(setImmediate);
  assert.equal(page.document.activeElement, from, 'the field under the caret stays');
  page.pause();
  assert.deepEqual(page.requests.map((request) => request.url), ['/shop/?side-from=2', '/shop/?side-from=20']);
  await page.requests[1].answer(page.price('side-from', '20'));
  assert.deepEqual([page.document.activeElement.value, page.document.activeElement.selectionStart, page.root.busy], ['20', 2, false]);
  assert.deepEqual(page.navigated, []);
});

test('a focused checkbox gets the focus back after a refresh and no caret', async () => {
  const page = catalogPage(({ checkbox }) => [checkbox('side-filter-1-1')]);
  const box = page.document.getElementById('side-filter-1-1');
  box.focus();
  page.change(box);
  await page.requests[0].answer(page.checkbox('side-filter-1-1'));
  assert.notEqual(page.document.activeElement, box);
  assert.equal(page.document.activeElement.id, 'side-filter-1-1');
  assert.deepEqual(page.navigated, [], 'a control without a caret must not fail the update into a page load');
});
