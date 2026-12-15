import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { runInNewContext } from 'node:vm';

// product-reviews.md "Unsubscribe": opening the page (a person, or a link scanner that runs scripts)
// changes nothing; only the button unsubscribes.
test('unsubscribe waits for the button', async () => {
 const source = await readFile(new URL('./composer.js', import.meta.url), 'utf8');
 const elements = {};
 const element = name => elements[name] ??= { name, hidden: true, disabled: false, textContent: '', value: '', elements: {}, classList: { toggle() {} },
  querySelector: () => element(name + ' button'), querySelectorAll: () => [], replaceChildren() {}, reset() {} };
 const location = { search: '', hash: '#unsubscribe=tok_' + 'a'.repeat(40), pathname: '/reviews/' };
 const requests = [];
 runInNewContext(source, {
  location, URLSearchParams, crypto: { randomUUID: () => 'k' }, URL, console,
  history: { replaceState() { location.hash = ''; } },
  window: { addEventListener() {} },
  document: { documentElement: { lang: 'de-DE' }, querySelector: element, createElement: () => element('new') },
  fetch: async (url, init) => { requests.push({ url, body: JSON.parse(init.body) }); return { ok: true, json: async () => ({ data: { message: 'You will not receive review emails from this store again.' } }) }; },
 });
 await new Promise(resolve => setTimeout(resolve, 0));
 assert.equal(requests.length, 0, 'opening the page unsubscribed');
 assert.equal(location.hash, '', 'the token stayed in the address bar');
 assert.equal(elements['#unsubscribe'].hidden, false);
 assert.equal(elements['#notice'].textContent, 'Stop review emails from this store?');
 const button = elements['#unsubscribe button'];
 await button.onclick();
 assert.deepEqual(requests, [{ url: '/api/storefront/v1/reviews/unsubscribe?locale=de-DE', body: { token: 'tok_' + 'a'.repeat(40) } }]);
 assert.equal(elements['#unsubscribe'].hidden, true);
 assert.equal(elements['#notice'].textContent, 'You will not receive review emails from this store again.');
});

// storefront-password.md: on a protected store a review link's calls answer 401 password_required; the page sends
// the visitor to the password page, returning to the review page without the token (never in a query string).
test('a protected store sends the visitor to its password page', async () => {
 const source = await readFile(new URL('./composer.js', import.meta.url), 'utf8');
 const elements = {};
 const element = name => elements[name] ??= { name, hidden: true, disabled: false, textContent: '', value: '', elements: {}, classList: { toggle() {} },
  querySelector: () => element(name + ' button'), querySelectorAll: () => [], replaceChildren() {}, reset() {} };
 const token = 'tok_' + 'b'.repeat(40);
 const assigned = [];
 const location = { search: '', hash: '#token=' + token, pathname: '/reviews/', assign: url => assigned.push(url) };
 runInNewContext(source, {
  location, URLSearchParams, crypto: { randomUUID: () => 'k' }, URL, console, encodeURIComponent,
  history: { replaceState() {} }, window: { addEventListener() {} },
  document: { documentElement: { lang: 'de-DE' }, querySelector: element, createElement: () => element('new') },
  fetch: async () => ({ ok: false, status: 401, json: async () => ({ error: 'password_required', message: 'Enter the store password to continue.' }) }),
 });
 await new Promise(resolve => setTimeout(resolve, 0));
 assert.deepEqual(assigned, ['/password?return_to=%2Freviews%2F']);
 assert.ok(!assigned[0].includes(token), 'the token went into a query string');
 assert.notEqual(elements['#notice'].textContent, 'Your review link has expired or is invalid. Request a new link below.');
});
