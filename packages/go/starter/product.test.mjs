import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
// The layout loads shopping-model.js before every theme script; its money formatter is the page's.
const shopping = () => { const w = {}; runInNewContext(readFileSync(new URL('./theme/assets/shopping-model.js', import.meta.url), 'utf8'), { window: w, AbortController, setTimeout, clearTimeout }); return w.MerqaShopping; };

const source = readFileSync(new URL('./theme/assets/theme.js', import.meta.url), 'utf8');
function browser(variants, decimals = 2, quick = false, position = '1', disclosure) {
  let change, soldOut;
  const events = [];
  const attrs = new Map([['srcset', 'old-small.jpg 300w']]);
  const image = { src: 'parent.jpg', alt: 'Parent', dataset: {}, removeAttribute: k => attrs.delete(k), setAttribute: (k,v) => attrs.set(k,v) };
  const price = { textContent: '$10.00' };
  const compare = { textContent: '$12.00', hidden: false };
  const button = { disabled: false, dataset: { variantId: '1', labelAvailable: 'Add', labelSoldOut: 'Sold out', labelUnavailable: 'Unavailable' } };
  const quantity = { value: '3' }, stepper = { hidden: false };
  const buyNow = { disabled: false, textContent: 'Buy it now', dataset: { variantId: '1', available: 'true' } };
  const options = [{ value: 'Blue', dataset: { optionPosition: position } }];
  const classes = new Set();
  const priceBox = { hidden: false, classList: { toggle: (k,on) => on ? classes.add(k) : classes.delete(k) } };
  const json = { textContent: JSON.stringify(variants), dataset: { currency: 'USD', currencyDecimals: String(decimals) } };
  const product = {
    dataset: quick ? {quickProduct: 'true'} : {},
    querySelector: s => ({ '[data-quantity]': quantity, '[data-product-image]': image, '[data-product-price] [data-price]': price, '[data-product-price] [data-compare-price]': compare, '[data-product-price]': priceBox, '[data-product-price] .price': priceBox, '[data-add-to-cart]': button, '[data-buy-now]': buyNow })[s],
    querySelectorAll: s => s.includes(':checked') ? options : s.includes('[data-qty]') ? [stepper] : s === '[data-product-price]' && disclosure ? [disclosure.box] : [],
    parentElement: { querySelector: () => json },
    // The product page's form sits in its main section ([data-product-root][data-product-main]); quick view has no root.
    closest: sel => sel === '[data-product-root]' && !quick ? { hasAttribute: name => name === 'data-product-main', querySelector: q => q === '[data-product-json]' ? json : q === '[data-product-image]' ? image : null } : null,
    addEventListener: (name, fn) => { if (name === 'change') change = fn; if (name === 'merqa:sold-out') soldOut = fn; },
    // The product form re-renders itself by dispatching change; the harness delivers it like the browser would.
    dispatchEvent: (event) => { events.push(event); if (event.type === 'change' && change) change({ detail: event.detail, target: product }); return true; },
  };
  const document = { documentElement: { lang: 'en' }, querySelector: s => s === '[data-product]' ? product : null, querySelectorAll: s => s === '[data-product]' ? [product] : [], addEventListener() {}, body: { append() {} }, createElement: () => ({ setAttribute() {} }) };
  let url = 'http://shop.localhost/products/tee?variant=1';
  runInNewContext(source, { document, CustomEvent: class { constructor(type, init) { this.type = type; this.detail = init?.detail; } }, Intl, URL, URLSearchParams, AbortController, window: { ...disclosure?.window, MerqaShopping: shopping(), location: { href: url }, history: { replaceState: (_,__,v) => { url = String(v); } } }, location: { search: '', pathname: '/' }, localStorage: { getItem: () => null }, fetch: async () => ({ ok: false, status: 503, json: async () => ({}) }) });
  return { quantity, stepper, events, image, attrs, price, compare, button, buyNow, priceBox, classes, url: () => url, select(value) { options[0].value = value; change({ target: { matches: () => true } }); }, soldOut(id) { soldOut({ detail: { id } }); } };
}

// The gallery is the product's media in a fixed order; a variant only moves
// it to the variant's own image (Shopify featured_media), never rewrites
// an image (review 2026-11-05: the first image was replaced and lost).
test('variant selection moves the gallery to its media and updates compare price', () => {
  const b = browser([{ id: '2', options: ['Blue'], price: 2000, compare_at_price: 3000, available: true, image: { src: 'blue.jpg', alt: 'Blue tee', width: 800, height: 1000 }, featured_media: { position: 3, src: 'blue.jpg' } }]);
  b.select('Blue');
  assert.equal(b.price.textContent, '$20.00');
  assert.equal(b.compare.textContent, '$30.00');
  assert.equal(b.compare.hidden, false);
  assert.equal(b.image.src, 'parent.jpg');
  assert.equal(b.attrs.get('srcset'), 'old-small.jpg 300w');
  const moved = b.events.find((event) => event.type === 'merqa:variant');
  assert.equal(moved?.detail.variant.featured_media.position, 3);
  assert.equal(b.button.dataset.variantId, '2');
  assert.equal(new URL(b.url()).searchParams.get('variant'), '2');
});

test('missing variant removes stale purchasable selection', () => {
  const b = browser([{ id: '2', options: ['Blue'], price: 2000, available: true }]);
  b.select('Red');
  assert.equal(b.button.disabled, true);
  assert.equal(b.button.dataset.variantId, '');
  assert.equal(new URL(b.url()).searchParams.has('variant'), false);
  assert.equal(b.priceBox.hidden, true);
  b.select('Blue');
  assert.equal(b.priceBox.hidden, false);
  assert.equal(b.compare.hidden, true);
});

