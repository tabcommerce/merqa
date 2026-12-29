// Shared cart page / drawer client. Prices, discounts and stock come from the store.
(() => {
  // Sample previews show the filled scenario, except the CLI's own sample cart (meta merqa-cart).
  const sampleData = window.__MERQA_PREVIEW__ && (window.__MERQA_PREVIEW__.data === 'sample' || document.querySelector('meta[name="merqa-data"]')?.content === 'sample');
  const localCart = document.querySelector('meta[name="merqa-cart"]')?.content === 'sample';
  const scenario = window.__MERQA_PREVIEW__ ? (new URLSearchParams(location.search || '').get('__merqa_scenario') || (sampleData && !localCart ? 'filled' : null)) : null;
  const preview = Boolean(scenario);
  let root = document.querySelector('[data-cart]');
  let drawer = document.querySelector('[data-cart-drawer]');
  const query = new URLSearchParams();
  if (document.body.dataset.market) query.set('market', document.body.dataset.market);
  if (document.body.dataset.locale) query.set('locale', document.body.dataset.locale);
  const suffix = query.size ? `?${query}` : '';
  const labels = document.querySelector('[data-shopping-labels]')?.dataset || {};
  const element = (tag, text, cls) => {
    const el = document.createElement(tag);
    if (text !== undefined) el.textContent = text;
    if (cls) el.className = cls;
    return el;
  };
  const request = async (path, method, body) => {
    const response = await fetch(`/api/storefront/v1/${path}${suffix}`, {
      method, credentials: 'same-origin', signal: window.MerqaShopping.timeoutSignal(15000),
      headers: {'Content-Type': 'application/json'}, body: body === undefined ? undefined : JSON.stringify(body),
    });
    const result = await response.json().catch(() => ({}));
    if (!response.ok) {
      // A server failure is worded by the theme; a refusal (4xx) keeps Woo's reason, in the shopper's language.
      const error = new Error(response.status >= 500 ? labels.error : result.error?.message || result.error?.detail || labels.error);
      error.rejected = response.status >= 400 && response.status < 500;
      error.code = result.error?.code || '';
      error.path = path;
      throw error;
    }
    if (path === 'checkout/customer') result.data = result.data?.cart;
    if (!Array.isArray(result.data?.items) || !Array.isArray(result.data?.discounts) || !Number.isFinite(result.data?.total)) throw new Error(labels.error);
    return result.data;
  };
  // Discount code and order note: a disclosure row each, its panel right under it.
  const extraToggle = (box, name) => box?.querySelector(`[data-extra-toggle="${name}"]`);
  function extra(toggle, on, focus) {
    const panel = toggle && document.getElementById(toggle.getAttribute('aria-controls'));
    if (!panel) return;
    toggle.setAttribute('aria-expanded', String(on));
    panel.toggleAttribute('data-open', on);
    if (on && focus) {
      panel.querySelector('input, textarea')?.focus({preventScroll: true});
      // Once unfolded, the whole field clears the drawer's foot.
      panel.addEventListener('transitionend', () => panel.scrollIntoView?.({block: 'nearest'}), {once: true});
    }
  }
  // What is set (the applied codes, the saved note) shows in its row, so the panel can stay folded.
  function extraValue(box, name, value) {
    const toggle = extraToggle(box, name), el = toggle?.querySelector('[data-extra-value]');
    if (!el) return;
    el.textContent = value;
    toggle.toggleAttribute('data-filled', Boolean(value));
  }
  let drawn, pendingFocus, focusBefore, locked = [], addedFrom = null, typedCode = '', heir = '';
  // Every failed request counts, so a checkout waiting for edits stops even when a later request succeeds. A refused
  // line stays on show until the shopper's next cart action.
  let failures = 0, lastError = null, refusedLine = null;
  // Only the rejected selection's message is stale. A lost response still needs a cart read.
  const clearStockError = event => {
    if (!event.target.matches?.('[data-quantity], [data-option-position]')) return;
    const slot = event.target.closest('[data-product]')?.querySelector('[data-cart-error]');
    if (!slot?.dataset.stockError) return;
    slot.textContent = '';
    slot.hidden = true;
    delete slot.dataset.stockError;
  };
  document.addEventListener('input', clearStockError);
  document.addEventListener('change', clearStockError);
  function renderState(state) {
    if (state.busy) {
      pendingFocus = document.activeElement?.dataset.cartKey ? {...document.activeElement.dataset} : null;
      // Any other control is disabled while the cart updates, which drops focus: remember it and give it back (a refused coupon keeps the code field focused).
      focusBefore = pendingFocus || document.activeElement === document.body ? null : document.activeElement;
      locked = [...document.querySelectorAll('[data-add-to-cart], [data-quantity], [data-product] input, [data-cart] input:not([data-cart-key]), [data-cart] button:not([data-dialog-close], [data-extra-toggle], [data-cart-key])')].map(el => [el, el.disabled]);
      locked.forEach(([el]) => {el.disabled = true;});
    } else {
      locked.forEach(([el, was]) => {if (el.isConnected) el.disabled = was;}); locked = [];
      // Lines redraw only once quantity edits settle.
      if (state.data && drawn !== state.data && !lines.settling) { draw(state.data); drawn = state.data; }
      Promise.resolve().then(() => lines.flush());
      const lost = !document.activeElement || document.activeElement === document.body || document.activeElement.matches?.('dialog');
      if (focusBefore?.isConnected && !focusBefore.disabled && lost) focusBefore.focus({preventScroll: true});
      focusBefore = null;
    }
    if (!state.busy && state.error && state.error !== lastError) {
      lastError = state.error; failures++;
      if (state.error.rejected && String(state.error.path || '').startsWith('cart/items/')) refusedLine = state.error;
    }
    // A refused coupon is answered next to the coupon field only; the cart itself is fine.
    const couponRefused = state.error?.rejected && String(state.error.path || '').startsWith('cart/coupons') ? state.error.message : '';
    const companyRefused = state.error?.rejected && state.error.path === 'checkout/customer';
    const failure = (couponRefused || companyRefused ? null : state.error) || refusedLine;
    const problem = failure ? (failure.name === 'TypeError' || failure.name === 'TimeoutError' || failure instanceof SyntaxError ? labels.error : failure.message) : window.MerqaShopping.problemText(state.data?.problems, labels, document.documentElement.lang);
    // Woo's own cart notices (an item removed because it sold out, a price change) are warnings, not failures.
    // A sample scenario never changes a cart: say so where the buttons are, instead of leaving them silently disabled.
    const note = problem || (preview ? labels.preview || '' : '');
    // A lost response has no path. Keep the form until a read resolves the outcome.
    const own = failure && failure === state.error ? addedFrom : null;
    if (!state.busy && !state.needsRead) addedFrom = null;
    document.querySelectorAll('[data-cart-error]').forEach(el => {
      // A product form's slot answers only its own add; cart-wide notices stay in the cart.
      const product = el.closest?.('[data-product]');
      const text = product ? (preview ? labels.preview || '' : own === product ? problem : '') : note;
      if (product && text && (failure?.code === 'insufficient_stock' || failure?.code === 'out_of_stock')) el.dataset.stockError = 'true';
      else delete el.dataset.stockError;
      el.textContent = text; el.hidden = !text; el.dataset.tone = failure ? 'error' : problem ? 'warning' : 'info'; el.setAttribute('role', problem ? 'alert' : 'status');
    });
    document.querySelectorAll('[data-coupon-error]').forEach(el => {
      // Our sentence with the code as typed; Woo's reason (expired, minimum spend…) as a second line.
      el.replaceChildren();
      if (couponRefused) {
        const title = labels.couponRefused && typedCode ? labels.couponRefused.replace('{code}', typedCode) : '';
        if (title) { el.append(title, element('br'), element('span', couponRefused, 't-muted')); } else el.textContent = couponRefused;
      }
      el.hidden = !couponRefused; if (couponRefused) { extra(extraToggle(el.closest('[data-cart-extras]'), 'code'), true); el.scrollIntoView?.({block: 'nearest'}); }
    });
    document.querySelectorAll('[data-coupon-error]').forEach(el => el.closest('form')?.querySelector('input[name="code"]')?.setAttribute('aria-invalid', String(Boolean(couponRefused))));
    document.querySelectorAll('[data-cart-reload]').forEach(el => {el.hidden = !(failure && (!failure.rejected || !state.data)) && !state.needsRead; el.disabled = state.busy;});
    document.querySelectorAll('[data-add-to-cart]').forEach(el => {el.disabled = state.busy || state.needsRead || preview || el.dataset.available === 'false' || !el.dataset.variantId;});
    root?.querySelectorAll('[data-cart-coupon] input, [data-cart-coupon] button').forEach(el => {el.disabled = preview || state.busy || state.needsRead;});
    if (preview || state.needsRead) root?.querySelectorAll('[data-cart-key]').forEach(el => {el.disabled = true;});
    drawCompany(state);
    root?.setAttribute('aria-busy', String(state.busy));
    const status = root?.querySelector('[data-cart-loading]');
    // Never hidden (that shook the cart): only its words change.
    if (status) status.textContent = state.busy ? (state.data ? labels.updating : labels.loading) : '';
    root?.querySelectorAll('[data-cart-checkout]').forEach(link => {
      // Not disabled while busy (it would flash): a click waits instead.
      const disabled = preview || state.needsRead || Boolean(state.error && !state.error.rejected) || !state.data?.items.length || Boolean(state.data?.problems?.some(p => p.code !== 'gift_shortfall'));
      link.setAttribute('aria-disabled', String(disabled)); link.tabIndex = disabled ? -1 : 0;
    });
    if (!state.busy) {
      if (pendingFocus && state.error && (!drawer || drawer.open) && (!document.activeElement || document.activeElement === document.body)) root?.querySelector('[data-cart-reload]')?.focus();
      pendingFocus = null;
    }
  }
  const cart = window.MerqaShopping.cart({request, preview, scenario: scenario || undefined, change: renderState});
  const lines = window.MerqaShopping.quantities({cart,
    write: (key, quantity) => cart.write(`cart/items/${encodeURIComponent(key)}`, quantity ? 'PUT' : 'DELETE', quantity ? {quantity} : undefined),
    settled() {
      root?.removeAttribute('data-settling');
      // Drawn even if unchanged: a refused edit restores the server's numbers.
      if (!cart.state.busy && cart.state.data) { draw(cart.state.data); drawn = cart.state.data; }
    }});
  const idle = () => new Promise(done => { const check = () => (lines.settling || cart.state.busy ? setTimeout(check, 50) : done()); check(); });
  // Remove collapses the line at once; a refused removal redraws it.
  const collapse = row => {
    row.dataset.removing = '';
    if (!row.animate || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return;
    row.animate([{height: `${row.getBoundingClientRect().height}px`}, {height: '0px', paddingBlock: '0px', borderBlockStartWidth: '0px'}], {duration: 260, delay: 120, easing: 'cubic-bezier(.2,0,0,1)', fill: 'forwards'});
  };
  const glyphs = document.querySelector?.('[data-cart-icons]')?.content;
  const icon = name => glyphs?.querySelector(`[data-icon="${name}"] svg`)?.cloneNode(true) || '';
  let confirmation;
  function clearConfirmation() {
    if (!confirmation) return;
    const {note, row, dialog} = confirmation;
    note.hidden = true;
    note.querySelector('[data-cart-added-text]').textContent = '';
    row?.removeAttribute('data-added');
    dialog.removeEventListener('close', clearConfirmation);
    confirmation = null;
  }
  const draw = data => {
    if (confirmation && !data.items.some(item => item.key === confirmation.key)) clearConfirmation();
    document.querySelectorAll('[data-cart-count]').forEach(el => {el.textContent = String(data.items.reduce((n,item) => n + item.quantity, 0)); el.hidden = !data.items.length;});
    if (!root) return;
    const focus = document.activeElement?.dataset.cartKey ? document.activeElement.dataset : ((!drawer || drawer.open) && (!document.activeElement || document.activeElement === document.body) ? pendingFocus : null);
    const money = amount => window.MerqaShopping.money(amount, data.currency, data.currency_decimals, document.documentElement.lang);
    const off = amount => '\u2212' + money(amount); // a minus before the symbol, never "$-5"
    // Prices › Currency code.
    const currencyCodes = (document.body?.dataset?.currencyCode ?? ' total').split(' ');
    const coded = (text, where) => currencyCodes.includes(where) ? `${text} ${data.currency}` : text;
    root.querySelector('[data-cart-empty]').hidden = data.items.length !== 0;
    root.querySelector('[data-cart-content]').hidden = data.items.length === 0;
    const display = data.discount_display;
    const summaryDiscounts = display?.discounts ?? data.discounts;
    const summarySaving = summaryDiscounts.reduce((sum, d) => sum + d.amount, 0);
    const grand = Math.max(0, data.subtotal - data.discount_total);
    for (const [key,value] of Object.entries({subtotal:display?.subtotal ?? data.subtotal,discount:-summarySaving,shipping:data.shipping_total,tax:data.tax_total,total:data.total})) {
      const el=root.querySelector(`[data-cart-${key}]`); if (el) el.textContent=money(value);
    }
    root.querySelectorAll('[data-cart-grand]').forEach(el => {el.textContent = coded(money(grand), 'total');});
    // Tax-inclusive prices (cart tax_included): the total already holds the tax, so it is named, never added.
    const taxIncluded = data.tax_included === true && data.tax_total > 0;
    root.querySelectorAll('[data-cart-tax-included]').forEach(el => {el.textContent = taxIncluded ? (el.dataset.label || '').replace('%amount%', money(data.tax_total)) : ''; el.hidden = !taxIncluded;});
    root.querySelectorAll('[data-cart-shipping-note]').forEach(el => {el.hidden = taxIncluded || data.needs_shipping === false;});
    root.querySelectorAll('[data-cart-discount-row]').forEach(row => {row.hidden = !summarySaving;});
    const tag = () => { const icon = document.createElementNS('http://www.w3.org/2000/svg','svg'); icon.setAttribute('viewBox','0 0 24 24'); icon.setAttribute('aria-hidden','true'); icon.classList.add('icon-tag'); icon.innerHTML='<path d="M20.6 13.4 13.4 20.6a2 2 0 0 1-2.8 0L3 13V3h10l7.6 7.6a2 2 0 0 1 0 2.8Z" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/><circle cx="7.5" cy="7.5" r="1.5" fill="currentColor"/>'; return icon; };
    // An automatic discount is named by its title, never by an internal code; only typed codes can be removed.
    const automatic = d => d.method === 'automatic' || /^merqa-auto-/i.test(d.code || '');
    const discountName = d => d.title || (automatic(d) ? root.dataset.labelAutomatic : d.code?.toUpperCase()) || root.dataset.labelDiscount;
    const removeCode = discount => {
      const button=element('button',root.dataset.labelRemove,'link-button');
      button.type='button'; button.setAttribute('aria-label',root.dataset.labelRemove+' — '+discount.code);
      button.addEventListener('click',()=>cart.write(`cart/coupons/${encodeURIComponent(discount.code)}`,'DELETE'));
      return button;
    };
    const items=root.querySelector('[data-cart-items]');
    // Keep image elements across redraws: nothing blinks.
    const images=new Map();items.querySelectorAll?.('img').forEach(img=>images.set(img.src,img));
    items.replaceChildren();
    data.items.forEach(item => {
      const row=element('li',undefined,'line');row.dataset.key=item.key;
      // The product page, when the store gives one (a same-origin path), links the image and the title.
      let href='';try{const u=new URL(item.url||'',location.href);if(item.url&&u.origin===location.origin)href=u.pathname+u.search;}catch{/* no link */}
      const media=element(href?'a':'div',undefined,'media line-media');media.dataset.initial=[...String(item.title||'').trim()][0]||'';if(href){media.href=href;media.tabIndex=-1;media.setAttribute('aria-hidden','true');}
      try {
        const url=new URL(item.image,location.href);
        if (item.image && ['http:','https:'].includes(url.protocol)) {let img=images.get(url.href);images.delete(url.href);if(!img){img=element('img');img.addEventListener('error',()=>img.remove());img.src=url.href;img.alt='';img.width=96;img.height=96;img.loading='lazy';}media.append(img);}
      } catch { /* No valid product image. */ }
      const info=element('div',undefined,'line-info');
      const title=element('p',undefined,'line-title');
      if(href){const link=element('a',item.title);link.href=href;title.append(link);}else title.textContent=item.title;
      info.append(title);
      // A free gift is tagged right under its title with the offer that gave it; the title keeps the first row, level
      // with the price, as on every line. Declining the offer is a text Remove at the end of that line (below).
      // The offer's name and Remove wrap as one group, so a narrow line breaks after the tag, never before Remove.
      const giftOffer=item.is_gift?element('span',undefined,'line-gift__offer'):null;
      if (giftOffer) {
        const giftLine=element('p',undefined,'line-gift');const tagged=element('span',undefined,'line-gift__tag');tagged.append(icon('gift'),root.dataset.labelGift);
        if(item.gift_title)giftOffer.append(element('span',item.gift_title,'line-gift__name'));
        giftLine.append(tagged,giftOffer);info.append(giftLine);
      }
      // The variant, unless the line title already names those values (Woo often names variations by their attributes).
      const variant=window.MerqaShopping.variantText(item.title,item.options);
      if(variant)info.append(element('p',variant,'line-meta'));
      // Then the price lines in the order of the price block (snippets/price.liquid).
      const meta=(fill)=>{const p=element('p',undefined,'line-meta');fill(p);info.append(p);};
      if (item.unit_price) meta(p=>{p.textContent=money(item.unit_price.amount)+' / '+item.unit_price.reference;});
      if (Number.isInteger(item.lowest_prior_price)) meta(p=>{p.textContent=labels.priorPrice+' '+money(item.lowest_prior_price);});
      if (item.tax_shipping_notice) meta(p=>window.MerqaPriceNotice(p,item.tax_shipping_notice));
      if (item.delivery_time) meta(p=>window.MerqaDeliveryTime(p,item.delivery_time));
      // The original is struck when on sale (compare_at_subtotal) or discounted.
      const allocations = display?.lines[item.key] || [];
      const lineDiscount = allocations.reduce((sum,d)=>sum+d.amount,0);
      const priceAfterProductDiscounts = (item.subtotal ?? item.total) - lineDiscount;
      // A gift is priced like any sale line: 0, under its value at today's price (gift_value) when the cart has it.
      const original = item.is_gift ? (item.gift_value || 0) : item.prior_required ? (item.compare_at_subtotal ?? priceAfterProductDiscounts) : Math.max(item.subtotal ?? item.total, item.compare_at_subtotal ?? 0);
      const reduced = original > priceAfterProductDiscounts;
      for (const d of allocations) {
        const note=element('p',undefined,'line-discount');
        note.append(tag(),discountName(d)+' ('+off(d.amount)+')');
        if(d.method==='code'&&!automatic(d)) note.append(removeCode(d));
        info.append(note);
      }
      for (const field of item.customization || []) info.append(element('p',`${field.label}: ${field.value}`,'line-meta'));
      for (const property of item.properties || []) info.append(element('p',`${property.name}: ${property.value}`,'line-meta'));
      // A step repaints the line total at once; cart totals follow once settled.
      const total=element('p',undefined,'line-total tabular-nums');
      // Total column: original (struck), total, and from 2 up the unit price; it spans the row, so nothing moves.
      const unitPrice=Math.round(priceAfterProductDiscounts/item.quantity);
      const paintTotal=quantity=>{const scale=quantity/item.quantity;total.replaceChildren();if(reduced)total.append(element('s',money(Math.round(original*scale)),'line-compare'));total.append(element('span',coded(money(Math.round(priceAfterProductDiscounts*scale)),'items')));if(quantity>1&&!item.is_gift&&Number.isFinite(unitPrice))total.append(element('span',`${money(unitPrice)} ${labels.each||''}`.trim(),'line-unit'));};
      paintTotal(item.quantity);
      const want=quantity=>{refusedLine=null;paintTotal(quantity);row.dataset.pending='';root.setAttribute('data-settling','');};
      // Woo's limit for the line (stock, sold individually), else 999.
      const limit=Math.min(999,item.max_quantity>0?item.max_quantity:999);
      let controls;
      // Remove: the trash button on a line the shopper chose; a gift's is a text link on its offer line (see below).
      const removeButton=(gift)=>{const remove=element('button',gift?root.dataset.labelRemove:undefined,gift?'link-button':'line-remove');if(!gift)remove.append(icon('trash'));remove.type='button';remove.setAttribute('aria-label',`${root.dataset.labelRemove} — ${item.title}`);remove.dataset.cartKey=item.key;remove.dataset.cartAction='remove';
        remove.addEventListener('click',()=>{if('removing' in row.dataset)return;refusedLine=null;heir=(row.nextElementSibling||row.previousElementSibling)?.dataset.key;collapse(row);root.setAttribute('data-settling','');lines.set(item.key,0,0);});return remove;};
      if (item.is_gift) {
        // The gift's quantity is the offer's, so it has no stepper and no controls row. Removing it declines the offer
        // (the Bridge then leaves it out), so it is not a trash button but a text Remove on the offer line, like a
        // discount code's.
        if(item.gift_title){const dot=element('span','·');dot.setAttribute('aria-hidden','true');giftOffer.append(dot);}
        giftOffer.append(removeButton(true));
        if(item.quantity>1)info.append(element('p',`${root.dataset.labelQuantity}: ${item.quantity}`,'line-meta'));
        row.classList.add('line--gift');
      } else {
        controls=element('div',undefined,'line-actions');
        const quantity=element('input');quantity.type='number';quantity.min='1';quantity.max=String(limit);quantity.step='1';quantity.value=item.quantity;
        quantity.setAttribute('aria-label',`${root.dataset.labelQuantity} — ${item.title}`);quantity.dataset.cartKey=item.key;quantity.dataset.cartAction='quantity';
        // The last valid quantity asked for. An emptied or impossible value goes back to it: only Remove removes a line.
        const asked=()=>lines.wanted(item.key)??item.quantity;
        const step=(next,wait)=>{
          const held=document.activeElement;
          quantity.value=next;less.disabled=next<=1;more.disabled=next>=limit;
          if(held===more&&more.disabled)less.focus({preventScroll:true});else if(held===less&&less.disabled)more.focus({preventScroll:true});
          if(next!==asked()){want(next);lines.set(item.key,next,wait);}
        };
        quantity.addEventListener('change',()=>{const typed=Number(quantity.value);step(Number.isInteger(typed)&&typed>0?Math.min(limit,typed):asked(),0);});
        const adjust=(glyph,delta,label)=>{const button=element('button');button.append(icon(glyph));button.type='button';button.setAttribute('aria-label',`${label} — ${item.title}`);button.dataset.cartKey=item.key;button.dataset.cartAction=delta<0?'decrease':'increase';button.disabled=delta<0?item.quantity<=1:item.quantity>=limit;button.addEventListener('click',()=>step(Math.min(limit,Math.max(1,(Number(quantity.value)||asked())+delta))));return button;};
        const less=adjust('minus',-1,labels.decrease),more=adjust('plus',1,labels.increase);
        const stepper=element('div',undefined,'qty qty-sm');stepper.append(less,quantity,more);
        controls.append(stepper,removeButton());
      }
      // Quantity controls are their own cell: a column on the cart page, under the title in the drawer.
      row.append(media,info,...(controls?[controls]:[]),total);items.append(row);
    });
    document.querySelectorAll('[data-free-shipping]').forEach(bar=>{
      const threshold=Number(bar.dataset.threshold);
      if(data.needs_shipping === false || !(threshold>0) || bar.dataset.currency!==data.currency || !data.items.length){bar.hidden=true;return;}
      const spent=Math.max(0,data.subtotal-data.discount_total), remaining=threshold-spent, text=bar.querySelector('[data-free-shipping-text]');
      text.replaceChildren();
      if(remaining>0){const [before,after='']=(bar.dataset.labelRemaining||'').split('%amount%');text.append(before,element('strong',money(remaining)),after);}
      else text.textContent=bar.dataset.labelReached||'';
      bar.querySelector('[data-free-shipping-bar]').style.width=`${Math.min(100,spent/threshold*100)}%`;
      bar.hidden=false;
    });
    const discounts=root.querySelector('[data-cart-discounts]');discounts.replaceChildren();
    summaryDiscounts.forEach(discount=>{
      const row=element('li',undefined,'cart-summary__discount');
      const name=element('span',undefined,'cart-summary__discount-name');name.append(tag(),discountName(discount));
      if(discount.method==='code'&&!automatic(discount)) name.append(removeCode(discount));
      // A gift offer takes nothing off the total (the gift line is 0 and carries the price), so its amount is blank.
      row.append(name,element('span',discount.amount?off(discount.amount):'','tabular-nums'));
      discounts.append(row);
    });
    // The order note: shown as the store keeps it, never overwriting what the shopper is typing.
    root.querySelectorAll('[data-cart-note]').forEach(field=>{
      if(document.activeElement===field || field.dataset.dirty==='true')return;
      field.value=data.note||'';
    });
    const codes=data.discounts.filter(d=>d.method==='code'&&d.code&&!automatic(d)).map(d=>d.code.toUpperCase()).join(', ');
    root.querySelectorAll('[data-cart-extras]').forEach(box=>{extraValue(box,'note',data.note||'');extraValue(box,'code',codes);});
    // "Complete with": leave out products already in the cart; hide the block when nothing is left.
    root.querySelectorAll('[data-cart-upsell]').forEach(block=>{
      const inCart=new Set(data.items.map(item=>String(item.id)));
      const pages=new Set(data.items.map(item=>String(item.url||'').split('?')[0]).filter(Boolean));
      let shown=0;
      block.querySelectorAll('[data-upsell-ids]').forEach(card=>{const hit=card.dataset.upsellIds.split(',').some(id=>id&&inCart.has(id)) || pages.has(card.dataset.upsellUrl);card.hidden=hit;if(!hit)shown++;});
      block.hidden=shown===0;
    });
    // Quantity changes replace the row; retain the keyboard user's position.
    // After a removal that is the neighbouring line's Remove.
    if(focus?.cartKey){const find=key=>[...root.querySelectorAll('[data-cart-key]')].find(el=>el.dataset.cartKey===key&&el.dataset.cartAction===focus.cartAction&&!el.disabled);(find(focus.cartKey) || find(heir) || root.querySelector('[data-dialog-close]') || root.querySelector('h1'))?.focus({preventScroll:true});}
    place();
  };
  // Phones: the cart page's bar (data-cart-bar) shows the total and Checkout while the summary's own button is still
  // below the fold or under the consent banner.
  let placing=0;
  function place() {
    if(placing || !document.querySelector('[data-cart-bar]'))return;
    placing=requestAnimationFrame(()=>{
      placing=0;
      const bar=document.querySelector('[data-cart-bar]'),button=root?.querySelector('[data-consent-keep]')?.getBoundingClientRect();
      if(!bar)return;
      const banner=parseFloat(document.documentElement.style.getPropertyValue('--merqa-consent-space'))||0;
      const show=Boolean(button?.width) && button.bottom>window.innerHeight-banner && !window.matchMedia('(width >= 48rem)').matches;
      bar.classList.toggle('is-visible',show);bar.toggleAttribute('inert',!show);bar.setAttribute('aria-hidden',String(!show));
    });
  }
  for(const name of ['scroll','resize','merqa:consent-space'])window.addEventListener(name,place,{passive:true});
  // What was just added: said beside the drawer's title, its line marked and in view, until removed or closed.
  function confirmAdd(id, had) {
    const note=root?.querySelector('[data-cart-added]'), item=cart.state.data?.items.find(i=>String(i.id)===String(id)&&i.quantity>(had.get(i.key)||0));
    clearConfirmation();
    if(!note || !item)return;
    note.hidden=false;note.querySelector('[data-cart-added-text]').textContent=labels.added;
    const row=[...root.querySelectorAll('.line')].find(el=>el.dataset.key===item.key);
    if(row){row.dataset.added='';row.scrollIntoView({block:'nearest'});}
    confirmation = {key: item.key, note, row, dialog: drawer};
    drawer.addEventListener('close', clearConfirmation);
  }
  document.addEventListener('click',async event=>{
    const reload=event.target.closest('[data-cart-reload]');
    if(reload){event.preventDefault();refusedLine=null;if(await cart.read()) document.querySelectorAll('[data-add-to-cart]').forEach(el=>{el.disabled=preview || el.dataset.available==='false' || !el.dataset.variantId;});return;}
    const checkout=event.target.closest('[data-cart-checkout]');
    if(checkout && checkout.getAttribute('aria-disabled')==='true'){event.preventDefault();return;}
    const opener=event.target.closest('[data-cart-open]');
    if(opener && drawer && !event.metaKey && !event.ctrlKey && !event.shiftKey && event.button===0){event.preventDefault();refusedLine=null;window.MerqaDialogs.open(drawer,opener);if(!preview)cart.read();return;}
    const add=event.target.closest('[data-add-to-cart]');
    if(!add || preview || add.disabled) return;
    event.preventDefault();const product=add.closest('[data-product]');const quantity=product?.querySelector('[data-quantity]:not([type=hidden])') || product?.querySelector('[data-quantity]');
    if(!quantity?.checkValidity()){quantity?.reportValidity();return;}
    const customization=window.MerqaCustomization?.read(product) || (window.MerqaCustomization ? null : {});if(customization===null)return;
    // Line item properties (storefront-shopping.md).
    const properties={};
    for(const input of product?.querySelectorAll?.('[data-line-property]')||[]){
      if(!input.checkValidity()){input.reportValidity();return;}
      if(input.type==='checkbox'){if(input.checked)properties[input.dataset.lineProperty]=input.value;}
      else if(input.value.trim())properties[input.dataset.lineProperty]=input.value.trim();
    }
    const id=Number(add.dataset.variantId);if(!Number.isInteger(id)||id<1)return;
    const quick=add.closest('[data-quick-view]');
    const origin=quick?window.MerqaDialogs.opener(quick):add;
    // The pressed button shows a spinner until the cart answers (Buy it now keeps it while checkout loads).
    add.setAttribute('aria-busy','true');
    addedFrom=product;refusedLine=null;
    const had=new Map((cart.state.data?.items||[]).map(item=>[item.key,item.quantity]));
    const added=await cart.write('cart/items','POST',{id,quantity:Number(quantity.value),...(Object.keys(customization).length?{customization}:{}),...(Object.keys(properties).length?{properties}:{})});
    if(!(added && 'buyNow' in add.dataset))add.removeAttribute('aria-busy');
    // Only a sold-out response invalidates the cached variant. Excess quantity is recoverable.
    if(!added && cart.state.error?.code==='out_of_stock') product?.dispatchEvent(new CustomEvent('merqa:sold-out',{detail:{id}}));
    if(added){
      if('buyNow' in add.dataset){location.assign(add.dataset.checkoutUrl || '/checkout');return;}
      if(quick&&(!quick.open || !product.isConnected))return;
      if(quick)window.MerqaDialogs.close(quick);
      // Add to cart animation; with auto-open off the add is announced instead.
      if('cartAnimation' in document.body.dataset)document.querySelectorAll('[data-cart-open]').forEach(icon=>{icon.removeAttribute('data-cart-pulse');void icon.offsetWidth;icon.setAttribute('data-cart-pulse','');});
      if(drawer && 'cartStay' in document.body.dataset){const live=document.querySelector('[data-live="polite"]');if(live)live.textContent=labels.added||'';}
      else if(drawer){window.MerqaDialogs.open(drawer,origin);confirmAdd(id,had);}else location.assign(document.body.dataset.cartUrl || '/cart');
    }
  });
  // The note saves when the field is left (one request, no dimming while typing); Checkout waits for it.
  // It goes through the cart's lane after quantity edits, so Woo never sees overlapping cart writes.
  let noteSaving=null;
  const writeNote=window.MerqaShopping.serial({cart,busy:()=>lines.settling});
  const saveNote=field=>{
    if(field.dataset.dirty!=='true')return noteSaving||Promise.resolve(true);
    field.dataset.dirty='false';
    const error=field.parentElement.querySelector('[data-cart-note-error]');
    const saving=writeNote('cart/note','PUT',{note:field.value.trim()}).then(ok=>{
      if(ok){if(error)error.hidden=true;extraValue(field.closest('[data-cart-extras]'),'note',cart.state.data?.note||'');return true;}
      field.dataset.dirty='true';if(error){error.textContent=cart.state.error?.message||labels.error;error.hidden=false;}
      extra(extraToggle(field.closest('[data-cart-extras]'),'note'),true);return false;
    }).finally(()=>{if(noteSaving===saving)noteSaving=null;});
    return (noteSaving=saving);
  };
  // Company buyers only: cart-company.js.
  let company, loadingCompany;
  function drawCompany(state) {
    if(company)return company.draw();
    const src=!loadingCompany && state.data?.company_locations?.length && root?.querySelector('[data-cart-company]')?.dataset.src;
    if(!src)return;
    loadingCompany=element('script');loadingCompany.src=src;
    loadingCompany.onload=()=>{company=window.MerqaCompany({cart,save:writeNote,root:()=>root,element});company.draw();};
    loadingCompany.onerror=()=>{loadingCompany=null;};
    document.head.append(loadingCompany);
  }
  function markNoteDirty(event) { event.currentTarget.dataset.dirty='true'; }
  function changedNote(event) { saveNote(event.currentTarget); }
  // One press leaves once. The lock opens when the checkout is stopped, when the shopper comes back, or by itself if
  // the page never left.
  let leaving=null;
  const unlock=()=>{clearTimeout(leaving);leaving=null;root?.querySelectorAll('[data-cart-checkout]').forEach(link=>link.removeAttribute('aria-busy'));};
  const leave=()=>{leaving=setTimeout(unlock,8000);};
  async function checkout(event) {
    const link=event.currentTarget;
    if(link.getAttribute('aria-disabled')==='true' || event.metaKey || event.ctrlKey || event.shiftKey)return;
    if(leaving){event.preventDefault();return;}
    const field=[...root.querySelectorAll('[data-cart-note]')].find(f=>f.dataset.dirty==='true');
    if(!field && !noteSaving && !company?.saving && !lines.settling && !cart.state.busy){leave();return;}
    // Pending note or quantity edits are written before checkout; if any is refused the shopper checks the cart first.
    event.preventDefault();
    leaving=true;link.setAttribute('aria-busy','true');
    const before=failures, saved=(await Promise.all([field?saveNote(field):(noteSaving||true),company?.saving||true])).every(Boolean);
    await idle();
    if(saved && failures===before && link.getAttribute('aria-disabled')!=='true'){leave();location.assign(link.href);}
    else unlock();
  }
  function toggleExtra(event) {
    const toggle=event.currentTarget;
    extra(toggle,toggle.getAttribute('aria-expanded')!=='true',true);
  }
  function closeExtra(event) {
    const panel=event.key==='Escape'?event.target.closest?.('[data-extra-panel][data-open]'):null;
    const toggle=panel&&event.currentTarget.querySelector(`[aria-controls="${panel.id}"]`);
    if(!toggle)return;
    event.preventDefault();event.stopPropagation();
    event.target.blur();extra(toggle,false);toggle.focus();
  }
  async function applyCoupon(event) {
    event.preventDefault();const form=event.currentTarget,code=form.elements.code.value.trim(),apply=form.querySelector('[type="submit"]');
    if(!code){form.elements.code.focus();return;}
    apply.setAttribute('aria-busy','true');
    typedCode=code;refusedLine=null;
    const done=await cart.write('cart/coupons','POST',{code});
    apply.removeAttribute('aria-busy');
    if(done){form.reset();const toggle=extraToggle(form.closest('[data-cart-extras]'),'code');extra(toggle,false);toggle?.focus();}
  }
  function bindCartControls() {
    root?.querySelectorAll('[data-cart-note]').forEach(field=>{
      if(preview)field.disabled=true;
      field.addEventListener('input',markNoteDirty);
      field.addEventListener('change',changedNote);
    });
    root?.querySelectorAll('[data-cart-checkout]').forEach(link=>link.addEventListener('click',checkout));
    root?.querySelectorAll('[data-cart-extras]').forEach(box=>{
      box.querySelectorAll('[data-extra-toggle]').forEach(toggle=>toggle.addEventListener('click',toggleExtra));
      box.addEventListener('keydown',closeExtra);
    });
    root?.querySelector('[data-cart-coupon]')?.addEventListener('submit',applyCoupon);
  }
  bindCartControls();
  document.addEventListener('merqa:section:load', event=>{
    const nextRoot=document.querySelector('[data-cart]');
    if(nextRoot===root && !event.target.querySelector('[data-cart]'))return;
    root=nextRoot;
    drawer=document.querySelector('[data-cart-drawer]');
    bindCartControls();
    drawn=undefined;
    if(!cart.state.busy) {
      if(root && !cart.state.data && !cart.state.error)cart.read();
      else renderState(cart.state);
    }
  });
  if(preview){
    document.querySelectorAll('[data-add-to-cart]').forEach(el=>{el.disabled=true;});
    document.querySelectorAll('[data-product] [data-cart-error]').forEach(el=>{el.textContent=labels.preview;el.hidden=false;});
    root?.querySelector('[data-cart-loading]')?.setAttribute('hidden','');
    cart.read();
  }else{
    // The header count needs the cart on every page, also in Page cart mode (no drawer on the page).
    const counted=()=>root || document.querySelector('[data-cart-count]');
    if(counted())cart.read();
    window.addEventListener('pageshow',event=>{if(!event.persisted)return;unlock();if(counted())cart.read();});
  }
  cart.synthetic=preview;
  window.MerqaCart=cart;
})();
