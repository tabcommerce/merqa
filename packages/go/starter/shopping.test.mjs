import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';
function model() {
  const window = {};
  runInNewContext(readFileSync(new URL('./theme/assets/shopping-model.js', import.meta.url), 'utf8'), {window, AbortController, setTimeout, clearTimeout});
  return window.MerqaShopping;
}
const deferred = () => { let resolve, reject; const promise = new Promise((a,b) => {resolve=a;reject=b;}); return {promise,resolve,reject}; };
test('cart writes are single flight and uncertain results require a read before another write', async () => {
  const pending = deferred(), calls = [], cart = {items: [{key:'a',quantity:1}],total:1200};
  const m = model().cart({request: (...args) => {calls.push(args);return calls.length===1?pending.promise:Promise.resolve(cart);}});
  const first=m.write('cart/items','POST',{id:1,quantity:1});
  assert.equal(m.state.busy,true);
  assert.equal(await m.write('cart/items','POST',{id:1,quantity:1}),false);
  assert.equal(await m.read(),false);
  pending.reject(new Error('connection lost')); await first;
  assert.equal(m.state.needsRead,true);assert.equal(m.state.busy,false);
  assert.equal(await m.write('cart/items','POST',{id:1,quantity:1}),false);assert.equal(calls.length,1);
  assert.equal(await m.read(),true);assert.equal(m.state.needsRead,false);assert.equal(m.state.data,cart);
  assert.equal(await m.write('cart/items/a','PUT',{quantity:2}),true);assert.equal(calls.length,3);
});
test('a write the server refused (4xx) leaves the cart usable without a reload', async () => {
  const cart={items:[],discounts:[],total:0};let calls=0;
  const m=model().cart({request:async(path)=>{calls++;if(path==='cart/coupons'){const e=new Error('Coupon "nope" does not exist.');e.rejected=true;throw e;}return cart;}});
  assert.equal(await m.write('cart/coupons','POST',{code:'nope'}),false);
  assert.equal(m.state.needsRead,false);assert.equal(m.state.error.rejected,true);
  assert.equal(await m.write('cart/items','POST',{id:1,quantity:1}),true);assert.equal(calls,2);assert.equal(m.state.error,null);
});
test('preview never calls the cart transport',async()=>{
  let calls=0;const m=model().cart({preview:true,request:async()=>{calls++;}});
  await m.read();await m.write('cart/items','POST',{id:1,quantity:1});assert.equal(calls,0);
});
test('quick view discards closed and superseded requests and can retry',async()=>{
  const a=deferred(),b=deferred(),c=deferred(),values=[];const reads=[a,b,c];
  const m=model().latest({load:()=>reads.shift().promise,change:s=>values.push(s)});
  const one=m.open('a');const two=m.open('b');a.resolve('old');await one;
  assert.equal(values.at(-1).status,'loading'); b.resolve('new');await two;assert.equal(values.at(-1).data,'new');
  const three=m.open('c');m.close();c.resolve('closed');await three;assert.equal(values.at(-1).status,'closed');
  let fail=true;const r=model().latest({load:async()=>{if(fail)throw new Error('offline');return 'ready';},change:s=>values.push(s)});
  await r.open('a');assert.equal(values.at(-1).status,'error');fail=false;await r.open('a');assert.equal(values.at(-1).data,'ready');
});
test('failed reconciliation keeps writes blocked until an authoritative read succeeds', async () => {
  let available=false, calls=0;
  const m=model().cart({request:async()=>{calls++;if(!available)throw new Error('offline');return {items:[],discounts:[],total:0};}});
  await m.write('cart/items','POST',{id:1,quantity:1});await m.read();
  assert.equal(m.state.needsRead,true);assert.equal(m.state.busy,false);
  await m.write('cart/items','POST',{id:1,quantity:1});assert.equal(calls,2);
  available=true;await m.read();assert.equal(m.state.needsRead,false);assert.equal(m.state.data.total,0);
});
function cartFixture(drawer = null) {
  let change, click;
  const state = {busy:false};
  const document={activeElement:null,documentElement:{lang:'en'},body:{dataset:{}},addEventListener(type,fn){if(type==='click' && !click)click=fn;}};
  class Element {
    dataset={};children=[];isConnected=true;hidden=false;
    set disabled(value){this.off=value;if(value&&document.activeElement===this)document.activeElement=null;}
    get disabled(){return this.off;}
    append(...children){this.children.push(...children);}
    replaceChildren(...children){this.children=children;}
    setAttribute(){} addEventListener(){} focus(){document.activeElement=this;}
  }
  const items=new Element(), nodes=new Map();
  const checkout=new Element(); checkout.setAttribute=(key,value)=>{checkout[key]=value;};
  const root=new Element();root.dataset={labelQuantity:'Quantity',labelRemove:'Remove'};
  const controls=()=>{const out=[];const walk=el=>{if(el?.dataset?.cartKey)out.push(el);(el?.children||[]).forEach(c=>typeof c==='object'&&walk(c));};items.children.forEach(walk);return out;};
  root.querySelector=s=>s==='[data-cart-items]'?items:(nodes.has(s)?nodes.get(s):(nodes.set(s,new Element()),nodes.get(s)));
  root.querySelectorAll=s=>s==='[data-cart-key]'?controls():s==='[data-cart-checkout]'?[checkout]:[];
  document.querySelector=s=>s==='[data-cart]'?root:s==='[data-cart-drawer]'?drawer:null;
  document.querySelectorAll=s=>s.includes('[data-cart] input')?controls().filter(()=>!s.includes(':not([data-cart-key])')):[];
  document.createElement=()=>new Element();document.createElementNS=()=>new Element();
  const window={addEventListener(){},MerqaShopping:{...model(),cart(options){change=next=>{Object.assign(state,next);options.change(state);};return {state,read(){},write:async()=>{change({data:data(1)});return true;}};}},MerqaDialogs:{open(){}}};
  runInNewContext(readFileSync(new URL('./theme/assets/cart.js',import.meta.url),'utf8'),{window,document,URLSearchParams,URL,Intl,location:{href:'http://shop.test/'}});
  const data=quantity=>({items:[{key:'a',id:42,title:'Shirt',quantity,total:quantity*100}],discounts:[],currency:'USD',currency_decimals:2,total:quantity*100});
  return {change,document,root,controls,checkout,data,Element,click};
}