test('a variant without a price shows none, not zero, on the page and in quick view', () => {
  for (const quick of [false, true]) {
    const b = browser([{ id: '2', options: ['Blue'], price: null, compare_at_price: 3000, available: false }, { id: '3', options: ['Red'], price: 0, available: true }], 2, quick);
    b.select('Blue');
    assert.equal(b.price.textContent, '');
    assert.equal(b.compare.hidden, true);
    assert.equal(b.classes.has('price--sale'), false);
    assert.equal(b.button.disabled, true);
    assert.equal(b.button.textContent, 'Sold out');
    b.select('Red');
    assert.equal(b.price.textContent, '$0.00');
  }
});

test('an option shown as sibling product links (no inputs) matches every variant', () => {
  // Position 1 is a combined listing (links only); position 2 is a radio group.
  const b = browser([{ id: '2', options: ['Navy', 'M'], price: 2000, available: true }, { id: '3', options: ['Navy', 'L'], price: 2200, available: true }], 2, false, '2');
  b.select('L');
  assert.equal(b.button.dataset.variantId, '3');
  assert.equal(b.price.textContent, '$22.00');
});

test('Buy it now follows the selected variant and its availability', () => {
  const b = browser([{ id: '2', options: ['Blue'], price: 2000, available: true }, { id: '3', options: ['Red'], price: 2000, available: false }]);
  b.select('Blue');
  assert.equal(b.buyNow.dataset.variantId, '2');
  assert.equal(b.buyNow.disabled, false);
  b.select('Red');
  assert.equal(b.buyNow.dataset.variantId, '3');
  assert.equal(b.buyNow.disabled, true);
  assert.equal(b.buyNow.textContent, 'Buy it now', 'keeps its own label');
  b.select('Green');
  assert.equal(b.buyNow.dataset.variantId, '');
  assert.equal(b.buyNow.disabled, true);
});

// cart.js dispatches merqa:sold-out with the numeric id it posted; the page's
// product JSON carries variant ids as strings (2026-11-28 walkthrough: the
// form kept Add to cart after Woo refused the add as out_of_stock).
test('a sold-out refusal for the numeric variant id marks the string-id variant sold out', () => {
  const b = browser([{ id: '681', options: ['Blue'], price: 2000, available: true }]);
  b.select('Blue');
  assert.equal(b.button.disabled, false);
  b.soldOut(681);
  assert.equal(b.button.disabled, true);
  assert.equal(b.button.textContent, 'Sold out');
  assert.equal(b.buyNow.disabled, true);
  const shown = b.events.filter((event) => event.type === 'merqa:variant').at(-1);
  assert.equal(shown?.detail.variant.available, false, 'the stock line (product.js) hears the variant is sold out');
});

test('a sold-out refusal for another variant leaves the selected one on sale', () => {
  const b = browser([{ id: '681', options: ['Blue'], price: 2000, available: true }]);
  b.select('Blue');
  b.soldOut(682);
  assert.equal(b.button.disabled, false);
  assert.equal(b.buyNow.disabled, false);
});

test('variant selection preserves zero currency decimals and sold out state', () => {
  const b = browser([{ id: '2', options: [''], price: 20, compare_at_price: null, available: false }], 0);
  b.select('Blue');
  // The store's decimals are the fraction digits, as checkout formats them (WEB-14).
  assert.equal(b.price.textContent, '$20');
  assert.equal(b.button.disabled, true);
  assert.equal(b.compare.hidden, true);
});

 test('quick view selection leaves the listing URL unchanged', () => {
  const b = browser([{id:'2',options:['Blue'],price:2000,available:true}],2,true);
  const before=b.url();b.select('Blue');assert.equal(b.button.dataset.variantId,'2');assert.equal(b.url(),before);
});

test('customization collector respects browser validity and includes only selected values', async()=>{
 const code=readFileSync(new URL('./theme/assets/product-options.js',import.meta.url),'utf8');
 const context={window:{}};runInNewContext(code,context);
 let valid=true,reports=0;
 const inputs=[{dataset:{customizationKey:'name'},type:'text',value:'Alice',checkValidity:()=>valid,reportValidity:()=>reports++},{dataset:{customizationKey:'gift'},type:'checkbox',checked:false,checkValidity:()=>true}];
 const root={querySelectorAll:()=>inputs};
 assert.equal(JSON.stringify(context.window.MerqaCustomization.read(root)),JSON.stringify({name:'Alice'}));
 valid=false;assert.equal(context.window.MerqaCustomization.read(root),null);assert.equal(reports,1);
 valid=true;inputs[1].checked=true;assert.equal(context.window.MerqaCustomization.read(root).gift,'true');
});

test('quantity price tables follow variants and use the current currency scale',()=>{
 const code=readFileSync(new URL('./theme/assets/quantity-prices.js',import.meta.url),'utf8')
 const node=()=>({children:[],append(...n){this.children.push(...n)},replaceChildren(...n){this.children=n}})
 const root=node(),product={querySelector:()=>root},formatted=[]
 const ctx={window:{},document:{createElement:node}};runInNewContext(code,ctx)
 ctx.window.MerqaQuantityPrices(product,{quantity_prices:[{minimum_quantity:3,price:7500},{minimum_quantity:5,price:6000}]},value=>{formatted.push(value);return String(value)},100)
 assert.deepEqual(formatted,[75,60]);assert.equal(root.hidden,false)
 ctx.window.MerqaQuantityPrices(product,{quantity_prices:[]},()=>'',100)
 assert.equal(root.hidden,true)
})


