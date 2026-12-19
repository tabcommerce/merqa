import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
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
  let shown = [];
  const words = () => shown.filter((item) => item.kind === 'search');
  // As a form does on reset: every control goes back to what its page was rendered with.
  // The filter groups (details) the shopper has open.
  const groups = [{ open: true }];
  const form = { action: '/shop/', get elements() { return shown; }, querySelectorAll: (s) => s === 'input[type="search"]' ? words() : s === 'details[open]' ? groups.filter((group) => group.open) : [],
    reset() { for (const item of shown) { if ('defaultValue' in item) item.value = item.defaultValue; if ('defaultChecked' in item) item.checked = item.defaultChecked; } } };
  const document = { activeElement: null, addEventListener() {}, dispatchEvent() {},
    querySelectorAll: (s) => s === '[data-catalog]' ? [root] : [], getElementById: (id) => shown.find((control) => control.id === id) ?? null };
  const kinds = { 'input[inputmode="decimal"]': 'price', '[type="search"]': 'search', 'input[type="range"]': 'range', '[type="checkbox"]': 'option' };
  const control = (kind, props) => ({ kind, ...props, focus() { document.activeElement = this; },
    closest: (s) => s === '[data-catalog-form]' ? form : null, matches: (s) => kinds[s] === kind });
  const text = (kind, id, name, value) => control(kind, { id, name, value, defaultValue: value, selectionStart: 0, selectionEnd: 0, selectionDirection: 'none',
    // As in the DOM: an offset past the value stops at its end.
    setSelectionRange(start, end, direction) { Object.assign(this, { selectionStart: Math.min(start, this.value.length), selectionEnd: Math.min(end, this.value.length), selectionDirection: direction }); } });
  const price = (id, value) => text('price', id, id, value);
  // The collection's own search field (show_search): sent with Enter only.
  const search = (id, value) => text('search', id, 'q', value);
  // A ticked box is sent under its id.
  const checkbox = (id, checked = false) => control('checkbox', { id, name: id, value: checked ? '1' : '', selectionStart: null, selectionEnd: null, setSelectionRange() { throw new Error('InvalidStateError'); } });
  // A slider thumb has no name: it writes its price field. The filter form names the page's order in a hidden field.
  const range = () => control('range', {});
  // One value of a filter that takes several: a real checkbox, sent under the filter's name while it is ticked.
  const option = (id, name, value, checked = false) => control('option', { id, name, value, checked, defaultChecked: checked });
  // The upper thumb of a slider, beside the price field it writes.
  const slider = (field) => Object.assign(range(), { closest: (s) => s === '[data-catalog-form]' ? form : s === '[data-price-range]' ? { dataset: {}, querySelector: (q) => q === '[data-price-max]' ? field : null } : null });
  const hidden = (name, value) => control('hidden', { name, value });
  const part = { dataset: { catalogPart: 'facets-side' }, replaceChildren(...nodes) { if (shown.includes(document.activeElement)) document.activeElement = null; shown = nodes; } };
  const root = { busy: false, dataset: { catalog: 'main' }, addEventListener: listen, setAttribute() { this.busy = true; }, removeAttribute() { this.busy = false; },
    querySelectorAll: (s) => s === '[data-catalog-part]' ? [part] : s === '[data-catalog-part] input[type="search"]' ? words() : s === '[data-catalog-form]' ? [form] : [], querySelector: () => null };
  const location = Object.assign(new URL('https://store.test/shop/'), { assign: (url) => navigated.push(url) });
  part.replaceChildren(...controls({ price, search, checkbox, range, hidden, option, slider }));
  runInNewContext(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), {
    document, window: { addEventListener: listen, MerqaShopping: { timeoutSignal: (_, signal) => signal } },
    location, history: { pushState() {} },
    URL, URLSearchParams, AbortController, CustomEvent,
    // The filter form sends its controls as they stand; the sort form sends the fields it was rendered with and the option pressed.
    FormData: class {
      constructor(source, submitter) { Object.assign(this, { source, submitter }); }
      entries() {
        const sent = this.source.fields ?? shown.filter((item) => item.name && item.value && item.checked !== false).map((item) => [item.name, item.value]);
        return this.submitter?.name ? [...sent, [this.submitter.name, this.submitter.value]] : sent;
      }
    },
    // The fetched page is its new controls: the parser hands them to the part.
    DOMParser: class { parseFromString(nodes) { return { querySelector: () => ({ querySelector: () => ({ childNodes: nodes }) }) }; } },
    setTimeout(fn) { timers.add(fn); return fn; }, clearTimeout(fn) { timers.delete(fn); },
    fetch: (url, { signal }) => new Promise((resolve, reject) => {
      signal.addEventListener('abort', () => reject(signal.reason));
      requests.push({ url, signal, fail: async () => { reject(new Error('offline')); await new Promise(setImmediate); }, answer: async (...nodes) => { resolve({ ok: true, text: async () => nodes }); await new Promise(setImmediate); } });
    }),
  });
  // A link of the page; "clear" carries its mark (data-catalog-clear), a chip does not.
  const click = (href, clear) => on.click({ target: { closest: (s) => s === 'a[data-catalog-link]' ? { href, closest: () => null, hasAttribute: (name) => clear && name === 'data-catalog-clear' } : null }, preventDefault() {} });
  return { document, root, requests, navigated, groups, price, search, checkbox, range, hidden, option, slider,
    // The address the browser shows.
    here: () => location.pathname + location.search,
    // A click on a box: it reports input, then change.
    tick(box, checked) { box.checked = checked; on.input({ target: box }); on.change({ target: box }); },
    // A thumb moves under the pointer.
    drag(target) { on.input({ target }); },
    // A quick filter button of a form rendered with the given fields.
    send(name, value, ...fields) {
      const quick = { action: '/shop/', fields, querySelectorAll: () => [] };
      on.submit({ target: { closest: (s) => s === '[data-catalog-form]' ? quick : null }, submitter: { name, value, closest: () => null }, preventDefault() {} });
    },
    popstate: () => on.popstate(), change: (target) => on.change({ target }),
    shown: () => shown, urls: () => requests.map((request) => request.url),
    // Enter in a field of the filter form.
    submit(target) { on.submit({ target, submitter: null, preventDefault() {} }); },
    // Enter in a field of a form that has a submit button: the browser reports the field's change, if any, then
    // sends the form through that button, which has no name and sits in no menu.
    enter(target, changed = true) {
      if (changed) on.change({ target });
      on.submit({ target, submitter: { name: '', value: '', closest: () => null }, preventDefault() {} });
    },
    // An option of the "sort by" menu; the menu is handed back.
    sort(value, ...fields) {
      const sorter = { action: '/shop/', fields, querySelectorAll: () => [] };
      const menu = { open: true };
      on.submit({ target: { closest: (s) => s === '[data-catalog-form]' ? sorter : null }, submitter: { name: 'sort_by', value, closest: (s) => s === 'details' ? menu : null }, preventDefault() {} });
      return menu;
    },
    follow(href) { click(href, false); },
    clear(href) { click(href, true); },
    press(target) { on.pointerdown?.({ target }); },
    // As a browser orders them: the pointer goes up, a slider that moved reports its change, then the next task runs.
    release(changed) { on.pointerup?.({}); if (changed) on.change({ target: changed }); this.pause(); },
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

test('a search word still being typed outlasts an earlier filter answer, unsent, and Enter sends it with that filter', async () => {
  const page = catalogPage(({ search, checkbox }) => [search('side-catalog-search', ''), checkbox('side-filter-1-1')]);
  const box = page.document.getElementById('side-filter-1-1');
  box.value = '1';
  page.change(box);
  const word = page.document.getElementById('side-catalog-search');
  word.focus();
  page.type(word, 'sho');
  assert.equal(page.requests[0].signal.aborted, false, 'the filter already chosen is still on its way');
  await page.requests[0].answer(page.search('side-catalog-search', ''), page.checkbox('side-filter-1-1', true));
  const again = page.document.activeElement;
  assert.notEqual(again, word, 'the field is the fetched one');
  assert.deepEqual([again.id, again.value, again.selectionStart, again.selectionEnd], ['side-catalog-search', 'sho', 3, 3], 'the next letter follows the ones typed');
  assert.equal(page.document.getElementById('side-filter-1-1').value, '1', 'the filter shows as answered');
  assert.deepEqual(page.urls(), ['/shop/?side-filter-1-1=1'], 'a word not yet entered is not searched');

  page.type(again, 'shoes ');
  page.submit(again);
  assert.deepEqual(page.urls().slice(1), ['/shop/?q=shoes&side-filter-1-1=1']);
  // Typing on after Enter: the word sent is the page's, the letters after it are still the shopper's.
  page.type(again, 'shoes red');
  await page.requests[1].answer(page.search('side-catalog-search', 'shoes'), page.checkbox('side-filter-1-1', true));
  assert.equal(page.document.activeElement.value, 'shoes red');
  page.submit(page.document.activeElement);
  await page.requests[2].answer(page.search('side-catalog-search', 'shoes red'), page.checkbox('side-filter-1-1', true));
  // A word that was sent is shown as the page answers it.
  page.type(page.document.activeElement, ' shoes ');
  page.submit(page.document.activeElement);
  await page.requests[3].answer(page.search('side-catalog-search', 'shoes'), page.checkbox('side-filter-1-1', true));
  assert.equal(page.document.activeElement.value, 'shoes');
  assert.deepEqual(page.navigated, []);
});

test('a slider thumb in hand is not replaced by an earlier answer, and letting it go filters with every choice', async () => {
  const page = catalogPage(({ checkbox, range, price }) => [checkbox('side-filter-1-1'), range(), price('side-filter-2-to', '')]);
  const [box, thumb, to] = page.shown();
  box.value = '1';
  page.change(box);
  page.press(thumb);
  await page.requests[0].answer(page.checkbox('side-filter-1-1', true), page.range(), page.price('side-filter-2-to', ''));
  assert.equal(page.shown().includes(thumb), true, 'the thumb being dragged stays in the page');
  // The thumb writes its price field as it moves (syncRange).
  to.value = '60';
  page.release(thumb);
  assert.equal(page.shown().includes(thumb), true, 'the answer that waited is not shown in between: the change asked again');
  assert.deepEqual(page.urls(), ['/shop/?side-filter-1-1=1', '/shop/?side-filter-1-1=1&side-filter-2-to=60']);
  assert.equal(page.root.busy, true);
  await page.requests[1].answer(page.checkbox('side-filter-1-1', true), page.range(), page.price('side-filter-2-to', '60'));
  assert.deepEqual([page.shown().includes(thumb), page.shown()[2].value, page.root.busy], [false, '60', false], 'the page is the one answered for the new price');
  assert.deepEqual(page.urls().length, 2, 'the answer that waited asks for nothing more');
  assert.deepEqual(page.navigated, []);
});

test('a slider thumb let go where it was picked up shows the answer that waited for it', async () => {
  const page = catalogPage(({ checkbox, range }) => [checkbox('side-filter-1-1'), range()]);
  const [box, thumb] = page.shown();
  box.value = '1';
  page.change(box);
  page.press(thumb);
  await page.requests[0].answer(page.checkbox('side-filter-1-1', true), page.range());
  assert.equal(page.shown().includes(thumb), true);
  page.release();
  assert.deepEqual([page.shown().includes(thumb), page.shown()[0].value], [false, '1'], 'the filter chosen before the drag is not lost');
  // Nothing is held any more: the next answer is shown as it comes.
  page.popstate();
  const [, next] = page.shown();
  await page.requests[1].answer(page.checkbox('side-filter-1-1'), page.range());
  assert.equal(page.shown().includes(next), false);
  assert.deepEqual(page.urls().length, 2);
  assert.deepEqual(page.navigated, []);
});

test('an order picked just before a price or a filter stays in the address with them', async () => {
  const page = catalogPage(({ hidden, price, checkbox }) => [hidden('sort_by', 'price-ascending'), price('side-from', ''), checkbox('side-filter-1-1')]);
  const [, from, box] = page.shown();
  page.sort('title-ascending');
  from.focus();
  page.type(from, '20');
  page.pause();
  assert.deepEqual(page.urls(), ['/shop/?sort_by=title-ascending', '/shop/?side-from=20&sort_by=title-ascending']);
  // Another order, then a filter before its answer.
  page.sort('created-descending', ['side-from', '20']);
  box.value = '1';
  page.change(box);
  assert.deepEqual(page.urls().slice(2), ['/shop/?side-from=20&sort_by=created-descending', '/shop/?side-from=20&side-filter-1-1=1&sort_by=created-descending']);
  // Back to the store's own order: the order the page was rendered with is not sent again.
  page.sort('manual', ['side-from', '20'], ['side-filter-1-1', '1']);
  page.type(from, '25');
  page.pause();
  assert.equal(page.urls().at(-1), '/shop/?side-from=25&side-filter-1-1=1&sort_by=manual');
  await page.requests.at(-1).answer(page.price('side-from', '25'), page.checkbox('side-filter-1-1', true));
  assert.deepEqual(page.shown().map((item) => item.value), ['25', '1'], 'the price typed is on the page');
  assert.deepEqual(page.navigated, []);
});

test('an order whose answer never showed is not carried into back, forward, a page link or the page shown since', async () => {
  const page = catalogPage(({ hidden, checkbox }) => [hidden('sort_by', 'price-ascending'), checkbox('side-filter-1-1')]);
  const tick = () => { const box = page.shown().at(-1); box.value = '1'; page.change(box); return page.urls().at(-1); };
  page.sort('title-ascending');
  page.popstate();
  assert.equal(tick(), '/shop/?sort_by=price-ascending&side-filter-1-1=1', 'back keeps the order of the page it returns to');
  page.sort('title-ascending');
  page.follow('https://store.test/shop/?sort_by=price-ascending&page=2');
  assert.equal(page.urls().at(-1), '/shop/?sort_by=price-ascending&page=2');
  assert.equal(tick(), '/shop/?sort_by=price-ascending&side-filter-1-1=1', 'so does a page link');
  // The answer names the order the store sorted by: later filters follow the page.
  page.sort('title-ascending');
  await page.requests.at(-1).answer(page.checkbox('side-filter-1-1'));
  assert.equal(tick(), '/shop/?side-filter-1-1=1');
  assert.deepEqual(page.navigated, []);
});

// The forms and links of a page name what it was rendered with. Until the next page shows, each request names
// everything the shopper chose since, whichever control it comes from and in whatever order.
test('a filter ticked or unticked just before an order is picked stays as chosen, with every value of it', async () => {
  const page = catalogPage(({ option }) => [option('side-1-1', 'color', 'Red', true), option('side-1-2', 'color', 'Blue'), option('side-2-1', 'size', 'L')]);
  const [red, blue, large] = page.shown();
  page.tick(blue, true);
  assert.deepEqual(page.urls(), ['/shop/?color=Red&color=Blue']);
  // The sort form was rendered with the page's own filter.
  page.sort('title-ascending', ['color', 'Red']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=title-ascending&color=Red&color=Blue', 'both values of the filter go with the order');
  page.tick(large, true);
  page.tick(red, false);
  assert.equal(page.urls().at(-1), '/shop/?color=Blue&size=L&sort_by=title-ascending');
  page.sort('created-descending', ['color', 'Red']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=created-descending&color=Blue&size=L', 'a value unticked does not come back with the sort form');
  page.tick(blue, false);
  page.tick(large, false);
  // The store's own order, picked last, with every filter taken away.
  page.sort('manual', ['color', 'Red']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=manual');
  await page.requests.at(-1).answer(page.option('side-1-1', 'color', 'Red'), page.option('side-1-2', 'color', 'Blue'));
  // The page shown names everything again: the next choice starts from it.
  page.tick(page.shown()[1], true);
  assert.equal(page.urls().at(-1), '/shop/?color=Blue');
  assert.deepEqual(page.navigated, []);
});

test('a price typed or emptied just before an order is picked goes with it, sent or still waiting for the typing to pause', async () => {
  const page = catalogPage(({ price }) => [price('side-from', '20'), price('side-to', '')]);
  const [from, to] = page.shown();
  page.type(to, '90');
  page.sort('title-ascending', ['side-from', '20']);
  assert.deepEqual(page.urls(), ['/shop/?side-from=20&sort_by=title-ascending&side-to=90']);
  page.pause();
  assert.equal(page.urls().length, 1, 'the price went with the order: the pause asks for nothing more');
  // Emptied, and sent once the typing paused: the order picked is still on its way.
  page.type(from, '');
  page.pause();
  assert.equal(page.urls().at(-1), '/shop/?side-to=90&sort_by=title-ascending');
  page.sort('created-descending', ['side-from', '20']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=created-descending&side-to=90', 'the price the sort form was rendered with does not come back');
  await page.requests.at(-1).answer(page.price('side-from', ''), page.price('side-to', '90'));
  assert.deepEqual(page.shown().map((item) => item.value), ['', '90']);
  assert.deepEqual(page.navigated, []);
});

test('a search word goes with the order picked next once it is sent, and stays in its field until then', async () => {
  const page = catalogPage(({ search, checkbox }) => [search('side-catalog-search', ''), checkbox('side-filter-1-1')]);
  const [word] = page.shown();
  word.focus();
  page.type(word, 'sho');
  page.sort('title-ascending');
  assert.deepEqual(page.urls(), ['/shop/?sort_by=title-ascending'], 'an order does not send a word still being typed');
  await page.requests[0].answer(page.hidden('sort_by', 'title-ascending'), page.search('side-catalog-search', ''), page.checkbox('side-filter-1-1'));
  const again = page.document.activeElement;
  assert.equal(again.value, 'sho', 'the word is still in its field');
  page.type(again, 'shoes');
  page.submit(again);
  // The sort form was rendered before the word was entered.
  page.sort('created-descending');
  assert.deepEqual(page.urls().slice(1), ['/shop/?sort_by=title-ascending&q=shoes', '/shop/?sort_by=created-descending&q=shoes']);
  await page.requests.at(-1).answer(page.hidden('sort_by', 'created-descending'), page.search('side-catalog-search', 'shoes'), page.checkbox('side-filter-1-1'));
  // Emptied and entered: the word the sort form still names does not come back.
  const last = page.document.activeElement;
  page.type(last, '');
  page.submit(last);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=created-descending');
  page.sort('manual', ['q', 'shoes']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=manual');
  assert.deepEqual(page.navigated, []);
});

test('a word sent with a filter of its own form goes with the order picked next', async () => {
  const page = catalogPage(({ search, checkbox }) => [search('side-catalog-search', ''), checkbox('side-filter-1-1')]);
  const [word, box] = page.shown();
  page.type(word, 'tee');
  box.value = '1';
  page.change(box);
  page.sort('title-ascending');
  assert.deepEqual(page.urls(), ['/shop/?q=tee&side-filter-1-1=1', '/shop/?sort_by=title-ascending&side-filter-1-1=1&q=tee']);
});

test('a slider let go just before an order is picked keeps its price', async () => {
  const page = catalogPage(({ slider, price }) => { const to = price('side-filter-2-to', ''); return [slider(to), to]; });
  const [thumb, to] = page.shown();
  page.press(thumb);
  // The thumb writes its price field as it moves (syncRange).
  to.value = '60';
  page.drag(thumb);
  page.release(thumb);
  page.sort('title-ascending');
  assert.deepEqual(page.urls(), ['/shop/?side-filter-2-to=60', '/shop/?sort_by=title-ascending&side-filter-2-to=60']);
  // Back at its end: no limit, whatever the sort form was rendered with.
  page.press(thumb);
  to.value = '';
  page.drag(thumb);
  page.release(thumb);
  page.sort('created-descending', ['side-filter-2-to', '60']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=created-descending');
  assert.deepEqual(page.navigated, []);
});

test('a quick filter button adds its value to the ones ticked just before', async () => {
  const page = catalogPage(({ option }) => [option('side-1-1', 'color', 'Red'), option('side-2-1', 'size', 'L')]);
  const [red, large] = page.shown();
  page.tick(red, true);
  page.tick(large, true);
  // The button's form was rendered before either was ticked.
  page.send('color', 'Blue');
  assert.equal(page.urls().at(-1), '/shop/?color=Red&color=Blue&size=L');
  page.sort('title-ascending');
  assert.equal(page.urls().at(-1), '/shop/?sort_by=title-ascending&color=Red&color=Blue&size=L');
  assert.deepEqual(page.navigated, []);
});

test('back, forward and a page link drop what no page showed, in the controls too, and keep a word being typed', async () => {
  const page = catalogPage(({ search, option, price }) => [search('side-catalog-search', ''), option('side-1-1', 'color', 'Red'), option('side-1-2', 'color', 'Blue'), price('side-from', '')]);
  const [word, red, blue, from] = page.shown();
  page.tick(red, true);
  page.type(from, '20');
  page.popstate();
  assert.deepEqual([red.checked, from.value], [false, ''], 'the controls show the page again');
  page.pause();
  assert.deepEqual(page.urls().slice(1), [page.here()], 'the price typed is not asked for after all');
  page.sort('title-ascending');
  assert.equal(page.urls().at(-1), '/shop/?sort_by=title-ascending', 'neither goes with the next order');
  // A page link: the filter ticked just before is not carried into the next choice of its own form.
  page.tick(red, true);
  page.follow('https://store.test/shop/?page=3');
  assert.equal(page.urls().at(-1), '/shop/?page=3');
  page.tick(blue, true);
  assert.equal(page.urls().at(-1), '/shop/?color=Blue');
  // A word entered but never shown goes too; one still being typed is the shopper's.
  page.type(word, 'shoes');
  page.submit(word);
  page.popstate();
  assert.equal(word.value, '');
  page.tick(blue, true);
  page.type(word, 'sho');
  page.popstate();
  assert.deepEqual([word.value, blue.checked], ['sho', false]);
  assert.deepEqual(page.navigated, []);
});

test('the address back or forward returns to goes with what is chosen before its answer shows', async () => {
  const page = catalogPage(({ option }) => [option('side-1-1', 'color', 'Red')]);
  page.tick(page.shown()[0], true);
  await page.requests[0].answer(page.option('side-1-1', 'color', 'Red', true));
  // Back to the address before the filter: the page on screen still names it.
  page.popstate();
  page.sort('title-ascending', ['color', 'Red']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=title-ascending', 'the filter left behind does not come back');
  assert.deepEqual(page.navigated, []);
});

test('a chip takes away the value it was rendered without, what was chosen around it stays, and clear keeps the order', async () => {
  const page = catalogPage(({ option }) => [option('side-1-1', 'color', 'Red'), option('side-1-2', 'color', 'Blue'), option('side-1-3', 'color', 'Green'), option('side-2-1', 'size', 'L')]);
  page.tick(page.shown()[0], true);
  page.tick(page.shown()[1], true);
  await page.requests.at(-1).answer(page.option('side-1-1', 'color', 'Red', true), page.option('side-1-2', 'color', 'Blue', true), page.option('side-1-3', 'color', 'Green'), page.option('side-2-1', 'size', 'L'));
  const [, , green, large] = page.shown();
  // A filter ticked, then the chip of another: the chip's link was rendered before the tick.
  page.tick(large, true);
  page.follow('https://store.test/shop/?color=Blue');
  assert.equal(page.urls().at(-1), '/shop/?color=Blue&size=L');
  // The forms still name the value the chip took away.
  page.sort('title-ascending', ['color', 'Red'], ['color', 'Blue']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=title-ascending&size=L&color=Blue');
  // Another value of the same filter, ticked just before the chip of Blue (its link still names Red).
  page.tick(green, true);
  page.follow('https://store.test/shop/?color=Red');
  assert.equal(page.urls().at(-1), '/shop/?size=L&color=Green&sort_by=title-ascending', 'the chip takes Blue away, not the value ticked since, and Red stays away');
  await page.requests.at(-1).answer(page.hidden('sort_by', 'title-ascending'), page.option('side-1-3', 'color', 'Green', true), page.option('side-2-1', 'size', 'L', true));
  // An order, then "clear": the order stays, the filters go and do not come back with the next order.
  page.sort('price-descending', ['color', 'Green'], ['size', 'L']);
  page.clear('https://store.test/shop/?sort_by=title-ascending');
  assert.equal(page.urls().at(-1), '/shop/?sort_by=price-descending');
  page.sort('created-descending', ['color', 'Green'], ['size', 'L']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=created-descending');
  assert.deepEqual(page.navigated, []);
});

test('an update that fails loads the page for everything chosen', async () => {
  const page = catalogPage(({ option }) => [option('side-1-1', 'color', 'Red')]);
  page.tick(page.shown()[0], true);
  page.sort('title-ascending');
  await page.requests[0].fail();
  assert.deepEqual(page.navigated, [], 'the request an order replaced loads nothing');
  await page.requests[1].fail();
  assert.deepEqual(page.navigated, ['/shop/?sort_by=title-ascending&color=Red']);
});

test('a price taken away by its chip does not come back with the other end, typed or dragged next', async () => {
  const page = catalogPage(({ slider, price }) => { const to = price('side-to', ''); return [price('side-from', ''), slider(to), to]; });
  page.type(page.shown()[0], '20');
  page.pause();
  await page.requests[0].answer(page.price('side-from', '20'), ...(() => { const to = page.price('side-to', ''); return [page.slider(to), to]; })());
  const [from, thumb, to] = page.shown();
  // The chip's link leaves the price out; the field still shows it until the answer.
  page.follow('https://store.test/shop/');
  assert.equal(from.value, '20');
  page.type(to, '90');
  page.pause();
  assert.equal(page.urls().at(-1), '/shop/?side-to=90');
  page.press(thumb);
  to.value = '80';
  page.drag(thumb);
  page.release(thumb);
  assert.equal(page.urls().at(-1), '/shop/?side-to=80');
  assert.deepEqual(page.navigated, []);
});

// "Clear" names no filter at all. A chip keeps what was chosen since its page; "clear" may not: whatever was ticked,
// typed or dragged before its answer goes with the filters the page shows.
test('clear pressed while a ticked filter loads takes that filter away too, and the next order or filter starts from none', async () => {
  const page = catalogPage(({ option }) => [option('side-1-1', 'color', 'Black'), option('side-1-2', 'color', 'Silver'), option('side-2-1', 'size', 'L')]);
  page.tick(page.shown()[0], true);
  await page.requests[0].answer(page.option('side-1-1', 'color', 'Black', true), page.option('side-1-2', 'color', 'Silver'), page.option('side-2-1', 'size', 'L'));
  const [black, silver, large] = page.shown();
  page.tick(silver, true);
  assert.equal(page.urls().at(-1), '/shop/?color=Black&color=Silver');
  // The link was rendered with Black alone, before Silver was ticked.
  page.clear('https://store.test/shop/');
  assert.equal(page.urls().at(-1), '/shop/', 'the value ticked while the page loaded goes too');
  assert.equal(page.requests.at(-2).signal.aborted, true, 'its own request is dropped');
  assert.deepEqual([black.checked, silver.checked], [false, false], 'the boxes show it at once');
  // The sort form still names the filter its page was rendered with.
  page.sort('title-ascending', ['color', 'Black']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=title-ascending', 'an order picked next brings nothing back');
  page.tick(large, true);
  assert.equal(page.urls().at(-1), '/shop/?size=L&sort_by=title-ascending', 'a filter ticked next is the only one');
  page.tick(silver, true);
  assert.equal(page.urls().at(-1), '/shop/?color=Silver&size=L&sort_by=title-ascending', 'a cleared value ticked again comes alone under its name');
  // The answers the later requests replaced change nothing.
  await page.requests[1].answer(page.option('side-1-1', 'color', 'Black', true), page.option('side-1-2', 'color', 'Silver', true), page.option('side-2-1', 'size', 'L'));
  assert.deepEqual([page.shown()[0], page.shown()[1]], [black, silver]);
  assert.deepEqual(page.navigated, []);
});

test('clear empties prices and every value of a filter at once, and keeps the latest order and the word last sent', async () => {
  const controls = ({ search, option, price }, word, color, low) => [search('side-catalog-search', word), option('side-1-1', 'color', 'Black', color), option('side-1-2', 'color', 'Silver', color), option('side-2-1', 'size', 'L'), price('side-from', low), price('side-to', '')];
  const page = catalogPage((make) => controls(make, '', false, ''));
  page.tick(page.shown()[1], true);
  page.tick(page.shown()[2], true);
  page.type(page.shown()[4], '20');
  page.pause();
  assert.equal(page.urls().at(-1), '/shop/?color=Black&color=Silver&side-from=20');
  await page.requests.at(-1).answer(...controls(page, '', true, '20'));
  const [word, black, silver, large, from, to] = page.shown();
  // An order, a word, another filter and the other price: none of them answered when "clear" is pressed.
  page.sort('price-descending', ['color', 'Black'], ['color', 'Silver'], ['side-from', '20']);
  page.type(word, 'usb');
  page.submit(word);
  page.tick(large, true);
  page.type(to, '90');
  const asked = page.urls().length;
  // The link is the page's: no order and no word yet.
  page.clear('https://store.test/shop/');
  assert.deepEqual(page.urls().slice(asked), ['/shop/?sort_by=price-descending&q=usb'], 'the order and the word stay, as last sent');
  assert.deepEqual([black.checked, silver.checked, large.checked, from.value, to.value, word.value], [false, false, false, '', '', 'usb'], 'every filter control is empty at once');
  page.pause();
  assert.equal(page.urls().length, asked + 1, 'the price typed just before asks for nothing more');
  // Both forms were rendered with the filters: neither brings one back.
  page.sort('title-ascending', ['color', 'Black'], ['color', 'Silver'], ['side-from', '20']);
  assert.equal(page.urls().at(-1), '/shop/?sort_by=title-ascending&q=usb');
  page.type(from, '30');
  page.pause();
  assert.equal(page.urls().at(-1), '/shop/?q=usb&side-from=30&sort_by=title-ascending');
  await page.requests.at(-1).answer(page.hidden('sort_by', 'title-ascending'), ...controls(page, 'usb', false, '30'));
  // A word still being typed is no search yet: "clear" neither sends it nor takes it out of its field.
  const draft = page.shown()[1];
  draft.focus();
  page.type(draft, 'usb-c');
  page.clear('https://store.test/shop/?q=usb&sort_by=title-ascending');
  assert.equal(page.urls().at(-1), '/shop/?q=usb&sort_by=title-ascending');
  await page.requests.at(-1).answer(page.hidden('sort_by', 'title-ascending'), ...controls(page, 'usb', false, ''));
  assert.deepEqual([page.document.activeElement.value, page.shown()[5].value], ['usb-c', '']);
  assert.deepEqual(page.navigated, []);
});

// With a search field beside two price fields the form has a submit button (catalog-filters.liquid): Enter sends the
// form through it. A price field reports its change first; one request answers both.
test('Enter in the search or a price field of the filter form asks once and leaves the filter groups open', async () => {
  const controls = ({ search, price }, word, low) => [search('side-catalog-search', word), price('side-from', low), price('side-to', '')];
  const page = catalogPage((make) => controls(make, '', ''));
  const [word] = page.shown();
  word.focus();
  page.type(word, 'USB');
  page.enter(word);
  assert.deepEqual(page.urls(), ['/shop/?q=USB']);
  assert.equal(page.groups[0].open, true, 'the price group the shopper has open is not closed under them');
  await page.requests[0].answer(...controls(page, 'USB', ''));
  const low = page.shown()[1];
  low.focus();
  page.type(low, '20');
  page.enter(low);
  assert.deepEqual(page.urls().slice(1), ['/shop/?q=USB&side-from=20'], 'the change and the Enter that follows it are one request');
  assert.equal(page.requests[1].signal.aborted, false);
  page.pause();
  assert.equal(page.urls().length, 2, 'the pause after typing asks for nothing more');
  assert.equal(page.groups[0].open, true);
  await page.requests[1].answer(...controls(page, 'USB', '20'));
  assert.deepEqual([page.document.activeElement.id, page.document.activeElement.value], ['side-from', '20'], 'the caret is still in the price field');
  // Enter again with nothing changed asks again: the page shown may be older than the store.
  page.enter(page.document.activeElement, false);
  assert.equal(page.urls().length, 3);
  // The menu an order is picked from still closes.
  assert.equal(page.sort('title-ascending', ['q', 'USB'], ['side-from', '20']).open, false);
  assert.deepEqual(page.navigated, []);
});

// The templates. Every "clear" of a collection or search page is a link to filters_clear_url with the mark catalog.js
// reads; a chip (url_to_remove) takes its own value away and has no such mark.
const templates = () => ['sections', 'snippets', 'blocks'].flatMap((folder) => readdirSync(new URL('./theme/' + folder + '/', import.meta.url))
  .filter((name) => name.endsWith('.liquid')).map((name) => [folder + '/' + name, readFileSync(new URL('./theme/' + folder + '/' + name, import.meta.url), 'utf8')]));
test('every clear link is marked for catalog.js, entry by entry, and no chip is', () => {
  const clears = [];
  for (const [file, text] of templates()) {
    const links = [...text.matchAll(/<a\b[^>]*>/g)].map(([tag]) => tag);
    const clear = links.filter((tag) => tag.includes('filters_clear_url'));
    assert.equal(clear.length, text.split('filters_clear_url').length - 1, file + ': filters_clear_url is used in links only');
    for (const tag of clear) {
      assert.match(tag, /\sdata-catalog-link(\s|>)/, file + ': ' + tag);
      assert.match(tag, /\sdata-catalog-clear(\s|>)/, file + ': ' + tag);
      clears.push(file);
    }
    for (const tag of links.filter((tag) => tag.includes('url_to_remove'))) assert.doesNotMatch(tag, /data-catalog-clear/, file + ': ' + tag);
    assert.equal(links.filter((tag) => tag.includes('data-catalog-clear')).length, clear.length, file + ': only a clear link carries the mark');
  }
  assert.deepEqual(clears, ['sections/main-collection.liquid', 'sections/main-collection.liquid', 'sections/main-collection.liquid', 'snippets/catalog-chips.liquid']);
});

// A form with more than one text field is sent on Enter only through a submit button. The "apply" button of the
// filter form is for pages without JavaScript (noscript): a search field needs a button that is always there.
test('a catalog form with a search field beside other text fields has a named submit button outside noscript', () => {
  let found = 0;
  for (const [file, text] of templates()) {
    for (const [form] of text.matchAll(/<form\b[^>]*data-catalog-form[\s\S]*?<\/form>/g)) {
      if (!form.includes('type="search"') || !/type="(text|number)"/.test(form)) continue;
      found++;
      const scripted = form.replace(/<noscript>[\s\S]*?<\/noscript>/g, '');
      const button = scripted.match(/<button\b[^>]*type="submit"[^>]*>/)?.[0] ?? '';
      assert.match(button, /aria-label="\{\{ 'search\.submit' \| t \| escape \}\}"/, file + ': a submit button with a name of its own');
      assert.doesNotMatch(button, /\sname=|hidden|tabindex/, file + ': an ordinary button, in the tab order, adding no value');
      assert.ok(scripted.indexOf(button) > scripted.indexOf('type="search"') && scripted.indexOf(button) < scripted.indexOf('inputmode="decimal"'), file + ': it follows the search field');
      assert.ok(form.includes('data-catalog-apply'), file + ': the apply button stays for pages without JavaScript');
    }
  }
  assert.equal(found, 1, 'the filter form (snippets/catalog-filters.liquid)');
  assert.doesNotMatch(readFileSync(new URL('./theme/assets/catalog.js', import.meta.url), 'utf8'), /keydown|keypress|keyup|requestSubmit/, 'Enter is the browser\'s own: no key is listened for');
});