test('the drawer clears the add confirmation when the added line disappears', async () => {
  const {change,root,click,data}=cartFixture({open:true,addEventListener(){},removeEventListener(){}});
  const note=root.querySelector('[data-cart-added]'), text={};
  note.hidden=true;note.querySelector=()=>text;
  const product={querySelector:()=>({value:'1',checkValidity:()=>true})};
  const add={dataset:{variantId:'42'},setAttribute(){},removeAttribute(){},closest:s=>s==='[data-product]'?product:null};
  for(const items of [[],[{...data(1).items[0],key:'other'}]]){
    await click({target:{closest:s=>s==='[data-add-to-cart]'?add:null},preventDefault(){}});
    assert.equal(note.hidden,false);
    change({busy:false,data:{...data(1),items}});
    assert.equal(note.hidden,true);
    assert.equal(text.textContent,'');
  }
});

test('cart shipping messages follow the current cart when physical goods are added or removed', () => {
  const {change,document,root,data,Element}=cartFixture();
  const note=new Element(), bar=new Element();
  bar.dataset={threshold:'5000',currency:'USD'};
  bar.querySelector=()=>({style:{},append(){},replaceChildren(){}});
  const query=root.querySelectorAll;
  root.querySelectorAll=s=>s==='[data-cart-shipping-note]'?[note]:query(s);
  document.querySelectorAll=s=>s==='[data-free-shipping]'?[bar]:[];
  for(const needs_shipping of [false,true,false]){
    change({busy:false,data:{...data(1),needs_shipping,subtotal:100,discount_total:0}});
    assert.equal(bar.hidden,!needs_shipping);
    assert.equal(note.hidden,!needs_shipping);
  }
});

test('line controls stay usable while the cart updates, and focus moves to the replacement row', () => {
  const {change,document,controls,checkout,data}=cartFixture();
  change({busy:false,data:data(1)});
  change({busy:false,data:{...data(1),problems:[{code:'gift_shortfall',message:'Gift unavailable'}]}});
  assert.equal(checkout['aria-disabled'],'false');
  change({busy:false,data:{...data(1),problems:[{code:'out_of_stock',message:'Item unavailable'}]}});
  assert.equal(checkout['aria-disabled'],'true');
  change({busy:false,data:data(1)});
  const original=controls().find(el=>el.dataset.cartAction==='increase');assert.ok(original);original.focus();
  change({busy:true,data:data(1)});assert.equal(document.activeElement,original); // not disabled, so focus stays
  change({busy:false,data:data(2)});
  assert.equal(document.activeElement?.dataset.cartAction,'increase');
  assert.notEqual(document.activeElement,original);
});
test('a completed add never closes a newer product quick view', async () => {
  const pending=deferred(), actions=[];let click;
  const quick={open:true},drawer={},product={isConnected:true,querySelector:()=>({value:'1',checkValidity:()=>true})};
  const attrs=new Map();
  const add={disabled:false,dataset:{variantId:'42'},setAttribute:(k,v)=>attrs.set(k,v),removeAttribute:k=>attrs.delete(k),closest:s=>s==='[data-product]'?product:s==='[data-quick-view]'?quick:null};
  const window={addEventListener(){},MerqaShopping:{...model(),cart:()=>({state:{busy:false},write:()=>pending.promise})},MerqaDialogs:{opener:()=>({}),close:()=>actions.push('close'),open:()=>actions.push('open')}};
  const document={body:{dataset:{}},querySelector:s=>s==='[data-cart-drawer]'?drawer:null,addEventListener:(event,fn)=>{if(event==='click')click=fn;}};
  runInNewContext(readFileSync(new URL('./theme/assets/cart.js',import.meta.url),'utf8'),{window,document,URLSearchParams});
  const operation=click({target:{closest:s=>s==='[data-add-to-cart]'?add:null},preventDefault(){}});
  assert.equal(attrs.get('aria-busy'),'true'); // the pressed button shows it is working
  product.isConnected=false; // Opening another product replaces the old quick-view content.
  pending.resolve(true);await operation;
  assert.deepEqual(actions,[]);
  assert.equal(attrs.has('aria-busy'),false);
});

test('preview cart scenarios render isolated fixtures and reject every transport write', async () => {
  for(const scenario of ['empty','filled','error']) {
    let calls=0,changed=0;
    const m=model().cart({preview:true,scenario,request:()=>{calls++;throw new Error('must not call Woo');},change:()=>changed++});
    assert.equal(await m.read(),true);
    assert.equal(m.state.data.items.length,scenario==='empty'?0:1);
    assert.equal(Boolean(m.state.error),scenario==='error');
    const before=JSON.stringify(m.state.data);
    assert.equal(await m.write('cart/items','POST',{id:987,quantity:2}),false);
    assert.equal(JSON.stringify(m.state.data),before);
    assert.equal(calls,0);assert.equal(changed,1);
  }
  const next=model().cart({preview:true,request:()=>{throw new Error('network');}});
  await next.read();assert.equal(next.state.data.items.length,0);
});