test('customization rerender preserves product JSON and replaces only its own inputs',()=>{
 const nodes=[],json={dataset:{customizationFields:'[]'},remove(){throw Error('removed product payload')}};
 const node=()=>({dataset:{},append(){},remove(){nodes.splice(nodes.indexOf(this),1)}});
 const button={before(n){nodes.push(n)}};
 const root={querySelector:()=>button,querySelectorAll(selector){return [...nodes,json].filter(n=>selector==='[data-customization-fields]'?'customizationFields' in n.dataset:'customizationInputs' in n.dataset)}};
 const context={window:{},document:{createElement:node}};
 runInNewContext(readFileSync(new URL('./theme/assets/product-options.js',import.meta.url),'utf8'),context);
 const fields=[{key:'name',label:'Name',type:'text',max_length:20}];
 context.window.MerqaCustomization.render(root,fields);
 context.window.MerqaCustomization.render(root,fields);
 assert.equal(nodes.length,1);
});

// Section Rendering (section-rendering.md): after a variant change the
// product page fetches its main section for that variant and takes the
// variant-dependent regions (price, stock, quantity prices) from it.
// Only the latest choice applies; on failure the in-page update stands.
function regionsHarness(responses) {
  const node = (name, text) => ({ dataset: { variantRegion: name }, hidden: false, childNodes: [text], replaceChildren(...nodes) { this.childNodes = nodes; } });
  const scope = (nodes) => ({ querySelectorAll: (s) => (s === '[data-variant-region]' ? nodes : []) });
  const regions = [node('price', '$10'), node('inventory', 'In stock'), node('quantity-prices', '5+ $9')];
  const root = { ...scope(regions), closest: (s) => (s === '[data-merqa-section-id]' ? { dataset: { merqaSectionId: 'main' } } : null) };
  const requests = [];
  const fetch = (url, init) => {
    // Other modules (the wishlist) load on start: only section requests take the queued answers.
    if (!String(url).includes('section_id=')) return Promise.resolve({ ok: false, status: 404, json: async () => ({}), text: async () => '' });
    requests.push(String(url));
    const answer = responses.shift();
    return new Promise((resolve, reject) => {
      const settle = () => (answer.fail ? reject(new Error('offline')) : resolve({ ok: answer.status === 200, status: answer.status, text: async () => answer.html }));
      if (answer.delay) setTimeout(settle, answer.delay); else settle();
      init?.signal?.addEventListener?.('abort', () => reject(new Error('aborted')));
    });
  };
  class DOMParser {
    parseFromString(html) {
      const [price, inventory, tiers] = html.split('|');
      const fresh = [node('price', price), node('inventory', inventory), node('quantity-prices', tiers)];
      fresh[2].hidden = tiers === '';
      return scope(fresh);
    }
  }
  const window = { MerqaShopping: shopping() };
  const document = { documentElement: { lang: 'en' }, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, importNode: (n) => n, body: { append() {} }, createElement: () => ({ setAttribute() {} }) };
  runInNewContext(source, { document, window, DOMParser, fetch, AbortController, setTimeout, clearTimeout, URL, URLSearchParams, Intl, CustomEvent: class {}, location: { href: 'https://shop.test/products/tee?variant=1#reviews', search: '', pathname: '/products/tee' }, localStorage: { getItem: () => null } });
  return { regions, root, requests, refresh: (id) => window.MerqaVariantRegions.refresh(root, id) };
}

test('variant change swaps server-rendered regions', async () => {
  const h = regionsHarness([{ status: 200, html: '$20|Sold out|' }]);
  assert.equal(await h.refresh('42'), true);
  const url = new URL(h.requests[0]);
  assert.equal(url.searchParams.get('variant'), '42');
  assert.equal(url.searchParams.get('section_id'), 'main');
  assert.equal(url.hash, '');
  assert.deepEqual(h.regions.map((r) => r.childNodes[0]), ['$20', 'Sold out', '']);
  assert.equal(h.regions[2].hidden, true);
});

test('only the latest variant choice applies', async () => {
  const h = regionsHarness([{ status: 200, html: '$20|A|x', delay: 30 }, { status: 200, html: '$30|B|y' }]);
  const first = h.refresh('42');
  const second = h.refresh('43');
  assert.equal(await second, true);
  assert.equal(await first, false);
  assert.deepEqual(h.regions.map((r) => r.childNodes[0]), ['$30', 'B', 'y']);
});

test('a failed section request leaves the in-page update', async () => {
  for (const answer of [{ status: 503, html: '' }, { fail: true }]) {
    const h = regionsHarness([answer]);
    assert.equal(await h.refresh('42'), false);
    assert.deepEqual(h.regions.map((r) => r.childNodes[0]), ['$10', 'In stock', '5+ $9']);
  }
});

