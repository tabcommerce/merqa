import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';

// Exercise the shipped script at its browser boundary, without locking down markup.
const source = readFileSync(new URL('./theme/assets/theme.js', import.meta.url), 'utf8');
const settle = () => new Promise(setImmediate);
function browser(respond, initial = [], guestPageIDs, preview = false, labels = {}) {
  const storage = new Map([['merqa:wishlist', JSON.stringify(initial)]]);
  const buttons = [1, 2].map(id => ({
    dataset: { productId: String(id), labelFull: 'Full', labelError: 'Try again', ...labels },
    hidden: true, disabled: false, pressed: false,
    setAttribute(k, v) { if (k === 'aria-pressed') this.pressed = v === 'true'; },
  }));
  const listeners = [];
  const status = { setAttribute() {}, textContent: '', dataset: {}, links: [], append(link) { this.links.push(link); } };
  const calls = [];
  const items = (guestPageIDs || []).map(id => ({ dataset: { wishlistItem: String(id) }, hidden: false }));
  const page = guestPageIDs && {
    querySelector: selector => selector === '[data-wishlist-guest]' ? {} : { hidden: false },
    querySelectorAll: selector => selector.includes(':not') ? items.filter(item => !item.hidden) : items,
  };
  const document = {
    querySelector: selector => selector === '[data-wishlist-page]' ? page : null,
    querySelectorAll: selector => selector === '[data-wishlist-toggle]' ? buttons : [],
    addEventListener: (name, fn) => { if (name === 'click') listeners.push(fn); },
    createElement: tag => tag === 'a' ? {} : status,
    body: { append() {} },
  };
  runInNewContext(source, { window: {__MERQA_PREVIEW__:preview}, document, location: { search: guestPageIDs ? '?products=' + initial.join(',') : '', pathname: '/', href: 'https://shop.example/' }, history: { replaceState() {} }, URL, URLSearchParams, setTimeout: () => 0, clearTimeout,
    localStorage: { getItem: k => storage.get(k), setItem: (k,v) => storage.set(k,v), removeItem: k => storage.delete(k) },
    fetch: async (path, options) => {
      calls.push({ path, ...options });
      const answer = await respond(path, options);
      return { ok: answer.status === 200, status: answer.status, json: async () => ({ data: answer.data }) };
    },
  });
  return { buttons, status, calls, storage, click(i) {
    const button = buttons[i];
    if (!button.hidden && !button.disabled) listeners.forEach(fn => fn({ target: { closest: s => s === '[data-wishlist-toggle]' ? button : null }, preventDefault() {} }));
  } };
}
const list = (ids, signed_in = true) => ({ status: 200, data: { signed_in, product_ids: ids, full: ids.length === 50 } });

test('wishlist read failure never enables guest writes or changes local items', async () => {
  const b = browser(() => ({ status: 503 }), [1]);
  await settle();
  assert.ok(b.buttons.every(x => x.hidden || x.disabled));
  b.click(1);
  assert.equal(b.storage.get('merqa:wishlist'), '[1]');
});

test('wishlist mutations serialize user actions and preserve state on failure', async () => {
  let finish;
  const b = browser((_, req) => req.method === 'GET' ? list([1]) : new Promise(resolve => { finish = resolve; }));
  await settle();
  b.click(0);
  b.click(1);
  assert.equal(b.calls.length, 2, 'second action must wait until first response');
  finish({ status: 503 });
  await settle();
  assert.equal(b.buttons[0].pressed, true);
  assert.equal(b.status.textContent, 'Try again');
  assert.ok(b.buttons.every(x => !x.disabled));
});

test('wishlist guest merge clears local items only after confirmed success', async () => {
  const b = browser((_, req) => req.method === 'GET' ? list([2]) : ({ status: 503 }), [1]);
  await settle();
  assert.equal(b.storage.get('merqa:wishlist'), '[1]');
  assert.equal(b.buttons[1].pressed, true);
  assert.equal(b.buttons[0].pressed, false);
});

test('wishlist guest additions and removals stay local', async () => {
  const b = browser(() => list([], false), [1]);
  await settle();
  b.click(1);
  assert.equal(b.storage.get('merqa:wishlist'), '[2,1]');
  b.click(0);
  assert.equal(b.storage.get('merqa:wishlist'), '[2]');
  assert.equal(b.calls.length, 1);
});