// The cart renders price disclosures before either consent purpose is granted.
test('a cart line on sale strikes through its regular price; a full-price line strikes nothing', () => {
  let change;
  const document={activeElement:null,documentElement:{lang:'en-US'},body:{dataset:{}},addEventListener(){}};
  class Element {
    dataset={};children=[];isConnected=true;hidden=false;
    constructor(tag){this.tag=tag;}
    append(...children){this.children.push(...children);}
    replaceChildren(...children){this.children=children;}
    setAttribute(){} toggleAttribute(){} addEventListener(){} focus(){}
  }
  const items=new Element('ul'), nodes=new Map();
  const root=new Element('div');root.dataset={labelQuantity:'Quantity',labelRemove:'Remove'};
  root.querySelector=s=>s==='[data-cart-items]'?items:(nodes.has(s)?nodes.get(s):(nodes.set(s,new Element('div')),nodes.get(s)));
  root.querySelectorAll=()=>[];
  const labels = {
    '[data-shopping-labels]': { dataset: { each: 'each', priorPrice: 'Lowest price' } },
    '[data-price-notice-labels]': { dataset: { included: 'VAT included', calculated: 'Shipping costs', delivery: 'Delivery time' } },
  };
  document.querySelector = s => s === '[data-cart]' ? root : labels[s] || null;
  document.createTextNode = textContent => ({ textContent });
  document.querySelectorAll=()=>[];
  document.createElement=tag=>new Element(tag);
  document.createElementNS=()=>new Element('svg');
  const window={addEventListener(){},MerqaShopping:{...model(),cart(options){change=options.change;return {state:{busy:false},read(){}};}}};
  window.MerqaConsent = { get: () => ({ mode: 'required', analytics: false, marketing: false }) };
  runInNewContext(readFileSync(new URL('./theme/assets/price-information.js', import.meta.url), 'utf8'), { window, document });
  runInNewContext(readFileSync(new URL('./theme/assets/cart.js',import.meta.url),'utf8'),{window,document,URLSearchParams,URL,Intl,location:{href:'http://shop.test/'}});
  change({busy:false,data:{items:[
    {key:'sale',title:'Shirt',quantity:2,subtotal:3000,compare_at_subtotal:4000,total:3000,
      unit_price: { amount: 1250, reference: 'kg' }, lowest_prior_price: 1000,
      tax_shipping_notice: { tax: 'included', shipping: 'calculated', shipping_url: '/shipping/' },
      delivery_time: { text: '2–3 days' } },
    {key:'full',title:'Hat',quantity:1,subtotal:2500,total:2500,max_quantity:1},
  ],discounts:[],currency:'USD',currency_decimals:2,subtotal:5500,discount_total:0,shipping_total:0,tax_total:0,total:5500,problems:[]}});
  const struck=row=>{const out=[];const walk=el=>{if(el?.tag==='s')out.push(el.textContent);(el?.children||[]).forEach(c=>typeof c==='object'&&walk(c));};walk(row);return out;};
  const [sale,full]=items.children;
  assert.deepEqual(struck(sale),['$40.00']); // the line total's original; the unit price shows what is paid
  assert.deepEqual(struck(full),[]);
  const texts=row=>{const out=[];const walk=el=>{if(typeof el?.textContent==='string')out.push(el.textContent);(el?.children||[]).forEach(c=>typeof c==='object'&&walk(c));};walk(row);return out;};
  assert.ok(texts(sale).includes('$15.00 each'),'2 on a line show the unit price');
  assert.ok(!texts(full).some(t=>t.endsWith(' each')),'a single item shows no unit price');
  for (const disclosure of ['$12.50 / kg', 'Lowest price $10.00', 'VAT included · ', 'Shipping costs', 'Delivery time 2–3 days']) {
    assert.ok(texts(sale).includes(disclosure), disclosure);
  }
  const link = sale.children.flatMap(child => child.children)
    .flatMap(child => child.children || []).find(child => child.href === '/shipping/');
  assert.equal(link?.tag, 'a');
  const steps=row=>{const out={};const walk=el=>{if(el?.dataset?.cartAction)out[el.dataset.cartAction]=el;(el?.children||[]).forEach(c=>typeof c==='object'&&walk(c));};walk(row);return out;};
  assert.equal(steps(full).increase.disabled,true,'the stepper stops at the line\'s max_quantity');
  assert.equal(steps(sale).increase.disabled,false);
});

test('quantity steps during a write add up to one later write with the last value, then settle once', async () => {
  const timers=[];const schedule=(fn)=>{timers.push(fn);return timers.length;};const fire=()=>{const t=timers.splice(0);t.forEach(fn=>fn&&fn());};
  const writes=[];let release;const cart={state:{busy:false}};let settled=0;
  const q=model().quantities({cart,schedule,cancel:id=>{if(id)timers[id-1]=null;},settled:()=>settled++,write:(key,quantity)=>{writes.push([key,quantity]);cart.state.busy=true;return new Promise(r=>{release=()=>{cart.state.busy=false;r(true);};});}});
  q.set('a',2);fire();
  assert.deepEqual(writes,[['a',2]]);assert.equal(q.settling,true);
  q.set('a',3);q.set('a',4);fire(); // stepped twice while the first write is in flight
  assert.equal(writes.length,1);assert.equal(q.wanted('a'),4);
  release();await new Promise(r=>setTimeout(r));
  assert.deepEqual(writes,[['a',2],['a',4]]);assert.equal(settled,0);
  release();await new Promise(r=>setTimeout(r));
  assert.equal(settled,1);assert.equal(q.settling,false);assert.equal(q.wanted('a'),undefined);
});
test('a refused quantity write drops that line\'s edits and settles to the server cart', async () => {
  const cart={state:{busy:false}};let settled=0;
  const q=model().quantities({cart,schedule:fn=>(fn(),1),cancel(){},settled:()=>settled++,write:async()=>false});
  q.set('a',9);await new Promise(r=>setTimeout(r));
  assert.equal(q.wanted('a'),undefined);assert.equal(q.settling,false);assert.equal(settled,1);
});
test('a quantity edit waits while another cart request is in flight', async () => {
  const cart={state:{busy:true}};const writes=[];
  const q=model().quantities({cart,schedule:fn=>(fn(),1),cancel(){},write:async(k,n)=>{writes.push(n);return true;}});
  q.set('a',2);assert.deepEqual(writes,[]);assert.equal(q.settling,true);
  cart.state.busy=false;await q.flush();assert.deepEqual(writes,[2]);
});

test('refreshing the cart section restores the loaded cart into the new markup without another request', () => {
  const handlers = new Map();
  const data = { items: [], discounts: [], total: 0, currency: 'USD', currency_decimals: 2 };
  const state = { busy: false, data };
  let reads = 0;
  const empty = { hidden: true }, content = { hidden: false };
  const nodes = new Map([
    ['[data-cart-empty]', empty], ['[data-cart-content]', content],
    ['[data-cart-items]', { replaceChildren() {} }], ['[data-cart-discounts]', { replaceChildren() {} }],
  ]);
  const root = { querySelector: selector => nodes.get(selector), querySelectorAll: () => [], setAttribute() {} };
  let current = null;
  const document = {
    body: { dataset: {} }, documentElement: { lang: 'en' },
    querySelector: selector => selector === '[data-cart]' ? current : null,
    querySelectorAll: () => [],
    addEventListener: (name, fn) => handlers.set(name, fn),
  };
  const window = { addEventListener() {}, MerqaShopping: { ...model(), cart: () => ({ state, read() { reads++; } }) } };
  runInNewContext(readFileSync(new URL('./theme/assets/cart.js', import.meta.url), 'utf8'), { window, document, URLSearchParams, Intl });
  current = root;
  handlers.get('merqa:section:load')?.({ target: { querySelector: document.querySelector } });
  assert.equal(empty.hidden, false);
  assert.equal(content.hidden, true);
  assert.equal(reads, 0);
});