// The product page's sticky bar (assets/product.js) at its browser boundary.
function stickyPage({ requiredEmpty = false, addRect, space = '', innerHeight = 800, btnPrice, variant = {}, customization = '[]' } = {}) {
  const viewsSource = readFileSync(new URL('./theme/assets/product.js', import.meta.url), 'utf8');
  class El {
    constructor(attrs = {}, children = []) { this.attrs = { ...attrs }; this.children = children; this.listeners = {}; this.className = attrs.class || ''; this.textContent = attrs.text || ''; this.dataset = attrs.dataset || {}; this.classList = { set: new Set(), contains: (k) => this.classList.set.has(k), toggle: (k, on) => (on ? this.classList.set.add(k) : this.classList.set.delete(k)) }; }
    getAttribute(k) { return this.attrs[k] ?? null; }
    setAttribute(k, v) { this.attrs[k] = String(v); }
    removeAttribute(k) { delete this.attrs[k]; }
    hasAttribute(k) { return k in this.attrs; }
    toggleAttribute(k, on) { if (on) this.attrs[k] = ''; else delete this.attrs[k]; }
    addEventListener(name, fn) { this.listeners[name] = fn; }
    matches(sel) { const m = sel.match(/^\[([a-z-]+)\]$/); return m ? m[1] in this.attrs : false; }
    all() { return this.children.flatMap((c) => [c, ...c.all()]); }
    querySelectorAll(sel) { const parts = sel.split(',').map((s) => s.trim()); return this.all().filter((c) => parts.some((p) => c.matches(p))); }
    querySelector(sel) {
      if (sel === '[data-product-price] .price') return this.querySelector('[data-product-price]')?.children.find((c) => c.className.includes('price')) ?? null;
      return this.querySelectorAll(sel)[0] ?? null;
    }
    cloneNode() { const copy = new El(this.attrs, this.children.map((c) => c.cloneNode())); copy.className = this.className; copy.textContent = this.textContent; return copy; }
    replaceChildren(...nodes) { this.children = nodes; }
    getBoundingClientRect() { return { top: 0, bottom: -10 }; }
  }
  const pagePrice = new El({ class: 'price price--sale' }, [new El({ 'data-price': '', text: '$49.00' }), new El({ 'data-compare-price': '', text: '$61.25' })]);
  const priceBlock = new El({ 'data-product-price': '' }, [pagePrice]);
  let added = 0, reported = 0;
  const add = new El({ 'data-add-to-cart': '', text: 'Add to cart', dataset: { variantId: '2', available: 'true', ...(btnPrice === undefined ? {} : { btnPrice }) } });
  add.disabled = false; add.click = () => { added += 1; };
  if (addRect) add.getBoundingClientRect = () => addRect;
  const field = new El({ 'data-customization-key': '' });
  field.checkValidity = () => !requiredEmpty; field.reportValidity = () => { reported += 1; };
  const quantity = new El({ 'data-quantity': '' }); quantity.value = '1';
  const json = new El({ 'data-product-json': '', text: JSON.stringify([{ id: '2', price: 4900, ...variant }]), dataset: { currency: 'EUR', currencyDecimals: '2', customizationFields: customization } });
  const product = new El({ 'data-product': '' }, [priceBlock, field, quantity, add]);
  const stickyPrice = new El({ 'data-sticky-price': '' }, [new El({ class: 'price' }, [new El({ text: 'stale' })])]);
  const stickyAdd = new El({ 'data-sticky-add': '' });
  const bar = new El({ 'data-sticky-buy': '' }, [stickyPrice, stickyAdd]);
  const root = new El({ 'data-product-root': '', 'data-product-main': '' }, [product, json]);
  const style = { value: space, getPropertyValue: (k) => (k === '--merqa-consent-space' ? style.value : '') };
  const document = { documentElement: { style, lang: 'en' }, querySelector: (s) => (s === '[data-sticky-buy]' ? bar : null), querySelectorAll: (s) => (s === '[data-product-root]' ? [root] : []), addEventListener() {} };
  const listeners = {};
  runInNewContext(viewsSource, { document, window: { addEventListener: (name, fn) => { listeners[name] = fn; }, innerHeight, MerqaShopping: { money: (minor, currency) => `${currency} ${minor / 100}` } }, MutationObserver: class { observe() {} disconnect() {} }, AbortController, requestAnimationFrame: (fn) => fn(), customElements: { whenDefined: async () => {} }, matchMedia: () => ({ matches: false }), Number, String });
  // The consent banner showing or closing (assets/consent.js sets --merqa-consent-space and says so).
  const consent = (value) => { style.value = value; listeners['merqa:consent-space']?.(); };
  const count = (value) => { quantity.value = value; quantity.listeners.input?.(); return add.dataset.btnPrice; };
  return { count, price: () => add.dataset.btnPrice, bar, stickyPrice, stickyAdd, added: () => added, reported: () => reported, consent };
}

test('the cart button carries what one press adds: the chosen price times the quantity', () => {
  const page = stickyPage({ btnPrice: '$49.00' });
  assert.equal(page.price(), 'EUR 49');
  assert.equal(page.count('3'), 'EUR 147');
  assert.equal(page.count(''), 'EUR 49', 'an empty field adds one');
  assert.equal(page.count('1.5'), '', 'no figure for a quantity the cart refuses');
  assert.equal(stickyPage({ btnPrice: '', variant: { quantity_prices: [{ minimum_quantity: 5, price: 4000 }] } }).price(), '', 'volume prices depend on the whole cart');
  assert.equal(stickyPage({ btnPrice: '', customization: '[{"key":"engraving"}]' }).price(), '', 'a customization may cost more');
  assert.equal(stickyPage().price(), undefined, 'the merchant turned it off');
});

test('the sticky bar shows the page price markup (sale, struck compare price) without its hooks', () => {
  const page = stickyPage();
  const shown = page.stickyPrice.children[0];
  assert.equal(shown.className, 'price price--sale');
  assert.deepEqual(shown.children.map((c) => c.textContent), ['$49.00', '$61.25']);
  assert.equal(page.stickyPrice.querySelectorAll('[data-price], [data-compare-price]').length, 0);
  assert.equal(page.bar.classList.contains('is-visible'), true, 'shown once the page button scrolled away');
});

