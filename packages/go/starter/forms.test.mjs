import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';

// Exercise the shipped script at its browser boundary (storefront-forms.md).
const source = readFileSync(new URL('./theme/assets/forms.js', import.meta.url), 'utf8');
const settle = () => new Promise(setImmediate);
function browser({ kind = 'subscribe', preview = false, respond }) {
  const listeners = {}, calls = [], events = [];
  const status = { textContent: '', dataset: {} };
  const button = { disabled: false, setAttribute() {}, removeAttribute() {} };
  const fields = { email: { name: 'email', value: 'ann@example.test' }, subscribe_email: { name: 'subscribe_email', value: 'ann@example.test' }, consent: { name: 'consent', type: 'checkbox', checked: true, value: 'true' }, name: { name: 'name', value: 'Ann' }, text: { name: 'text', value: 'Hello' } };
  const extra = [{ dataset: { fieldLabel: 'Order' }, value: '42' }, { dataset: { fieldLabel: 'Empty' }, value: ' ' }];
  const form = {
    action: 'http://shop.localhost/api/storefront/v1/forms/' + kind, dataset: { nativeForm: kind, articleId: '41', labelSending: 'Sending', labelSuccess: 'Done', labelError: 'Error', labelUnknown: 'Unknown', labelPreview: 'Preview', labelRefresh: 'Reload form' },
    elements: { namedItem: (n) => fields[n] || null },
    querySelector: (s) => s === '[data-form-status]' ? status : s === '[type="submit"]' ? button : null,
    querySelectorAll: (s) => s === '[data-field-label]' ? extra : [],
    checkValidity: () => true, reportValidity() {}, reset() { fields.text.value = ''; },
    addEventListener: (name, fn) => { listeners[name] = fn; },
    dispatchEvent: (event) => { events.push(event.type); },
  };
  const document = { querySelectorAll: (s) => s === '[data-native-form]' ? [form] : [] };
  let n = 0;
  runInNewContext(source, { window: { __MERQA_PREVIEW__: preview }, document, CustomEvent: class { constructor(type) { this.type = type; } }, location: { origin: 'http://shop.localhost' }, URL, JSON, crypto: { randomUUID: () => `key-${++n}-aaaaaaaaaaaaaaaa` }, AbortSignal: { timeout: () => undefined },
    fetch: async (path, options) => {
      if (!options.body) return { ok: true, json: async () => ({ data: { id: 5, revision: 3, fields: [{ key: 'order', label: 'Order' }] } }) };
      calls.push({ path, body: JSON.parse(options.body), options }); return respond(calls.length); } });
  return { calls, events, status, button, fields, submit: async () => { listeners.submit({ preventDefault() {} }); await settle(); await settle(); } };
}
const reply = (status) => ({ ok: status >= 200 && status < 300, status, json: async () => ({}) });

test('native forms reuse the idempotency key only for an unchanged retry and never submit in preview', async () => {
  const preview = browser({ preview: true, respond: () => reply(200) });
  await preview.submit();
  assert.equal(preview.calls.length, 0);
  assert.equal(preview.status.textContent, 'Preview');

  const b = browser({ kind: 'contact', respond: (i) => i === 1 ? Promise.reject(new Error('connection lost')) : reply(200) });
  await b.submit();
  assert.equal(b.status.textContent, 'Unknown', 'a lost response is not reported as failure or success');
  assert.deepEqual(b.events, [], 'only a signup that went through tells the popup to stop asking');
  await b.submit();
  assert.equal(b.calls.length, 2);
  assert.equal(b.calls[1].body.idempotency_key, b.calls[0].body.idempotency_key, 'the retry repeats the same intent');
  assert.equal(b.calls[0].path, '/api/storefront/v1/forms/contact');
  assert.deepEqual(b.calls[0].body.fields, [{ key: 'order', value: '42' }]);
  assert.equal(b.calls[0].body.revision, 3);
  assert.equal(b.calls[0].body.form_id, 5);
  assert.equal(b.status.textContent, 'Done');
  assert.deepEqual(b.events, ['merqa:form-success']);
  b.fields.text.value = 'Another message';
  await b.submit();
  assert.notEqual(b.calls[2].body.idempotency_key, b.calls[0].body.idempotency_key, 'new content is a new intent');

  const s = browser({ respond: () => reply(200) });
  await s.submit();
  assert.deepEqual(Object.keys(s.calls[0].body).sort(), ['consent', 'email', 'idempotency_key']);
  assert.equal(s.calls[0].body.consent, true);
});

test('a stale contact form prompts a reload and preserves the message', async () => {
  const b = browser({ kind: 'contact', respond: () => reply(409) });
  await b.submit();
  assert.equal(b.status.textContent, 'Reload form');
  assert.equal(b.fields.text.value, 'Hello');
  assert.deepEqual(b.events, []);
});

test('a comment carries the article id as the integer the API requires', async () => {
  const b = browser({ kind: 'comment', respond: () => reply(200) });
  await b.submit();
  assert.equal(b.calls.length, 1);
  assert.strictEqual(b.calls[0].body.article_id, 41);
});

test('comments load when the section nears the viewport', async () => {
  const requests = [];
  let watcher = null;
  const observed = [];
  const element = () => ({ hidden: false, disabled: false, textContent: '', dataset: {}, append() {}, addEventListener() {} });
  const parts = { '[data-comments-list]': element(), '[data-comments-status]': element(), '[data-comments-more]': element(), '[data-comments-form]': null };
  const root = { dataset: { comments: '41' }, hidden: false, querySelector: (s) => parts[s] ?? null };
  runInNewContext(source, {
    window: {}, URL, JSON, AbortSignal: { timeout: () => undefined },
    document: { querySelectorAll: (s) => (s === '[data-comments]' ? [root] : []), documentElement: {} },
    location: { origin: 'http://shop.localhost' },
    IntersectionObserver: class { constructor (fn) { watcher = fn; } observe (el) { observed.push(el); } unobserve () {} },
    fetch: async (path, options) => { requests.push(JSON.parse(options.body)); return { ok: true, json: async () => ({ data: { items: [], page: 1, pages: 1, total: 0, comments_open: true } }) }; },
  });
  await settle();
  assert.equal(requests.length, 0, 'comments were requested before the section was near');
  assert.deepEqual(observed, [root]);
  watcher([{ isIntersecting: true, target: root }], { unobserve () {} });
  await settle();
  assert.deepEqual(requests, [{ article_id: 41, page: 1 }]);
});