test('a cart update gives focus back to a control it disabled, never to the page', () => {
  for (const [target, expected] of [['body', 0], ['button', 1]]) {
    let options = null, focused = 0;
    const control = { dataset: {}, isConnected: true, disabled: false, focus() { focused++; } };
    const body = { ...control };
    const document = {
      body, activeElement: target === 'body' ? body : control, documentElement: { lang: 'en' },
      querySelector: () => null, querySelectorAll: () => [], addEventListener() {},
    };
    const window = { addEventListener() {}, MerqaShopping: { ...model(), cart: (o) => { options = o; return { state: { data: null }, read() {} }; } } };
    runInNewContext(readFileSync(new URL('./theme/assets/cart.js', import.meta.url), 'utf8'), { window, document, URLSearchParams, Intl });
    options.change({ busy: true, data: null });
    document.activeElement = body; // a disabled control loses focus to the page
    options.change({ busy: false, data: null });
    // In the editor's cross-origin preview the browser reports any focus() that the visitor did not start.
    assert.equal(focused, expected, target);
  }
});

test('sample data from `merqa theme dev --data sample` (its merqa-data meta) opens the sample cart instead of reading Woo', () => {
  for (const [meta, expected] of [['sample', { preview: true, scenario: 'filled' }], ['live', { preview: false, scenario: null }]]) {
    let options = null;
    const document = {
      body: { dataset: {} }, documentElement: { lang: 'en' },
      querySelector: (selector) => (selector === 'meta[name="merqa-data"]' ? { content: meta } : null),
      querySelectorAll: () => [], addEventListener() {},
    };
    const window = { __MERQA_PREVIEW__: true, addEventListener() {}, MerqaShopping: { ...model(), cart: (o) => { options = o; return { state: { data: null }, read() {} }; } } };
    runInNewContext(readFileSync(new URL('./theme/assets/cart.js', import.meta.url), 'utf8'), { window, document, URLSearchParams, Intl, location: { search: '' } });
    assert.equal(options.preview, expected.preview, meta);
    assert.equal(options.scenario ?? null, expected.scenario, meta);
  }
});
// WEB-11: the note shares the cart's single-flight lane: it waits for a quantity write in flight, then writes through it.
test('a cart note waits for quantity writes and uses the cart lane', async () => {
  const pending = deferred(), calls = [], m = model();
  const reply = body => ({items: [], discounts: [], total: 0, note: body?.note || ''});
  const cart = m.cart({request: (path, method, body) => {calls.push([path, method, body]); if (calls.length === 1) return pending.promise; if (body?.note === 'refused') {const e = new Error('Too long.'); e.rejected = true; return Promise.reject(e);} return Promise.resolve(reply(body));}});
  let settling = true;
  const write = m.serial({cart, busy: () => settling, pause: () => new Promise(r => setTimeout(r, 1))});
  const first = cart.write('cart/items/a', 'PUT', {quantity: 2});
  const note = write('cart/note', 'PUT', {note: 'gift'});
  await new Promise(r => setTimeout(r, 10));
  assert.equal(calls.length, 1, 'the note waited for the quantity write in flight');
  pending.resolve(reply()); await first;
  await new Promise(r => setTimeout(r, 10));
  assert.equal(calls.length, 1, 'the note waited while quantity edits were still settling');
  settling = false;
  assert.equal(await note, true);
  assert.deepEqual(calls[1], ['cart/note', 'PUT', {note: 'gift'}]);
  assert.equal(cart.state.data.note, 'gift', 'the cart holds the saved note');
  assert.equal(await write('cart/note', 'PUT', {note: 'refused'}), false);
  assert.equal(cart.state.error.message, 'Too long.');
});
// WEB-12: Safari before 17.4 has no AbortSignal.any; older ones no AbortSignal.timeout.
test('timeout signals work without AbortSignal.any or AbortSignal.timeout', async () => {
  const window = {};
  runInNewContext(readFileSync(new URL('./theme/assets/shopping-model.js', import.meta.url), 'utf8'), {window, AbortController, AbortSignal: {}, setTimeout, clearTimeout});
  const timed = window.MerqaShopping.timeoutSignal(5);
  assert.equal(timed.aborted, false);
  await new Promise(r => setTimeout(r, 20));
  assert.equal(timed.aborted, true);
  assert.equal(timed.reason.name, 'TimeoutError', 'a timeout is not mistaken for a superseded request');
  const outer = new AbortController();
  const joined = window.MerqaShopping.timeoutSignal(10000, outer.signal);
  outer.abort();
  assert.equal(joined.aborted, true);
  assert.equal(joined.reason.name, 'AbortError');
  const early = new AbortController(); early.abort();
  assert.equal(window.MerqaShopping.timeoutSignal(10000, early.signal).aborted, true);
});
// WEB-14: theme prices use the store's minor units, as checkout does.
test('money follows the store currency decimals', () => {
  const model_ = model(), m = {money: (...args) => model_.money(...args).replace(/\s/g, ' ')};
  assert.equal(m.money(123456, 'JPY', 0, 'en'), '¥123,456');
  assert.equal(m.money(1250, 'USD', 2, 'en'), '$12.50');
  assert.equal(m.money(12345, 'KWD', 3, 'en'), 'KWD 12.345');
  assert.equal(m.money(1250, 'EUR', 2, 'de'), '12,50 €');
  assert.equal(m.money(1250, 'NOTACODE!', 2, 'en'), '');
});