// A short phone: the page's buy button would be on the first screen but the consent banner covers it. The bar,
// which sits above the banner, stands in until the banner closes (storefront-consent.md "Not a wall").
test('the buy bar stands in for a buy button under the consent banner', () => {
  const page = stickyPage({ addRect: { top: 580, bottom: 626 }, space: '170px', innerHeight: 640 });
  assert.equal(page.bar.classList.contains('is-visible'), true, 'shown while the banner covers the button');
  assert.equal(page.bar.hasAttribute('inert'), false);
  page.consent('0px');
  assert.equal(page.bar.classList.contains('is-visible'), false, 'hidden once the banner closed and the button is in view');
  page.consent('170px');
  assert.equal(page.bar.classList.contains('is-visible'), true);
  // A button above the banner, or below the first screen as without a banner, keeps the bar away.
  assert.equal(stickyPage({ addRect: { top: 300, bottom: 346 }, space: '170px', innerHeight: 640 }).bar.classList.contains('is-visible'), false);
  assert.equal(stickyPage({ addRect: { top: 700, bottom: 746 }, space: '170px', innerHeight: 640 }).bar.classList.contains('is-visible'), false);
});

test('the sticky add button adds in place, or points at an empty required personalization field', () => {
  const ready = stickyPage();
  ready.stickyAdd.listeners.click();
  assert.equal(ready.added(), 1);
  const missing = stickyPage({ requiredEmpty: true });
  missing.stickyAdd.listeners.click();
  assert.equal(missing.added(), 0);
  assert.equal(missing.reported(), 1);
});

// The price block's lines (snippets/price.liquid) follow the selected variant in place (price-information.js): a
// line the variant lacks is kept and marked data-empty (invisible, same height), never removed or hidden, so the buy
// box does not move; the shipping link is built only for a same-site or http(s) address.
// Exercise the variant change event with neither consent purpose granted.
test('selected variant updates the price block in place', () => {
  const info = readFileSync(new URL('./theme/assets/price-information.js', import.meta.url), 'utf8');
  const node = (extra = {}) => {
    const attrs = new Set(); const children = [];
    return { ...extra, hidden: false, textContent: '', children, attrs,
      toggleAttribute(name, on) { if (on) attrs.add(name); else attrs.delete(name); return on; }, hasAttribute: (name) => attrs.has(name),
      replaceChildren(...nodes) { children.length = 0; children.push(...nodes); this.textContent = ''; },
      append(...nodes) { children.push(...nodes); },
      get text() { return this.textContent || children.map((c) => c.text ?? c.textContent).join(''); } };
  };
  const amount = node();
  const lines = { '[data-unit-price]': node(), '[data-prior-price]': node({ querySelector: () => amount }), '[data-tax-shipping-notice]': node(), '[data-delivery-time]': node() };
  const box = node({ getBoundingClientRect: () => ({ height: 120 }), style: {}, setAttribute(name) { this.attrs.add(name); }, querySelectorAll: (s) => (lines[s] ? [lines[s]] : []) });
  const labels = { dataset: { included: 'VAT included', calculated: 'Shipping may apply', delivery: 'Delivery time', varies: 'Choose an option' } };
  const window = { MerqaConsent: { get: () => ({ mode: 'required', analytics: false, marketing: false }) } };
  const document = { querySelector: (s) => (s === '[data-price-notice-labels]' ? labels : null), createTextNode: (text) => ({ textContent: text }), createElement: (tag) => ({ tag, textContent: '', href: '' }) };
  runInNewContext(info, { window, document });
  const money = (value) => `€${(value / 100).toFixed(2)}`;
  const full = { unit_price: { amount: 4760, reference: 'kg' }, lowest_prior_price: 1490, tax_shipping_notice: { tax: 'included', shipping: 'calculated', shipping_url: '/shipping/' }, delivery_time: { text: '2–3 days', varies: false } };
  const page = browser([
    { id: '1', options: ['Blue'], price: 2000, available: true, ...full },
    { id: '2', options: ['Red'], price: 2200, available: true, delivery_time: { varies: true } },
  ], 2, false, '1', { box, window });
  page.select('Blue');
  assert.equal(lines['[data-unit-price]'].textContent, '$47.60 / kg');
  assert.equal(amount.textContent, '$14.90');
  const link = lines['[data-tax-shipping-notice]'].children.at(-1);
  assert.equal(link.tag, 'a'); assert.equal(link.href, '/shipping/'); assert.equal(link.textContent, 'Shipping may apply');
  assert.equal(lines['[data-delivery-time]'].textContent, 'Delivery time 2–3 days');
  assert.ok(Object.values(lines).every((line) => !line.attrs.has('data-empty') && !line.hidden));
  // The block keeps the height it was drawn with; empty lines fold inside it.
  assert.equal(box.style.minHeight, '120px');
  assert.equal(box.attrs.has('data-fold'), true);

  // A variant without a unit price, prior price or note: those lines stay in place, empty, not hidden.
  page.select('Red');
  for (const s of ['[data-unit-price]', '[data-prior-price]', '[data-tax-shipping-notice]']) {
    assert.equal(lines[s].attrs.has('data-empty'), true, s);
    assert.equal(lines[s].hidden, false, s);
  }
  assert.equal(lines['[data-delivery-time]'].textContent, 'Choose an option');

  // Back to a variant with values: filled again; an unsafe shipping address is text, not a link.
  window.MerqaPriceLines(box, { ...full, tax_shipping_notice: { tax: 'included', shipping: 'calculated', shipping_url: 'javascript:alert(1)' } }, money);
  assert.equal(lines['[data-unit-price]'].attrs.has('data-empty'), false);
  assert.ok(lines['[data-tax-shipping-notice]'].children.every((child) => child.tag !== 'a'));
});