const saved = { labelSaved: 'Saved', labelView: 'View wishlist', wishlistUrl: '/account/wishlist' };
test('saving a product says so and links the list with its count, for guests and customers', async () => {
  const guest = browser(() => list([], false), [1], undefined, false, saved);
  await settle();
  guest.click(1);
  assert.equal(guest.status.textContent, 'Saved');
  assert.equal(guest.status.dataset.tone, undefined, 'a save is not an error');
  assert.deepEqual({ ...guest.status.links.at(-1) }, { href: '/account/wishlist?products=2,1', textContent: 'View wishlist (2)' });
  guest.click(0);
  assert.equal(guest.status.links.length, 1, 'taking a product off links nothing');
  assert.equal(guest.status.textContent, '');

  const customer = browser((_, req) => list(req.method === 'GET' ? [1] : [2, 1]), [], undefined, false, saved);
  await settle();
  customer.click(1);
  await settle();
  assert.deepEqual({ ...customer.status.links.at(-1) }, { href: '/account/wishlist', textContent: 'View wishlist (2)' });
});

test('a full list says so instead of linking it', async () => {
  const b = browser((_, req) => req.method === 'GET' ? list([1]) : ({ status: 200, data: { signed_in: true, product_ids: Array.from({ length: 50 }, (_, i) => i + 10), full: true } }), [], undefined, false, saved);
  await settle();
  b.click(1);
  await settle();
  assert.equal(b.status.textContent, 'Full');
  assert.equal(b.status.links.length, 0);
});

test('guest wishlist page removes unpublished IDs from local capacity', async () => {
  const b = browser(() => list([], false), [1, 2], [1]);
  await settle();
  assert.equal(b.storage.get('merqa:wishlist'), '[1]');
  assert.equal(b.buttons[0].pressed, true);
  assert.equal(b.buttons[1].pressed, false);
});

test('theme preview never reads customer wishlist or changes browser items',async()=>{
 const b=browser(()=>list([1],true),[2],undefined,true);
 await settle();b.click(0);await settle();
 assert.equal(b.calls.length,0);
 assert.equal(b.storage.get('merqa:wishlist'),'[2]');
 assert.ok(b.buttons.every(button=>button.hidden||button.disabled));
});

// A page view with its own document, sharing browser storage between views.
function view({ toggles = 0, session, mode, respond = () => list([1]) }) {
  const calls = [];
  const buttons = Array.from({ length: toggles }, (_, i) => ({ dataset: { productId: String(i + 1) }, hidden: true, disabled: false, setAttribute() {} }));
  const listeners = {};
  const document = {
    querySelector: () => null,
    querySelectorAll: selector => selector === '[data-wishlist-toggle]' ? buttons : [],
    addEventListener: (name, fn) => { (listeners[name] ||= []).push(fn); },
    createElement: () => ({ setAttribute() {}, textContent: '', dataset: {} }),
    body: { append() {} },
  };
  const memory = new Map();
  runInNewContext(source, {
    window: { MerqaConsent: mode ? {get:()=>({mode})} : undefined, sessionStorage: { getItem: k => session.get(k) ?? null, setItem: (k, v) => session.set(k, String(v)), removeItem: k => session.delete(k) } },
    document, location: { search: '', pathname: '/' }, history: { replaceState() {} }, URLSearchParams, setTimeout, clearTimeout,
    localStorage: { getItem: k => memory.get(k), setItem: (k, v) => memory.set(k, v), removeItem: k => memory.delete(k) },
    fetch: async (path, options) => {
      calls.push({ path, ...options });
      const answer = await respond(path, options);
      return { ok: answer.status === 200, status: answer.status, json: async () => ({ data: answer.data }) };
    },
  });
  return { calls, buttons, emit: name => (listeners[name] || []).forEach(fn => fn({})) };
}

test('pages without wishlist controls make no wishlist request', async () => {
  const page = view({ session: new Map() });
  await settle();
  assert.equal(page.calls.length, 0);
});

test('the wishlist answer is reused within the session', async () => {
  const session = new Map();
  const first = view({ toggles: 2, session });
  await settle();
  assert.equal(first.calls.length, 1);
  const second = view({ toggles: 2, session });
  await settle();
  assert.equal(second.calls.length, 0, 'the next page view read the list again');
  assert.equal(second.buttons[0].hidden, false);
});

test('required markets serve requested wishlists without populating the account cache', async () => {
  const session=new Map();
  const p=view({toggles:1,session,mode:'required'});
  await settle();assert.equal(p.buttons[0].hidden,false);
  assert.equal(session.has('merqa:wishlist:read'),false);
});