test('a theme dev run that keeps its own sample cart (merqa-cart meta) uses it like a store cart', () => {
  for (const [metas, search, expected] of [
    [{ 'merqa-data': 'sample', 'merqa-cart': 'sample' }, '', { preview: false, scenario: null }],
    [{ 'merqa-data': 'sample', 'merqa-cart': 'sample' }, '?__merqa_scenario=empty', { preview: true, scenario: 'empty' }],
    [{ 'merqa-data': 'sample' }, '', { preview: true, scenario: 'filled' }],
  ]) {
    let options = null;
    const document = {
      body: { dataset: {} }, documentElement: { lang: 'en' },
      querySelector: (selector) => { const name = /meta\[name="([a-z-]+)"\]/.exec(selector)?.[1]; return name && metas[name] ? { content: metas[name] } : null; },
      querySelectorAll: () => [], addEventListener() {},
    };
    const window = { __MERQA_PREVIEW__: true, addEventListener() {}, MerqaShopping: { ...model(), cart: (o) => { options = o; return { state: { data: null }, read() {} }; } } };
    runInNewContext(readFileSync(new URL('./theme/assets/cart.js', import.meta.url), 'utf8'), { window, document, URLSearchParams, Intl, location: { search } });
    assert.equal(options.preview, expected.preview, JSON.stringify(metas) + search);
    assert.equal(options.scenario ?? null, expected.scenario, JSON.stringify(metas) + search);
  }
});

test('cart variant text drops only whole values the title carries', () => {
  const {variantText} = model();
  const opts = (...values) => values.map((value, i) => ({name: 'o' + i, value}));
  // The letter S in "Sweater" and M in "Merino" are not the sizes S and M.
  assert.equal(variantText('Merino Crew Sweater', opts('S', 'Oat')), 'S / Oat');
  assert.equal(variantText('Merino Crew Sweater', opts('M', 'Oat')), 'M / Oat');
  // Woo names a variation "Product - Value, Value": those whole values are already said.
  assert.equal(variantText('Tee - Blue, M', opts('Blue', 'M')), '');
  assert.equal(variantText('Tee - blue, m', opts('Blue', 'M')), '');
  assert.equal(variantText('Tee - Blue', opts('Blue', 'M')), 'M');
  // A value only inside the product name part still shows.
  assert.equal(variantText('Blue Tee', opts('Blue')), 'Blue');
  assert.equal(variantText('Tee', []), '');
  assert.equal(variantText('Tee', undefined), '');
});

test('a gift line can be removed but not re-counted', async () => {
  let change; const writes=[];
  const document={activeElement:null,documentElement:{lang:'en'},body:{dataset:{}},addEventListener(){}};
  class Element {
    dataset={};children=[];isConnected=true;hidden=false;listeners={};classList={add(){}};
    append(...children){this.children.push(...children);}
    prepend(...children){this.children.unshift(...children);}
    replaceChildren(...children){this.children=children;}
    setAttribute(){} removeAttribute(){} toggleAttribute(){} focus(){}
    addEventListener(type,fn){this.listeners[type]=fn;}
  }
  const items=new Element(), nodes=new Map();
  const root=new Element();root.dataset={labelQuantity:'Quantity',labelRemove:'Remove',labelGift:'Free gift'};
  root.querySelector=s=>s==='[data-cart-items]'?items:(nodes.has(s)?nodes.get(s):(nodes.set(s,new Element()),nodes.get(s)));
  root.querySelectorAll=()=>[];
  document.querySelector=s=>s==='[data-cart]'?root:null;
  document.querySelectorAll=()=>[];
  document.createElement=()=>new Element();document.createElementNS=()=>new Element();
  const window={addEventListener(){},MerqaShopping:{...model(),cart(options){change=options.change;return {state:{busy:false},read(){},write(path,method){writes.push([path,method]);return Promise.resolve();}};}}};
  runInNewContext(readFileSync(new URL('./theme/assets/cart.js',import.meta.url),'utf8'),{window,document,URLSearchParams,URL,Intl,setTimeout,clearTimeout,location:{href:'http://shop.test/'}});
  change({busy:false,data:{items:[{key:'paid',title:'Mug',quantity:2,total:5600},{key:'gift',title:'Tote',quantity:1,subtotal:0,total:0,is_gift:true,gift_title:'Welcome gift',gift_value:2400}],discounts:[{code:'',method:'automatic',title:'Welcome gift',amount:0,gift_value:2400}],currency:'USD',currency_decimals:2,total:5600}});
  const actions=row=>{const out={};const walk=el=>{if(el?.dataset?.cartAction)out[el.dataset.cartAction]=el;(el?.children||[]).forEach(c=>typeof c==='object'&&walk(c));};walk(row);return out;};
  const text=el=>typeof el==='string'?el:[el.textContent||'',...(el.children||[]).map(text)].join('');
  const gift=items.children[1];
  // The gift reads like any sale line: title first, then the Free gift tag with the offer's name (once) and a text
  // Remove; the price column is $0.00 under its value at today's price, in the normal price styling.
  assert.equal(gift.children.length,3);
  const [,info,total]=gift.children;
  assert.equal(info.children[0].className,'line-title');
  assert.equal(text(info.children[0]),'Tote');
  assert.equal(info.children[1].className,'line-gift');
  assert.deepEqual(info.children[1].children.map(c=>[c.className,text(c)]),[['line-gift__tag','Free gift'],['line-gift__offer','Welcome gift·Remove']]);
  const remove=info.children[1].children[1].children[2];
  assert.equal(text(info).split('Welcome gift').length,2);
  assert.doesNotMatch(text(info),/Quantity/);
  assert.deepEqual(total.children.map(c=>[c.className,text(c)]),[['line-compare','$24.00'],[undefined,'$0.00']]);
  // No controls row: declining the offer is the text Remove on the offer line, like a discount code's.
  assert.ok(!gift.children.some(c=>/line-actions/.test(c.className||'')));
  assert.deepEqual([remove.className,remove.dataset.cartAction,remove.dataset.cartKey],['link-button','remove','gift']);
  // The offer takes nothing off the total; its summary row names it with a blank amount, never Free or -$0.00.
  const summary=nodes.get('[data-cart-discounts]').children[0];
  assert.equal(text(summary.children[1]),'');
  // The shopper can decline the gift (its one action); its quantity is the offer's, so there is no stepper.
  assert.deepEqual(Object.keys(actions(gift)),['remove']);
  assert.deepEqual(Object.keys(actions(items.children[0])).sort(),['decrease','increase','quantity','remove']);
  actions(gift).remove.listeners.click();
  await new Promise(done=>setTimeout(done,20));
  assert.deepEqual(writes,[['cart/items/gift','DELETE']]);
  // Without gift_value there is nothing to strike: just $0.00.
  change({busy:false,data:{items:[{key:'gift',title:'Tote',quantity:1,subtotal:0,total:0,is_gift:true,gift_title:'Welcome gift'}],discounts:[{code:'',method:'automatic',title:'Welcome gift',amount:0}],currency:'USD',currency_decimals:2,total:0}});
  assert.deepEqual(items.children[0].children[2].children.map(text),['$0.00']);
});
// D5 (S6 acceptance): a gift the store ran out of read "Spring offer: 1 gift units are unavailable." in English in
// every language. The cart words a problem the theme knows by its code, and keeps the store's message otherwise.
test('cart problems the theme knows read in the shopper\'s language', () => {
  const words = model().problemText;
  assert.match(words([{code:'gift_shortfall',params:{amount_minor:1299,currency:'EUR',currency_decimals:2}}], {giftShortfall:'Nicht verfügbar.'}, 'de'), /12,99\s€/);
  const labels = {giftShortfall: 'Einige Geschenke dieses Angebots sind nicht mehr verfügbar.'};
  assert.equal(words([{code: 'gift_shortfall', message: 'Spring offer: 1 gift units are unavailable.'}, {code: 'price_changed', message: 'Prices changed.'}], labels),
    'Einige Geschenke dieses Angebots sind nicht mehr verfügbar. Prices changed.');
  assert.equal(words([{code: 'gift_shortfall', message: 'Spring offer: 1 gift units are unavailable.'}], {}), 'Spring offer: 1 gift units are unavailable.');
  assert.equal(words(undefined, labels), '');
});
test('money prints the shop money_format exactly as the server does (N-4: "70,21 €" in a German market)', () => {
  const page = (money) => {
    const window = {};
    const document = {getElementById: id => id === 'merqa-config' ? {textContent: JSON.stringify({money})} : null};
    runInNewContext(readFileSync(new URL('./theme/assets/shopping-model.js', import.meta.url), 'utf8'), {window, document, globalThis: {document}, AbortController, setTimeout, clearTimeout});
    return window.MerqaShopping;
  };
  const de = page({format: '{{amount_with_comma_separator}} €', currency: 'EUR'});
  assert.equal(de.money(7021, 'EUR', 2, 'de'), '70,21 €');
  assert.equal(de.money(123450, 'EUR', 2, 'de'), '1.234,50 €');
  assert.equal(de.money(-590, 'EUR', 2, 'de'), '-5,90 €');
  assert.equal(de.money(0, 'EUR', 2, 'de'), '0,00 €');
  // Another currency than the shop's is not put through the shop's symbol.
  assert.equal(de.money(1250, 'USD', 2, 'de').replace(/\s/g, ' '), '12,50 $');
  const zh = page({format: '€{{amount}}', currency: 'EUR'});
  assert.equal(zh.money(7021, 'EUR', 2, 'zh-CN'), '€70.21');
  const m = page({format: 'x', currency: 'EUR'});
  assert.equal(m.formatMoney('{{amount_with_space_separator}} €', 123456789, 2), '1 234 567,89 €');
  assert.equal(m.formatMoney("CHF {{amount_with_apostrophe_separator}}", 123450, 2), "CHF 1'234.50");
  assert.equal(m.formatMoney('¥{{amount}}', 1250, 0), '¥1,250');
  assert.equal(m.formatMoney('${{amount_no_decimals}}', 1250, 2), '$13');
  assert.equal(m.formatMoney('${{amount}}', 5, 2), '$0.05');
});