// A frequency pill's text holds its interval, the short saving label and the sentence that replaces the label for screen readers.
const pillElement = () => ({ kids: [], attrs: {}, textContent: '', className: '', append(...kids) { this.kids.push(...kids); }, setAttribute(name, value) { this.attrs[name] = value; } });
const pillText = (node, skipped) => (node.textContent + node.kids.filter(kid => !skipped(kid)).map(kid => kid.textContent ?? kid).join('')).replace(/\s+/g, ' ').trim();
const pillShown = node => pillText(node, kid => kid.className === 'visually-hidden');
const pillSaid = node => pillText(node, kid => kid.attrs?.['aria-hidden'] === 'true');

test('recurring delivery is opt-in, follows quantity quotes and forgets a previous SKU', async () => {
  const target = (data = {}) => Object.assign(new EventTarget(), data);
  const once = { checked: true }, repeat = { checked: false };
  const display = {}, details = {}, saving = {}, spoken = {}, named = {}, group = {}, oncePrice = {}, review = target({ hidden: true });
  const quantity = target({ value: '1', reportValidity: () => true });
  const add = { dataset: { variantId: '11', available: 'true' } };
  // Frequency pills: each label holds its radio first, then its text.
  const pills = { dataset: {}, nodes: [], built: 0,
    replaceChildren(...nodes) { this.nodes = nodes; this.built++; },
    querySelectorAll() { return this.nodes.map(node => node.kids[0]); } };
  const box = target({
    hidden: true, dataset: { purchaseOptions: '10', checkout: '/ca/checkout', interval: 'Every [weeks] weeks', saving: 'Save {percent} vs. one-time purchase' },
    querySelector: s => ({ '[value="once"]': once, '[value="repeat"]': repeat, '[data-plan]': pills, '[data-plan-group]': group,
      '.purchase-details': details, '[data-plan-total]': display, '[data-plan-saving]': saving, '[data-plan-saving-text]': spoken,
      '[data-plan-interval]': named, '[data-once-price]': oncePrice }[s] || {}),
  });
  const product = { querySelector: s => ({ '[data-purchase-options]': box, '[data-quantity]': quantity, '[data-plan-checkout]': review }[s]) };
  const root = { hasAttribute: () => true, toggleAttribute() {}, querySelector: () => ({ dataset: { currency: 'USD' } }) };
  const window = { MerqaShopping: shopping() };
  const element = pillElement;
  const document = { body: { dataset: { market: 'us', locale: 'en_US' } }, documentElement: { lang: 'en' }, querySelectorAll: () => [], addEventListener() {}, createElement: element };
  let destination, notify, secondInterval = 8, offline = false;
  const location = { origin: 'https://store.example', assign: url => { destination = url; } };
  const fetch = async url => {
    const query = new URL(url, location.origin).searchParams;
    assert.equal(query.get('market'), 'us');
    assert.equal(query.get('locale'), 'en_US');
    if (offline) throw new Error('offline');
    const two = query.get('quantity') === '2';
    // Two items reach a quantity break: the one-time price falls to $8.00, so the same plans save less.
    const once = two ? 800 : 1000;
    return { ok: true, json: async () => ({ data: { plans: [
      { id: 'a', currency: 'USD', product_id: 10, variant_id: 11, weeks: 4, discount_bps: 1000, unit: two ? 750 : 900, subtotal: two ? 1500 : 900, one_time_unit: once },
      { id: 'b', currency: 'USD', product_id: 10, variant_id: 11, weeks: secondInterval, discount_bps: 1500, unit: two ? 700 : 850, subtotal: two ? 1400 : 850, one_time_unit: once },
    ] } }) };
  };
  const ctx = { window, document, location, fetch, URL, URLSearchParams, AbortController, clearTimeout, setTimeout: fn => { fn(); },
    MutationObserver: class { constructor(fn) { notify = fn; } observe() {} } };
  runInNewContext(readFileSync(new URL('./theme/assets/product.js', import.meta.url), 'utf8'), ctx);
  ctx.purchaseOptions(root, product, add, [{ id: '11', price: 1000 }, { id: '12', price: 1000 }], new AbortController().signal);
  await new Promise(setImmediate);
  assert.equal(box.hidden, false);
  assert.equal(review.hidden, true);
  // Two frequencies with different discounts: a pill each, named with its own saving; the first is chosen.
  assert.equal(group.hidden, false);
  const text = pillShown;
  assert.deepEqual(pills.nodes.map(node => text(node.kids[1])), ['Every 4 weeks −10%', 'Every 8 weeks −15%']);
  // A screen reader hears the saving as a sentence, once: never the short label's "minus ten percent".
  assert.deepEqual(pills.nodes.map(node => pillSaid(node.kids[1])), ['Every 4 weeks Save 10% vs. one-time purchase', 'Every 8 weeks Save 15% vs. one-time purchase']);
  assert.equal(spoken.textContent, 'Save 10% vs. one-time purchase');
  assert.deepEqual(pills.querySelectorAll().map(input => [input.name, input.value, input.checked]), [['plan-10', 'a', true], ['plan-10', 'b', false]]);
  assert.equal(display.textContent, '$9.00');
  assert.equal(oncePrice.textContent, '$10.00');
  assert.equal(named.textContent, 'Every 4 weeks');
  once.checked = false; repeat.checked = true;
  box.dispatchEvent(new Event('change'));
  assert.equal(review.hidden, false);
  assert.equal(named.hidden, true);
  quantity.value = '2';
  quantity.dispatchEvent(new Event('input'));
  assert.equal(review.disabled, true);
  assert.equal(saving.hidden, true, 'no saving is claimed for a quantity the store has not priced yet');
  assert.equal(spoken.textContent, '', 'nor read out');
  await new Promise(setImmediate);
  assert.equal(display.textContent, '2 × $7.50 = $15.00');
  // The saving is what two items cost less than buying them once ($8.00 each), never the plan's 10% off the list price.
  assert.equal(oncePrice.textContent, '$8.00');
  assert.equal(saving.hidden, false);
  assert.equal(saving.textContent, '−6%');
  assert.equal(spoken.textContent, 'Save 6% vs. one-time purchase');
  assert.equal(pills.built, 1, 'a new quote for the same choices keeps the pills');
  assert.deepEqual(pills.nodes.map(node => text(node.kids[1])), ['Every 4 weeks −6%', 'Every 8 weeks −12%']);
  assert.deepEqual(pills.nodes.map(node => pillSaid(node.kids[1])), ['Every 4 weeks Save 6% vs. one-time purchase', 'Every 8 weeks Save 12% vs. one-time purchase']);
  const choose = new Event('change');
  Object.defineProperty(choose, 'target', { value: pills.querySelectorAll()[1] });
  box.dispatchEvent(choose);
  assert.equal(display.textContent, '2 × $7.00 = $14.00');
  assert.equal(saving.textContent, '−12%');
  assert.equal(spoken.textContent, 'Save 12% vs. one-time purchase');
  review.dispatchEvent(new Event('click'));
  assert.equal(destination.href, 'https://store.example/ca/checkout?purchase_plan=b&product_id=10&quantity=2');
  // A merchant may change a plan's interval without changing its ID or discount.
  secondInterval = 6;
  quantity.value = '1';
  quantity.dispatchEvent(new Event('input'));
  await new Promise(setImmediate);
  assert.equal(text(pills.nodes[1].kids[1]), 'Every 6 weeks −15%');
  assert.equal(pills.querySelectorAll()[1].checked, true);
  add.dataset.variantId = '12';
  notify();
  assert.equal(box.hidden, true);
  assert.equal(review.hidden, true);
  assert.equal(once.checked, true);
  // A quote that cannot be read never leaves a disabled review button: the item is bought once as usual.
  add.dataset.variantId = '11';
  notify();
  once.checked = false; repeat.checked = true;
  box.dispatchEvent(new Event('change'));
  assert.equal(review.hidden, false);
  offline = true;
  quantity.value = '3';
  quantity.dispatchEvent(new Event('input'));
  await new Promise(setImmediate);
  assert.equal(box.hidden, true);
  assert.equal(review.hidden, true);
  assert.equal(once.checked, true);
});

