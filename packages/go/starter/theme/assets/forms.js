// Native storefront forms (packages/contracts/storefront-forms.md): contact,
// newsletter consent and article comments post same-origin JSON. A retry of
// unchanged content repeats its idempotency key; a lost response is shown as
// unknown, never as success or failure. The theme preview never submits.
(() => {
  const intents = new WeakMap();
  const value = (form, name) => {
    const field = form.elements.namedItem(name);
    return field ? String(field.value || '').trim() : '';
  };
  const payloads = {
    subscribe: (form) => ({ email: value(form, 'subscribe_email'), consent: Boolean(form.elements.namedItem('consent')?.checked) }),
    contact: (form) => ({
      name: value(form, 'name'), email: value(form, 'email'), text: value(form, 'text'),
      fields: Array.from(form.querySelectorAll('[data-field-label]'))
        .map((field) => ({ label: field.dataset.fieldLabel, value: String(field.value || '').trim() }))
        .filter((field) => field.value),
    }),
    comment: (form) => ({ article_id: Number(form.dataset.articleId), name: value(form, 'name'), email: value(form, 'email'), text: value(form, 'text') }),
  };

  // Approved article comments, 20 per page; the form shows while comments are open.
  document.querySelectorAll('[data-comments]').forEach((root) => {
    const labels = root.dataset;
    const list = root.querySelector('[data-comments-list]');
    const status = root.querySelector('[data-comments-status]');
    const more = root.querySelector('[data-comments-more]');
    const form = root.querySelector('[data-comments-form]');
    let page = 0;
    const date = (value) => { try { return new Intl.DateTimeFormat(document.documentElement.lang || 'en', { dateStyle: 'medium' }).format(new Date(value)); } catch { return ''; } };
    const load = async () => {
      if (more) more.disabled = true;
      try {
        const response = await fetch('/api/storefront/v1/forms/comments', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ article_id: Number(labels.comments), page: page + 1 }), signal: window.MerqaShopping?.timeoutSignal(15000) || AbortSignal.timeout(15000) });
        const result = await response.json().catch(() => ({}));
        if (!response.ok || !Array.isArray(result.data?.items)) throw new Error('unavailable');
        const data = result.data;
        page = data.page;
        for (const item of data.items) {
          const entry = document.createElement('li'); entry.className = 'review';
          const head = document.createElement('p'); head.className = 'cluster';
          const author = document.createElement('strong'); author.className = 'font-medium'; author.textContent = String(item.author || '');
          const when = document.createElement('time'); when.className = 't-small t-muted'; when.dateTime = String(item.created_at || ''); when.textContent = date(item.created_at);
          const text = document.createElement('p'); text.textContent = String(item.text || '');
          head.append(author, when); entry.append(head, text); list.append(entry);
        }
        status.textContent = data.total ? (labels.labelCount || '%n').replace('%n', String(data.total)) : labels.labelEmpty;
        if (more) { more.hidden = data.page >= data.pages; more.disabled = false; }
        if (form) form.hidden = !data.comments_open;
      } catch {
        // Comments that never loaded leave no empty block behind; a failed "more" says so.
        if (page === 0) { root.hidden = true; return; }
        status.textContent = labels.labelError;
        if (more) more.disabled = false;
      }
    };
    more?.addEventListener('click', load);
    // The first page loads when the comments come near the screen.
    if (typeof IntersectionObserver !== 'function') { load(); return; }
    const watcher = new IntersectionObserver((entries, observer) => {
      if (!entries.some((entry) => entry.isIntersecting)) return;
      observer.unobserve(root);
      load();
    }, { rootMargin: '400px 0px' });
    watcher.observe(root);
  });

  document.querySelectorAll('[data-native-form]').forEach((form) => {
    const build = payloads[form.dataset.nativeForm];
    if (!build) return;
    const status = form.querySelector('[data-form-status]');
    const button = form.querySelector('[type="submit"]');
    const labels = form.dataset;
    const show = (state, text) => { if (status) { status.dataset.state = state; status.textContent = text || ''; } };
    const contact = form.dataset.nativeForm === 'contact' && !window.__MERQA_PREVIEW__
      ? fetch('/api/storefront/v1/forms/contact', { cache: 'no-store', credentials: 'same-origin', signal: window.MerqaShopping?.timeoutSignal(15000) || AbortSignal.timeout(15000) })
        .then((response) => response.ok ? response.json() : null).then((json) => json?.data).catch(() => null)
      : null;
    let busy = false;
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      if (busy) return;
      if (window.__MERQA_PREVIEW__) { show('info', labels.labelPreview); return; }
      if (!form.checkValidity()) { form.reportValidity(); return; }
      const body = build(form);
      if (contact) {
        busy = true;
        const definition = await contact;
        busy = false;
        if (!definition) { show('error', labels.labelRefresh); return; }
        body.form_id = definition.id;
        body.revision = definition.revision;
        for (const item of body.fields) {
          const matches = definition.fields.filter((field) => field.label === item.label);
          if (matches.length !== 1) { show('error', labels.labelError); return; }
          item.key = matches[0].key;
          delete item.label;
        }
      }
      const content = JSON.stringify(body);
      let intent = intents.get(form);
      if (!intent || intent.content !== content) {
        intent = { content, key: crypto.randomUUID() };
        intents.set(form, intent);
      }
      busy = true;
      if (button) { button.disabled = true; button.setAttribute('aria-busy', 'true'); }
      show('pending', labels.labelSending);
      try {
        const path = new URL(form.action, location.origin).pathname;
        const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
        if (window.MerqaChallenge) headers['X-Merqa-PoW-Proof'] = await window.MerqaChallenge.take('form');
        const response = await fetch(path, {
          method: 'POST', credentials: 'same-origin', headers,
          body: JSON.stringify({ ...body, idempotency_key: intent.key }), signal: window.MerqaShopping?.timeoutSignal(20000) || AbortSignal.timeout(20000),
        });
        if (response.ok) {
          intents.delete(form);
          form.reset();
          show('success', labels.labelSuccess);
          // The newsletter popup stops asking only once a signup went through.
          form.dispatchEvent(new CustomEvent('merqa:form-success', { bubbles: true }));
        } else if (contact && response.status === 409) {
          show('error', labels.labelRefresh);
        } else if (response.status >= 500) {
          // The server may or may not have acted: keep the key so a retry is the same intent.
          show(response.status === 503 ? 'error' : 'unknown', response.status === 503 ? labels.labelError : labels.labelUnknown);
        } else {
          intents.delete(form);
          show('error', labels.labelError);
        }
      } catch {
        show('unknown', labels.labelUnknown);
      } finally {
        busy = false;
        if (button) { button.disabled = false; button.removeAttribute('aria-busy'); }
      }
    });
  });
})();