// The cart page with the real controller and model: only the network and the DOM are stand-ins.
async function cartPage({code = 'out_of_stock', refuse = () => false, lose = () => false, refuseRead = () => false, buyer = null, quantity = 1} = {}) {
  const listeners = new Map(), writes = [], visits = [], windowEvents = new Map();
  let note = '';
  class Node {
    dataset = {}; children = []; attrs = {}; on = {}; hidden = false; isConnected = true; value = ''; style = {};
    append(...nodes) { this.children.push(...nodes); }
    replaceChildren(...nodes) { this.children = nodes; }
    setAttribute(name, value) { this.attrs[name] = value; }
    getAttribute(name) { return this.attrs[name] ?? null; }
    removeAttribute(name) { delete this.attrs[name]; }
    toggleAttribute() {} focus() {} closest() { return null; }
    addEventListener(name, run) { (this.on[name] ||= []).push(run); }
    fire(name, event = {}) { return Promise.all((this.on[name] || []).map((run) => run({currentTarget: this, target: this, preventDefault() { event.prevented = true; }, ...event}))); }
    get all() { return this.children.flatMap((c) => (c instanceof Node ? [c, ...c.all] : [])); }
    querySelector() { return this.parts?.() ?? null; }
    querySelectorAll() { return this.all.filter((c) => /^(de|in)crease$/.test(c.dataset.cartAction)); }
    checkValidity() { return this.value === '' || Number(this.value) >= 1; }
    reportValidity() {}
  }
  const parts = new Map(), part = (selector) => { if (!parts.has(selector)) parts.set(selector, new Node()); return parts.get(selector); };
  const root = new Node(), link = part('[data-cart-checkout]'), field = part('[data-cart-note]'), error = part('[data-cart-error]');
  link.href = '/checkout'; field.parentElement = root;
  const company = part('[data-cart-company]'), select = part('[data-company-select]');
  company.dataset = {src: 'cart-company.js', personal: 'Personal order', terms: 'Net %days% days', deposit: 'Deposit (%percent%)', review: 'Needs approval'};
  company.querySelector = part;
  root.querySelector = part;
  root.querySelectorAll = (s) => s === '[data-cart-key]' ? part('[data-cart-items]').all.filter((c) => c.dataset.cartKey) : ['[data-cart-checkout]', '[data-cart-note]', '[data-cart-company]'].includes(s) ? [part(s)] : [];
  const product = new Node(), slot = new Node(), add = new Node();
  const amount = new Node(); amount.value = '1';
  slot.closest = () => product; product.querySelector = s => s === '[data-cart-error]' ? slot : amount;
  product.dispatchEvent = e => product.fire(e.type, {detail:e.detail});
  amount.matches = () => true; amount.closest = () => product;
  add.dataset = {variantId: '7'}; add.closest = (s) => s === '[data-add-to-cart]' ? add : s === '[data-product]' ? product : null;
  const document = {
    body: {dataset: {}}, documentElement: {lang: 'en'}, activeElement: null, addEventListener: (name, run) => listeners.set(name, run), getElementById: () => null,
    querySelector: (s) => s === '[data-cart]' ? root : s === '[data-shopping-labels]' ? {dataset: {error: 'Try again.'}} : null,
    querySelectorAll: (s) => s === '[data-cart-error]' ? [error, slot] : [], createElement: () => new Node(), createElementNS: () => Object.assign(new Node(), {classList: {add() {}}}),
  };
  const fetch = async (url, {method, body}) => {
    const path = url.split('/v1/')[1], sent = body && JSON.parse(body);
    if (method === 'GET' && refuseRead()) return {ok: false, status: 429, json: async () => ({error: {message: 'Try later.'}})};
    if (method !== 'GET') {
      writes.push([method, path, sent]);
      await new Promise((r) => setTimeout(r, 5));
      if (lose(path)) throw new TypeError('connection lost');
      if (refuse(path)) return {ok: false, status: 409, json: async () => ({error: {message: 'Only 1 left.', code}})};
      if (path === 'checkout/customer') buyer.company_location_id = sent.company_location_id; else if (path === 'cart/note') note = sent.note; else quantity = method === 'DELETE' ? 0 : sent.quantity;
    }
    const total = quantity * (buyer?.company_location_id ? 60 : 100);
    const cart = {...buyer, items: quantity ? [{key: 'a', title: 'Jar', quantity, total, subtotal: total, max_quantity: 5}] : [], discounts: [], note, total, subtotal: total, discount_total: 0, currency: 'USD', currency_decimals: 2};
    // The checkout answers with itself, its cart inside.
    return {ok: true, status: 200, json: async () => ({data: path === 'checkout/customer' ? {revision: '1', cart} : cart})};
  };
  const window = {addEventListener: (name, run) => windowEvents.set(name, run)};
  const context = {window, document, fetch, URL, URLSearchParams, Intl, AbortController, CustomEvent, setTimeout: (run, ms) => setTimeout(run, Math.min(ms, 20)), clearTimeout, location: {href: 'http://shop.test/cart', origin: 'http://shop.test', assign: (url) => visits.push(url)}};
  for (const file of ['shopping-model.js', 'cart.js']) runInNewContext(readFileSync(new URL(`./theme/assets/${file}`, import.meta.url), 'utf8'), context);
  document.head = {append: (script) => { runInNewContext(readFileSync(new URL(`./theme/assets/${script.src}`, import.meta.url), 'utf8'), context); script.onload(); }};
  const rest = (ms = 150) => new Promise((r) => setTimeout(r, ms));
  await rest(10);
  const control = (action) => part('[data-cart-items]').all.find((c) => c.dataset.cartAction === action);
  return {
    writes, visits, error, slot, rest, part, root, choose(id) { select.value = id; return select.fire('change'); }, product, edit(value, type = 'input') { amount.value = value; listeners.get(type)?.({target: amount}); }, add: () => listeners.get('click')({target: add, preventDefault() {}}), windowEvents, server: () => ({quantity, note}),
    reload: () => listeners.get('click')({target: {closest: (s) => s === '[data-cart-reload]'}, preventDefault() {}}),
    plus: () => control('increase').fire('click'), quantity: () => control('quantity'),
    type(value) { control('quantity').value = value; return control('quantity').fire('change'); },
    note(value) { field.value = value; field.fire('input'); field.fire('change'); },
    // A click the page did not stop follows the link.
    checkout() { const event = {}; const done = link.fire('click', event); if (!event.prevented) visits.push('/checkout'); return done; },
  };
}
test('emptying a quantity field keeps the last quantity the shopper asked for and never removes the line', async () => {
  const page = await cartPage();
  await page.type(''); await page.rest();
  assert.equal(page.quantity().value, 1); assert.deepEqual(page.writes, []);
  page.plus(); await page.type(''); await page.rest();
  assert.deepEqual(page.writes, [['PUT', 'cart/items/a', {quantity: 2}]]);
  assert.equal(page.server().quantity, 2);
});
test('a quantity over the limit becomes the limit, and zero or a fraction changes nothing', async () => {
  const page = await cartPage();
  for (const value of ['0', '-2', '1.5']) { await page.type(value); assert.equal(page.quantity().value, 1, value); }
  await page.type('99'); await page.rest();
  assert.deepEqual(page.writes, [['PUT', 'cart/items/a', {quantity: 5}]]);
});
test('a refused quantity stops the checkout that waited for it; the shopper can press it again', async () => {
  const page = await cartPage({refuse: (path) => path.startsWith('cart/items')});
  page.plus(); page.checkout(); await page.rest();
  assert.deepEqual(page.visits, []); assert.equal(page.error.textContent, 'Only 1 left.');
  page.checkout(); await page.rest();
  assert.deepEqual(page.visits, ['/checkout']);
});
test('a note saved after a refused quantity neither resumes checkout nor hides the refusal', async () => {
  const page = await cartPage({refuse: (path) => path.startsWith('cart/items')});
  page.plus(); page.note('Ring twice'); page.checkout(); await page.rest();
  assert.equal(page.server().note, 'Ring twice');
  assert.deepEqual(page.visits, []); assert.equal(page.error.textContent, 'Only 1 left.');
});
test('pressing checkout twice leaves once, and coming back unlocks it', async () => {
  for (const pending of [true, false]) {
    const page = await cartPage();
    if (pending) page.plus();
    page.checkout(); page.checkout(); await page.rest(80);
    assert.deepEqual(page.visits, ['/checkout'], String(pending));
    page.windowEvents.get('pageshow')({persisted: true}); await page.rest(20);
    page.checkout(); await page.rest(20);
    assert.equal(page.visits.length, 2);
  }
});
test('an add whose answer is lost says so beside the button pressed, and other forms stay quiet', async () => {
  const page = await cartPage({lose: (path) => path === 'cart/items'});
  await page.add();
  assert.equal(page.slot.textContent, 'Try again.'); assert.equal(page.slot.hidden, false);
  const other = await cartPage({lose: (path) => path.startsWith('cart/items/')});
  other.plus(); await other.rest();
  assert.equal(other.slot.textContent, ''); assert.equal(other.error.textContent, 'Try again.');
});