test('a subscription claims a saving only against the one-time price', async () => {
  const once = { checked: true }, repeat = { checked: false };
  const saving = {}, spoken = {}, oncePrice = {}, price = {}, group = {};
  const pills = { dataset: {}, nodes: [], replaceChildren(...nodes) { this.nodes = nodes; }, querySelectorAll() { return this.nodes.map(node => node.kids[0]); } };
  const box = Object.assign(new EventTarget(), {
    hidden: true, dataset: { purchaseOptions: '10', checkout: '/checkout', interval: 'Every [weeks] weeks', saving: 'Save {percent} vs. one-time purchase' },
    querySelector: s => ({ '[value="once"]': once, '[value="repeat"]': repeat, '[data-plan]': pills, '[data-plan-group]': group,
      '[data-plan-saving]': saving, '[data-plan-saving-text]': spoken, '[data-once-price]': oncePrice, '[data-plan-price]': price }[s] || {}),
  });
  const quantity = Object.assign(new EventTarget(), { value: '1', reportValidity: () => true });
  const product = { querySelector: s => ({ '[data-purchase-options]': box, '[data-quantity]': quantity, '[data-plan-checkout]': Object.assign(new EventTarget(), { hidden: true }) }[s]) };
  const root = { hasAttribute: () => true, toggleAttribute() {}, removeAttribute() {}, querySelector: () => ({ dataset: { currency: 'USD' } }) };
  const element = pillElement, text = pillShown;
  const open = async (plans, lang = 'en') => {
    const ctx = { window: { MerqaShopping: shopping() }, location: { origin: 'https://store.example' }, URL, URLSearchParams, AbortController, clearTimeout, setTimeout,
      document: { body: { dataset: {} }, documentElement: { lang }, querySelectorAll: () => [], addEventListener() {}, createElement: element },
      fetch: async () => ({ ok: true, json: async () => ({ data: { plans } }) }), MutationObserver: class { observe() {} disconnect() {} } };
    runInNewContext(readFileSync(new URL('./theme/assets/product.js', import.meta.url), 'utf8'), ctx);
    const controller = new AbortController();
    box.hidden = true; pills.dataset = {};
    ctx.purchaseOptions(root, product, { dataset: { variantId: '11', available: 'true' } }, [{ id: '11', price: 2700 }], controller.signal);
    await new Promise(setImmediate);
    const state = { badge: saving.hidden ? '' : saving.textContent, once: oncePrice.textContent, price: price.textContent, pills: pills.nodes.map(node => text(node.kids[1])) };
    heard = { badge: spoken.textContent, pills: pills.nodes.map(node => pillSaid(node.kids[1])) };
    controller.abort();
    return state;
  };
  // What a screen reader is given for the last product opened: the saving as a sentence wherever one is shown, and nothing where none is.
  let heard;
  const plan = (id, weeks, discount_bps, unit, extra = { one_time_unit: 2700 }) => ({ id, currency: 'USD', product_id: 10, variant_id: 11, weeks, discount_bps, unit, subtotal: unit, ...extra });
  // $32.00 list price on sale for $27.00. A 20% plan costs $25.60: 5% under the price beside it, not 20%.
  assert.deepEqual(await open([plan('a', 4, 2000, 2560)]), { badge: '−5%', once: '$27.00', price: '$25.60', pills: ['Every 4 weeks'] });
  assert.deepEqual(heard, { badge: 'Save 5% vs. one-time purchase', pills: ['Every 4 weeks'] });
  // A 10% plan costs what the sale already does: nothing to claim, on the choice or on its frequency.
  assert.deepEqual(await open([plan('a', 4, 2000, 2560), plan('b', 6, 1000, 2700)]),
    { badge: '−5%', once: '$27.00', price: '$25.60', pills: ['Every 4 weeks −5%', 'Every 6 weeks'] });
  assert.deepEqual(heard, { badge: 'Save 5% vs. one-time purchase', pills: ['Every 4 weeks Save 5% vs. one-time purchase', 'Every 6 weeks'] });
  assert.deepEqual(await open([plan('b', 6, 1000, 2700)]), { badge: '', once: '$27.00', price: '$27.00', pills: ['Every 6 weeks'] });
  assert.deepEqual(heard, { badge: '', pills: ['Every 6 weeks'] }, 'a sentence from the plan before does not linger');
  // Two frequencies that save the same name it once, on the choice.
  assert.deepEqual((await open([plan('a', 4, 2000, 2560), plan('b', 6, 2000, 2560)])).pills, ['Every 4 weeks', 'Every 6 weeks']);
  assert.deepEqual(heard, { badge: 'Save 5% vs. one-time purchase', pills: ['Every 4 weeks', 'Every 6 weeks'] });
  // Under one percent, or a store that sends no one-time price: the plan's own rate is never shown as a saving.
  assert.equal((await open([plan('a', 4, 2000, 2690)])).badge, '');
  assert.equal(heard.badge, '');
  assert.deepEqual(await open([plan('a', 4, 2000, 2560, {})]), { badge: '', once: '$27.00', price: '$25.60', pills: ['Every 4 weeks'] });
  assert.equal(heard.badge, '');
  // Arabic keeps the sign with its number: the locale's own marks place it, not a glued-on character.
  const arabic = (await open([plan('a', 4, 2000, 2560)], 'ar')).badge;
  assert.equal(arabic, new Intl.NumberFormat('ar', { style: 'percent', maximumFractionDigits: 0, signDisplay: 'exceptZero' }).format(-0.05).replace('-', '−'));
  assert.match(arabic, /[\u200e\u061c]−/);
  // The sentence carries the locale's plain percentage, as checkout's does: no sign to be read as "minus".
  const plain = new Intl.NumberFormat('ar', { style: 'percent', maximumFractionDigits: 0 }).format(0.05);
  assert.equal(heard.badge, 'Save ' + plain + ' vs. one-time purchase');
  assert.doesNotMatch(plain, /[-−]/);
});