test('a failed cart reload after a lost add explains the error on the same form without repeating the add', async () => {
  let limited = false;
  const page = await cartPage({lose: (path) => path === 'cart/items', refuseRead: () => limited});
  await page.add();
  limited = true;
  await page.reload();
  assert.equal(page.slot.textContent, 'Try later.');
  assert.equal(page.slot.hidden, false);
  limited = false;
  await page.reload();
  assert.equal(page.slot.hidden, true);
  assert.equal(page.writes.length, 1);
  limited = true;
  await page.reload();
  assert.equal(page.slot.hidden, true, 'a later, unrelated read belongs to the cart');
});

test('a quantity refusal clears on edit and allows a smaller add without a sold-out signal', async () => {
  let sold = 0, fail = true;
  const page = await cartPage({refuse: () => fail, code: 'insufficient_stock'});
  page.product.addEventListener('merqa:sold-out', () => sold++);
  page.edit('6');
  await page.add();
  assert.equal(page.slot.hidden, false);
  page.edit('2');
  assert.equal(page.slot.hidden, true);
  await page.add();
  page.edit('2', 'change');
  assert.equal(page.slot.hidden, true);
  fail = false;
  await page.add();
  assert.equal(sold, 0);
  assert.equal(page.server().quantity, 2);
  assert.deepEqual(page.visits, ['/cart']);
});

test('only a sold-out add broadcasts the refused variant', async () => {
  const page = await cartPage({refuse: () => true});
  let id;
  page.product.addEventListener('merqa:sold-out', e => { id = e.detail.id; });
  await page.add();
  assert.equal(id, 7);
});

const buyer = (company_location_id = '') => ({company_location_id, company_locations: [
  {id: '9007199254740993', company: 'Acme', name: 'North', terms: 30, review: true, flexible: false, deposit_percent: 25},
  {id: '8', company: 'Acme', name: 'South', terms: 0, review: false, flexible: true},
]});
test('a company buyer chooses who the cart is for; the store prices it and personal shoppers see nothing', async () => {
  assert.equal((await cartPage()).part('[data-company-select]').children.length, 0);
  const page = await cartPage({buyer: buyer()}), select = page.part('[data-company-select]'), terms = page.part('[data-company-terms]');
  assert.equal(page.part('[data-cart-company]').hidden, false);
  assert.deepEqual(select.children.map((o) => [o.value, o.textContent]), [['', 'Personal order'], ['9007199254740993', 'Acme · North'], ['8', 'Acme · South']]);
  assert.equal(terms.hidden, true);
  page.choose('9007199254740993');
  assert.equal(select.disabled, true);
  await page.rest(40);
  assert.deepEqual(page.writes, [['PUT', 'checkout/customer', {company_location_id: '9007199254740993'}]]);
  assert.equal(select.disabled, false); assert.equal(select.value, '9007199254740993');
  assert.equal(terms.textContent, 'Net 30 days · Deposit (25%) · Needs approval');
  assert.match(page.part('[data-cart-subtotal]').textContent, /0\.60/);
  page.choose(''); await page.rest(40);
  assert.equal(terms.hidden, true); assert.match(page.part('[data-cart-subtotal]').textContent, /1\.00/);
});
test('a company choice waits for quantity edits, and Checkout for both', async () => {
  const page = await cartPage({buyer: buyer()});
  page.plus(); page.choose('8'); page.checkout(); await page.rest();
  assert.deepEqual(page.writes.map(([, path]) => path), ['cart/items/a', 'checkout/customer']);
  assert.deepEqual(page.visits, ['/checkout']);
});
test('a refused company choice goes back and is explained beside it; a lost one is read first', async () => {
  const page = await cartPage({buyer: buyer('8'), refuse: (path) => path === 'checkout/customer'});
  page.choose(''); page.checkout(); await page.rest();
  assert.equal(page.part('[data-company-select]').value, '8');
  assert.equal(page.part('[data-company-error]').textContent, 'Only 1 left.');
  assert.equal(page.error.hidden, true); assert.deepEqual(page.visits, []);
  const lost = await cartPage({buyer: buyer('8'), lose: () => true}), select = lost.part('[data-company-select]');
  lost.choose(''); await lost.rest(40);
  assert.equal(select.value, '8'); assert.equal(select.disabled, true); assert.equal(lost.error.textContent, 'Try again.');
  lost.reload(); await lost.rest(40);
  assert.equal(select.disabled, false); assert.equal(lost.writes.length, 1);
});
test('an empty cart offers the company choice, and Continue shopping leaves only once it is saved', async () => {
  for (const refused of [false, true]) {
    const page = await cartPage({quantity: 0, buyer: buyer(), refuse: () => refused}), on = Object.assign(page.part('[data-continue]'), {href: '/shop'});
    on.closest = () => on;
    const press = () => { const event = {target: on, button: 0, prevented: false}; page.root.fire('click', event); return event.prevented; };
    assert.equal(page.part('[data-cart-empty]').hidden, false); assert.equal(page.part('[data-cart-company]').hidden, false);
    assert.equal(press(), false);
    page.choose('8'); assert.equal(press(), true); press();
    assert.deepEqual(page.visits, []); await page.rest(40);
    assert.deepEqual(page.visits, refused ? [] : ['/shop']);
  }
  for (const section of ['cart-drawer', 'main-cart']) {
    const source = readFileSync(new URL(`./theme/sections/${section}.liquid`, import.meta.url), 'utf8');
    assert.match(source, /data-cart-empty[\s\S]*render 'cart-company', id: '\w+-empty', in_empty: true[\s\S]*cart\.continue[\s\S]*data-cart-content[\s\S]*render 'cart-company', id: '\w+' %}/);
  }
});