test('the saving label is hidden from screen readers, which get a sentence in every language', () => {
  const snippet = readFileSync(new URL('./theme/snippets/purchase-options.liquid', import.meta.url), 'utf8');
  assert.match(snippet, /data-saving="\{\{ 'checkout\.purchase_saving' \| t \| escape \}\}"/);
  assert.match(snippet, /<span class="purchase-saving" data-plan-saving aria-hidden="true" hidden><\/span> <span class="visually-hidden" data-plan-saving-text><\/span>/);
  assert.doesNotMatch(snippet, /aria-label/);
  const script = readFileSync(new URL('./theme/assets/product.js', import.meta.url), 'utf8');
  assert.doesNotMatch(script.slice(script.indexOf('function purchaseOptions'), script.indexOf('const load = async')), /aria-label|ariaLabel/);
  const dir = new URL('./theme/locales/', import.meta.url);
  const names = readdirSync(dir).filter(name => name.endsWith('.json') && !name.endsWith('.schema.json'));
  assert.equal(names.length, 16);
  for (const name of names) {
    const { products, checkout, customer } = JSON.parse(readFileSync(new URL(name, dir), 'utf8'));
    assert.equal(checkout.purchase_saving.split('{percent}').length, 2, name + ' names the saving once');
    for (const key of ['recurring', 'next_charge', 'subscription_note', 'review_plan']) assert.ok(products[key]?.trim(), name + ' products.' + key);
    // The date is the first renewal, after the payment taken at checkout: never the account's bare "next charge".
    assert.equal(products.next_charge.toLowerCase().includes(customer.subscriptions.next.toLowerCase()), false, name);
  }
  // Chinese names the offer as the account and checkout do.
  const chinese = JSON.parse(readFileSync(new URL('zh-CN.json', dir), 'utf8'));
  assert.equal(chinese.products.recurring, chinese.checkout.purchase_title);
  assert.doesNotMatch(JSON.stringify([chinese.products.recurring, chinese.products.review_plan, chinese.products.subscription_note, chinese.products.next_charge]), /定期购/);
});

test('a single download resets quantity on the product page and in quick view', () => {
  for (const quick of [false, true]) {
    const page = browser([
      {id: '2', options: ['Blue'], price: 4900, available: true},
      {id: '3', options: ['Red'], price: 1900, available: true, file_only: true, single_download: true},
    ], 2, quick);
    page.select('Red');
    assert.equal(page.quantity.value, '1');
    assert.equal(page.stepper.hidden, true);
    page.select('Blue');
    assert.equal(page.stepper.hidden, false);
    assert.equal(page.quantity.value, '1');
  }
});
